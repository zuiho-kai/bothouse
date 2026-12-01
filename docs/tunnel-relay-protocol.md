# DSH tunnel relay protocol v1

Draft for [bothouse #2314, item 1.1](https://github.com/zuiho-kai/bothouse/issues/2314).
Open a DSH workspace from another computer. Both computers connect outbound,
and the relay forwards encrypted traffic. Only the relay needs a public address.

[Relay API](#public-relay-api) · [Pairing](#invitation-and-device-access) ·
[Local DSH API](#local-dsh-operations) · [Encryption](#request-and-response-encryption) ·
[Errors](#error-codes) · [Verification](#verification) · [Compatibility](#compatibility)

## Connection at a glance

```mermaid
sequenceDiagram
    participant H as Host DSH
    participant R as Relay
    participant V as Visitor DSH
    H->>R: Open WSS at /v1/host and register
    H-->>V: Owner shares a one-time invite
    V->>R: GET /h/{hostId}/key
    R-->>V: Return signed host keys
    Note over V: Check the keys against the invite
    V->>R: POST /h/{hostId}/t with encrypted claim
    R->>H: Forward claim over WSS
    H-->>R: Send encrypted device credential
    R-->>V: Stream encrypted response records
```

After pairing, the visitor uses the same `/t` endpoint to open the workspace
with its device credential. The relay sees host IDs, public keys, IP addresses,
traffic sizes and timing, and the operator admission code when one is required.
The DSH endpoints encrypt the pairing code, device credential, and workspace traffic.

A relay can drop, delay, or replay traffic. A later compromise of the host's
static X25519 private key exposes previously captured traffic.

## Public relay API

### `GET /healthz` — Check relay health

- **Request** A deployment probe sends a GET without parameters, body, or credentials.
- **Response** An empty `200 OK` confirms the relay process is responding.

### `GET /v1/host` — Open the host WebSocket

- **Request** The host opens `wss://<relay>/v1/host` with standard WebSocket upgrade
  headers and an empty body. Omit `Origin`.
- **Response** After `101 Switching Protocols`, the relay sends `challenge`, the
  host sends signed `register`, and the relay replies with `ready` and the `hostId`.
  The ready socket carries forwarded requests and responses.
- **Errors** An invalid upgrade returns `400`, a request with `Origin` returns
  `403`, and handshake rate limiting returns `429`. After upgrading, registration
  failures arrive as `reject` messages.

See [host registration](#wire-rules-and-host-registration) for handshake fields
and [forwarding](#forwarding-and-failure-handling) for the ready socket's messages.

### `GET /h/{hostId}/key` — Fetch the host's public keys

- **Request** The visitor puts the invitation's `hostId` in the URL and sends an empty body.
- **Response** `200 OK` returns `v: 1`, `identityKey`, `encryptionKey`, and
  `keySignature` as JSON with `Cache-Control: no-store`. Verify the identity key's
  fingerprint and the signature on the encryption key before sending the pairing code.
- **Errors** `403` means the host is blocked, `404` means the fingerprint is malformed,
  `429` means the lookup was rate-limited, and `503` means the host is offline.

### `POST /h/{hostId}/t` — Forward an encrypted DSH request

- **Request** The visitor sends an `application/json` envelope with `v: 1`,
  `ephemeralKey`, `requestId`, `issuedAt`, and `sealed`. The relay forwards the
  bytes to the host selected by `hostId`.
- **Response** An outer `200 OK` starts an `application/x-ndjson` stream. Each
  line carries `responseId`, `seq`, and `sealed`. The first encrypted record
  contains the host's HTTP status and headers. The authenticated final record
  marks completion.
- **Errors** Before streaming, the relay can return an HTTP error with JSON
  `{code}`, such as `503` with `{"code":"host_offline"}`. After streaming starts,
  a relay failure ends the stream before completion. See [error codes](#error-codes).

The encrypted request contains the DSH method, path, headers, body, and
credential field. A pairing claim carries the code in its body and sets the
credential field to `null`. See [encrypted DSH operations](#encrypted-dsh-operations).

See the [OpenAPI YAML](../tunnel-relay/openapi.yml) for schemas and the
[test vectors](../tunnel-relay/test/vectors.json) for exact wire examples.

## Wire rules and host registration

- **Transport** Use HTTPS and WSS with certificate validation. HTTP and WS are
  for loopback tests. A relay address is an origin such as
  `https://relay.example.org`, with no credentials, path beyond `/`, query, or fragment.
- **Encoding** Use UTF-8 JSON with unique member names and one object per
  WebSocket text message. Bytes use canonical unpadded base64url. `""` encodes
  zero bytes. `LF(a, b, …)` joins UTF-8 fields with byte `0a` and no trailing
  separator. Integers use unsigned decimal without leading zeroes.
- **Identity** `hostId` is lowercase hex SHA-256 of the raw 32-byte Ed25519
  identity public key. The host keeps a separate raw 32-byte X25519 encryption
  public key. Both keys survive restart.

### Registration handshake

1. **Relay → host** After HTTP `101`, send `{type:"challenge",v:1,challenge}`
   with 32 random bytes. Require registration within 10 seconds.
2. **Host → relay** Send `register` with `v:1`, `identityKey`, `encryptionKey`,
   `keySignature`, `challengeSignature`, and `admissionCode` when required.
   Both signatures are raw 64-byte Ed25519:
   - `keySignature` signs `LF("bothouse-tunnel-v1/key", encryptionKey)`.
   - `challengeSignature` signs
     `LF("bothouse-tunnel-v1/register", challenge, identityKey, encryptionKey)`.
3. **Relay → host** Verify both signatures, consume the socket challenge, and
   apply admission rules. Send `{type:"ready",v:1,hostId}`. The host is now
   available for key lookup and forwarding.

On rejection, send `{type:"reject",code,retryAfter?}` and close with `1008`.
Codes are `invalid_registration`, `unsupported_version`, `registration_timeout`,
`admission_denied`, `host_blocked`, `quota_exceeded`, and `rate_limited`.
Include `retryAfter` in whole seconds when known.

### Socket lifecycle

- **Keepalive** Ping every 20 seconds and close on a missed Pong at the next
  interval. A binary message or duplicate registration after `ready` closes
  the socket with `1008`.
- **Replacement** A newer admitted socket replaces the old one. Close the old
  socket with `1000` and fail its pending requests. Remove a host mapping on
  close only when that socket still owns it.
- **Reconnect** Retry with the same keys. Start at one second, double up to
  30 seconds, reset on `ready`, and honor a longer `retryAfter`. For
  `admission_denied` or `host_blocked`, wait for a settings change or explicit retry.
  After a relay restart, remembered links keep their device credentials.
  Leave retries for interrupted claims and writes to the user.

## Invitation and device access

The host can generate an invitation after `ready`. The proposed format prefixes
the base64url of a UTF-8 JSON object with `dsh-relay-v1.`. For example, the decoded
payload contains:

```json
{
  "relay": "https://relay.example.org",
  "hostId": "21fe31dfa154a261626bf854046fd2271b7bed4b6abe45aa58877ef47f9721b9",
  "code": "QEFCQ0RFRkdISUpLTE1OTw",
  "expires_at": 1796025900000
}
```

- **Create** Generate `code` from 16 random bytes and set `expires_at` to five
  minutes after creation, in Unix milliseconds. Field order is immaterial.
  Share the same string directly as text or a QR code.
- **Verify** The visitor rejects invalid or expired invitations locally. It
  verifies the host fingerprint and `keySignature` before sending the code.
  It pins both public keys. A later key change requires pairing again.
- **Consume** The host uses its own clock, stores the code digest and attempt
  count, and compares digests in constant time. A successful claim consumes
  the invitation atomically with issuing a credential. Five well-formed wrong
  guesses also invalidate it.
- **Replace** The host has one live relay invite at a time. Generating a new one,
  canceling, restarting DSH, or changing the relay origin invalidates it.
  Tailscale uses a separate pairing code. Each additional device needs a new invite.

### Encrypted DSH operations

| Encrypted operation | Input and success response |
| --- | --- |
| `POST /collab/pair/claim` | `deviceCredential: null` and JSON `{code,name,mode,duration_ms?}`. Returns `200` with `{token,device,host_name}`. |
| `GET /collab/pair/whoami` | Credential and empty body. Returns `200` with `{ok:true,device,host_name}`. |
| `POST /collab/pair/forget` | Credential and empty body. Returns `200` with `{ok:true}` and revokes the device, closing its other active streams. |

These operations use the exact method and path, without query strings. The host
issues a random 32-byte token, stores its SHA-256 digest, and verifies it on every
protected request. Visitor DSH stores the token and pinned keys. The browser
receives only the local link view.

| Link mode | Lifetime |
| --- | --- |
| `remember` | Survives restart. |
| `temp` with positive integer `duration_ms` | Lives in memory until its duration elapses. |
| `temp` with omitted or null `duration_ms` | Lives in memory while the browser sends a local heartbeat every three seconds. After ten seconds without one, local DSH removes the link and attempts `forget`. |

If the host is offline, its owner can remove a remaining device entry. If a
claim's reply is lost, generate a new invite and remove any device created by
the lost claim.

### Local DSH operations

These owner-only routes use the existing DSH checks. `?channel=relay` selects
relay invites on the existing code route. Omit it for Tailscale.

**Host controls**

| Method and path | Request and result |
| --- | --- |
| `GET /collab/api/pair/relay` | Returns `{origin,state,code,retry_after}`. `origin`, `code`, and `retry_after` can be `null`. A retry delay is whole seconds. |
| `PUT /collab/api/pair/relay` | Accepts `{origin,admission_code?}` and returns the same status view. A null origin disables hosting. Omit the code to retain it or send `null` to clear it. |
| `POST /collab/api/pair/code?channel=relay` | Requires `ready`. Returns `{invite,expires_at,ttl_ms:300000,max_attempts:5}`. |
| `GET` or `DELETE /collab/api/pair/code?channel=relay` | Read `{waiting,expires_at}`, with null expiry when idle, or cancel and return `{ok:true}`. |
| `GET /collab/api/pair/devices` | Lists `{devices:[…]}`. Relay device views add `channel:"relay"`. |
| `DELETE /collab/api/pair/devices/{deviceId}` | Revoke a device, close its active streams, and return `{ok:true}`. Unknown device IDs return `404 missing`. |

**Visitor controls**

| Method and path | Request and result |
| --- | --- |
| `POST /collab/api/remote/links` | Accepts `{channel:"relay",invite,mode,name?,duration_ms?}` after confirmation. Returns `{link}`. |
| `GET /collab/api/remote/links` | Returns `{links:[…]}`. Authenticated `revoked` removes a link. Relay errors leave it saved. |
| `DELETE /collab/api/remote/links/{linkId}` | Remove the saved link, attempt `forget`, and return `{ok:true}`. Unknown IDs return `404 missing`. |
| `POST /collab/api/remote/alive` | Refresh the local temporary-link heartbeat. Returns `{ok:true}`. |
| `/collab/remote/{linkId}/…` | Proxy the original browser method and map the target to the host's `/collab` route. |

- **Host status** `disabled`, `connecting`, `ready`, `unreachable`, `denied`,
  `blocked`, or `limited`. Visitors use their invite or saved link's origin.
- **Link view** `id`, `name`, `mode`, `created_at`, `expires_at`, `channel`,
  `relay_origin`, and `host_id`.
- **Device view** Uses `address:""` and `kind:"dsh"`. Device timestamps are
  Unix milliseconds and `expires_at` can be null. See the
  [existing DSH device view](https://github.com/zuiho-kai/bothouse/blob/44b987792/dsh/collab/pairing.mjs#L220).

Local errors add a human-readable `error`. See [local DSH errors](#local-dsh-errors)
for status and code mappings.

## Request and response encryption

Generate a fresh ephemeral X25519 pair and random 16-byte `requestId` per
attempt. The visitor's key pair is ephemeral and the host's is static.
Each side derives shared secret `S` from its private key and the other side's
public key. Reject a failed exchange or all-zero secret. `issuedAt` is Unix seconds.

### Shared encryption rules

Use 32-byte HKDF-SHA256 keys derived from `S` and encrypt with AES-256-GCM.
`sealed` is base64url of the ciphertext followed by its 16-byte tag. In the
formulas, `+` joins byte strings, `decode()` decodes base64url, and the HKDF
`info` is UTF-8. `context` lists fields in this order:
`hostId, ephemeralKey, requestId, issuedAt`.

| Input | Request | Response record |
| --- | --- | --- |
| HKDF salt | `decode(requestId)` | `decode(requestId) + decode(responseId)` |
| HKDF info | `bothouse-tunnel-v1/request` | `bothouse-tunnel-v1/response` |
| Nonce | 12 zero bytes, one encryption per key | 8 zero bytes + unsigned 32-bit big-endian `seq` |
| AAD | `LF(info, ...context)` | `LF(info, ...context, responseId, seq)` |

### Request validation

- **Freshness** After authentication, reject `now >= issuedAt + 120` or
  `issuedAt > now + 30`. Record `(ephemeralKey, requestId)` atomically before
  dispatch and reject repeats until expiry. Live entries survive restart.
  A response stream can continue after its request expires.
- **Plaintext** Use `{method,path,headers,body,deviceCredential}`. Use an uppercase
  method, header pairs with lowercase names, and a base64url body. Compute
  content length from the decoded body. Follow the existing
  [DSH header allowlists](https://github.com/zuiho-kai/bothouse/blob/44b987792/dsh/collab/pairing.mjs#L424-L426),
  plus `location` and `x-collab-pair` in responses.
- **Path** Require an origin-form target with one leading slash. Reject fragments,
  raw backslashes, ASCII controls, dot segments including encoded dots, and
  encoded slashes or backslashes in the pathname. Use the same parsed path for
  authorization and routing.
- **Access** Allow `/collab` and `/collab/…`. Keep
  [local-only routes](https://github.com/zuiho-kai/bothouse/blob/44b987792/dsh/collab/pairing.mjs#L665-L673) private.
  Reserve `/collab/pair/` for the three encrypted operations. Claim takes a null
  credential and a JSON body. All other requests require a nonempty credential.

### Response records

Generate a fresh 16-byte `responseId` for each encrypted reply, including
errors. Every record has `{responseId,seq,sealed}`. Start `seq` at zero and
increase by one without wrapping. The first plaintext byte identifies the payload:

| Byte | Payload after the type byte |
| --- | --- |
| `01` | UTF-8 JSON `{status,headers}`, at most 64 KiB. The final inner HTTP status is 200–599. This is record zero. |
| `02` | Nonempty raw body bytes, at most 64 KiB per record. |
| `03` | Empty payload. This is the authenticated final record, including for an empty body. |

## Forwarding and failure handling

| WebSocket message | Sender | Behavior |
| --- | --- | --- |
| `{type:"request",id,payload}` | Relay | Generate a random 16-byte `id` unique among pending requests on that socket. `payload` is base64url of the original HTTP body. Forward it without parsing the envelope. |
| `{type:"chunk",id,record}` | Host | On the first chunk, start outer HTTP `200` with `Content-Type: application/x-ndjson` and `Cache-Control: no-store, no-transform`. Send each record as one JSON line with LF. Disable buffering. |
| `{type:"done",id}` | Host | Close the outer body after sending the final record. Before the first chunk, return `502 host_error`. |
| `{type:"cancel",id}` | Relay | On visitor disconnect, timeout, or relay-side cancellation, release the pending request and tell the host to stop its local request. |
| `{type:"abort",id,code}` | Host | Use `invalid_envelope` or `host_error` for failures before a reply. If streaming has already begun, terminate the body without successful completion. |

- **Relay** Accept frames for a pending ID only from its owning socket. Ignore
  late frames for unknown or finished IDs. If the host disconnects, fail every
  pending request. Return an HTTP error before streaming or terminate an open body.
- **Visitor** Verify every tag, the response ID, contiguous sequence, first
  metadata, and the authenticated final record. Missing final records, partial
  lines, or bytes after the final record invalidate the response. Abort the
  browser response if it has already started.

## Error codes

### Relay HTTP errors

Return JSON `{code}` with `Cache-Control: no-store`. Include `Retry-After` in
whole seconds when known for a timed limit. A redirect is a protocol error.
The visitor retains saved links on all relay errors.

| HTTP status | Code |
| --- | --- |
| `400` | `invalid_upgrade` for an invalid or missing WebSocket handshake. `invalid_envelope` if the host cannot parse or authenticate the envelope. |
| `403` | `origin_forbidden` for a host upgrade with an `Origin` header. `host_blocked` for a blocked host. |
| `404` | `not_found` for an unknown path or malformed host ID. |
| `405` | `method_not_allowed` for an unsupported method on a known path, with `Allow`. |
| `413` | `request_too_large`. |
| `415` | `unsupported_media_type`. |
| `429` | `rate_limited` for request, handshake, or concurrency limits. `quota_exceeded` for bandwidth or registration caps. |
| `502` | `host_error`. |
| `503` | `host_offline`. |
| `504` | `host_timeout` waiting for the first record. |

### Encrypted host errors

Send the status and JSON body inside the authenticated stream with
`content-type: application/json`.

| Inner HTTP status | Code |
| --- | --- |
| `400` | `envelope_expired` or `invalid_claim`. |
| `401` | `revoked` for missing or rejected device credentials, with `x-collab-pair: revoked`. |
| `403` | `route_forbidden` for forbidden paths. `wrong` for an incorrect invite code, with integer `attempts_left`. |
| `409` | `envelope_replay`. |
| `410` | `no-code` or `expired`. |
| `429` | `locked` on the fifth wrong guess. |

### Local DSH errors

Map relay and authenticated claim errors to their status and code. Local
validations and transport failures also return the following:

| HTTP status | Code |
| --- | --- |
| `400` | `invalid_relay_config` or `invalid_invite`. |
| `409` | `host_identity_changed`. |
| `410` | `expired`. |
| `502` | `invalid_host_keys` or `relay_unreachable`. |
| `503` | `relay_not_ready`. |

## Operating limits

Count outer POST body bytes and NDJSON line bytes once in their respective
directions. Charge before forwarding or writing and cancel if the next charge
exceeds a cap. Persist admission and quotas across restarts.

Store salted IP digests. Use forwarding headers only from a configured trusted
proxy. Omit payloads and codes from logs.

| Setting | Proposed default |
| --- | --- |
| `RELAY_ADMISSION` | `code` requires an operator code on first registration. Known hosts may omit it on reconnect. `allowlist` accepts listed host IDs. `open` accepts authenticated hosts within limits. |
| `RELAY_REQUESTS_PER_IP_PER_MINUTE` | 120 requests |
| `RELAY_HANDSHAKES_PER_IP_PER_MINUTE` | 30 handshakes |
| `RELAY_MAX_INFLIGHT_PER_HOST` | 16 pending requests per host |
| `RELAY_MAX_INFLIGHT` | 256 pending requests per relay |
| `RELAY_MAX_REQUEST_BYTES` | 1 MiB per request |
| `RELAY_MAX_PENDING_RESPONSE_BYTES` | 1 MiB queued per response. Cancel a stream above this limit. |
| `RELAY_FIRST_RECORD_TIMEOUT_SECONDS` | 30 seconds from forwarding |
| `RELAY_NEW_HOSTS_PER_IP_PER_DAY` | 20 per UTC day |
| `RELAY_MAX_HOSTS` | 1,000 total |
| `RELAY_HOST_MONTHLY_BYTES` | 1 GiB per host per UTC calendar month |
| `RELAY_MONTHLY_BYTES` | 100 GiB per relay per UTC calendar month |

## Verification

Run implementation checks with separate relay, host, and visitor instances on
loopback. Use a clock within the fixture window for live vector checks.

- **Pairing** Verify registration, re-registration, one success from concurrent
  claims, invitation expiry, and the five-attempt limit.
- **Access** Verify remembered links after restart and stream closure on
  revocation. Relay errors must preserve saved links.
- **Streaming** Verify incremental records, cancellation, tamper detection,
  sequence checks, truncation, and configured limits.

The [vectors](../tunnel-relay/test/vectors.json) cover the host fingerprint and
signatures, an encrypted claim and credential reply, and a workspace request
that uses the granted credential. Their seeds and tokens are public test data.

<details>
<summary>20-line Node 24 verifier for both encrypted exchanges</summary>

Run from the repository root.

```js
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import * as crypto from 'node:crypto';
const v = JSON.parse(readFileSync('tunnel-relay/test/vectors.json', 'utf8'));
const privateKey = crypto.createPrivateKey({ key: Buffer.from('302e020100300506032b656e04220420' + v.hostSeedHex, 'hex'), type: 'pkcs8', format: 'der' });
for (const { request, response } of [v.pairing, v]) {
  const { ephemeralKey, requestId, issuedAt, sealed } = request.envelope;
  const publicKey = crypto.createPublicKey({ key: { kty: 'OKP', crv: 'X25519', x: ephemeralKey }, format: 'jwk' });
  const shared = crypto.diffieHellman({ privateKey, publicKey });
  function verify(role, seq, suffix, plaintext, expected) {
    const label = `bothouse-tunnel-v1/${role}`;
    const salt = Buffer.concat([requestId, ...suffix].map(value => Buffer.from(value, 'base64url')));
    const nonce = Buffer.from(seq.toString(16).padStart(24, '0'), 'hex');
    const cipher = crypto.createCipheriv('aes-256-gcm', crypto.hkdfSync('sha256', shared, salt, label, 32), nonce);
    cipher.setAAD(Buffer.from([label, v.hostId, ephemeralKey, requestId, issuedAt, ...(suffix.length ? [...suffix, seq] : [])].join('\n')));
    assert.equal(Buffer.concat([cipher.update(plaintext), cipher.final(), cipher.getAuthTag()]).toString('base64url'), expected);
  }
  verify('request', 0, [], Buffer.from(request.plaintextUtf8), sealed);
  for (const { plaintextHex, record: r } of response) verify('response', r.seq, [r.responseId], Buffer.from(plaintextHex, 'hex'), r.sealed);
}
```

</details>

Primitives and wire encodings are specified by [RFC 8032 (Ed25519)](https://www.rfc-editor.org/rfc/rfc8032),
[RFC 7748 (X25519)](https://www.rfc-editor.org/rfc/rfc7748), [RFC 5869 (HKDF)](https://www.rfc-editor.org/rfc/rfc5869),
and [NIST SP 800-38D (GCM)](https://csrc.nist.gov/pubs/sp/800/38/d/final).

## Compatibility

This draft covers DSH-to-DSH desktop access. The relay on `origin/develop` at
`1e2556a59` uses different key encoding, registration, and streaming. Its phone
P2P setup adds `GET /m` and `POST /h/{hostId}/signal`, and its `/t` route requires
`RELAY_FORWARD=1`. Phone pairing and remote-agent WebSockets have their own
designs. [Implemented relay contract](https://github.com/zuiho-kai/bothouse/blob/1e2556a59031d11deaa80e158b46ac62974b72bc/tunnel-relay/README.md).
