# tunnel-relay

bothouse 跨机连接的自托管中继（#2314 第一阶段：中继本体）。两台电脑都主动往外连中继，中继只按 hostId 转发密文，不读内容、没有账号。

```bash
npm ci && node scripts/demo.mjs
node --test test/*.test.mjs
```

The demo runs a desktop relay, a mock host, and a mock visitor on one machine.
It verifies signed registration and key lookup, streams a mock reply, and
prints `OK`. The local run uses loopback and base64url-encoded mock payloads
to demonstrate the transport.

To check a deployment, run `node scripts/demo.mjs https://relay.example.org`
against a desktop relay with forwarding enabled. Set `RELAY_ADMISSION_CODE`
in the environment if the relay requires an operator code for first-time hosts.

## Desktop tunnel

Set `RELAY_DESKTOP=1` on a separate relay instance to enable the
[desktop protocol](../docs/tunnel-relay-protocol.md). In this mode, `GET /healthz`
returns an empty 200, `/v1/host` uses the signed `register` handshake, and
`GET /h/<hostId>/key` returns the registered host's signed keys. Set
`RELAY_FORWARD=1` to allow `POST /h/<hostId>/t` and stream encrypted response
records. Use an HTTPS reverse proxy with response buffering disabled for public
deployments.

| Desktop setting | Default |
| --- | --- |
| `RELAY_REQUESTS_PER_IP_PER_MINUTE` | 120 |
| `RELAY_HANDSHAKES_PER_IP_PER_MINUTE` | 30 |
| `RELAY_MAX_INFLIGHT` | 256 |
| `RELAY_MAX_INFLIGHT_PER_HOST` | 16 |
| `RELAY_MAX_REQUEST_BYTES` | 1 MiB |
| `RELAY_MAX_PENDING_RESPONSE_BYTES` | 1 MiB |
| `RELAY_FIRST_RECORD_TIMEOUT_SECONDS` | 30 |

Desktop admission defaults to `RELAY_ADMISSION=code`. Set
`RELAY_ADMISSION_CODE` for first-time hosts. Registered hosts can reconnect
without presenting the code again. Set `RELAY_ADMISSION=allowlist` and
`RELAY_ALLOWLIST` to a comma-separated list of host IDs for a private relay.
`RELAY_ADMISSION=open` admits authenticated hosts subject to the same quotas.

Set `RELAY_DB` to the SQLite database path on persistent storage. It defaults
to `.bothouse-tunnel-relay/relay.sqlite` in the relay user's home directory.
For containers, mount the database directory on a volume. Set
`RELAY_TRUSTED_PROXY_IPS` to the comma-separated IPs of immediate reverse
proxies that set or append the client address to `X-Forwarded-For`.

| Desktop quota | Default |
| --- | --- |
| `RELAY_NEW_HOSTS_PER_IP_PER_DAY` | 20 per UTC day |
| `RELAY_MAX_HOSTS` | 1,000 registered hosts |
| `RELAY_HOST_MONTHLY_BYTES` | 1 GiB per host per UTC calendar month |
| `RELAY_MONTHLY_BYTES` | 100 GiB per relay per UTC calendar month |

### Operator commands

The CLI uses `RELAY_DB` or the same default path as the desktop relay. Pass
`--db <file>` before the command to select another existing database. Commands
print JSON. `usage` reports bytes by registered host for the current UTC month.

```bash
node tunnel-relay/src/admin.mjs list
node tunnel-relay/src/admin.mjs usage
node tunnel-relay/src/admin.mjs block HOST_ID
node tunnel-relay/src/admin.mjs unblock HOST_ID
```

A block takes effect for new requests immediately. A blocked host's existing
connection closes at its next heartbeat, and it can reconnect after you unblock it.

If your local relay settings are in a `.env` file, load that file with
`node --env-file=.env src/admin.mjs list` from `tunnel-relay/`.

With the desktop relay running in Docker Compose, run these from `tunnel-relay/`.
The CLI inherits the container's `RELAY_DB` and uses the same mounted database
as the relay.

```bash
docker compose exec relay node src/admin.mjs list
docker compose exec relay node src/admin.mjs usage
docker compose exec relay node src/admin.mjs block HOST_ID
docker compose exec relay node src/admin.mjs unblock HOST_ID
```

The default mode serves the existing phone clients and the routes below.

## 接口（v1）

- `GET /healthz` → `{"service":"bothouse-tunnel-relay","status":"ok"}`
- `WS /v1/host`（宿主连，不许带 Origin 头）：中继发 `{type:"challenge",challenge}` → 宿主回 `{type:"authenticate",publicKey(Ed25519 SPKI DER base64),signature(对 challenge 的签名 base64),admission?,encKey?,encKeySig?}` → 中继验签，hostId = sha256(公钥 DER)，回 `{type:"ready",hostId}`。10 秒不认证断开，20 秒心跳。
- `GET /h/<hostId>/key` → 宿主登记时交的公钥（访问端自己算 sha256 对 hostId）。
- `POST /h/<hostId>/t`（访问端发信封，≤1MB）→ 中继发宿主 `{type:"request",id,body(base64)}`；宿主回 `head{status}` / 多个 `chunk{data}` / `end`，中继原样流回；访问端断开时发宿主 `{type:"cancel",id}`。宿主不在线 503，超并发 429，超大 413。

- `POST /h/<hostId>/signal`（#2186，≤16 KiB）：手机把签过名的 WebRTC offer 交给家里电脑，中继发宿主 `{type:"signal",id,body}`，宿主回 `{type:"signal-reply",id,body}`，中继原样回给手机。之后手机和电脑直连，聊天不经中继。
- `GET /m`（#2186）：手机打开的连接页（`public/m.html`），连上后在页面里显示电脑的频道页。
- `/h/<hostId>/t` 整包转发默认关掉（返回 404），设 `RELAY_FORWARD=1` 才开：用户 11-30 定了不让服务器转聊天。

## Desktop relay with Docker Compose

In `tunnel-relay/`, create a local `.env` with your relay's HTTPS origin.
The origin is recorded on the container as metadata for the reverse proxy
setup. The reverse proxy provides HTTPS and forwards requests to the
loopback port.

```dotenv
RELAY_ORIGIN=https://relay.example.org
```

```bash
docker compose up -d --build
curl -i http://127.0.0.1:4321/healthz
```

The health endpoint should return an empty HTTP 200. Compose publishes only
on `127.0.0.1`. Set `RELAY_PORT` to change the host port. Set
`RELAY_ADMISSION_CODE` to an operator code before exposing the relay through
the proxy, and set `RELAY_FORWARD=1` when ready to allow desktop forwarding.

The container runs as the image's unprivileged `node` user, with a read-only
root filesystem, all Linux capabilities dropped, and a 512 MiB memory limit.
Docker checks `/healthz` inside the container. The named `relay-state` volume
holds the SQLite database for desktop admission and quotas (item 1.4).

```bash
docker inspect --format '{{.HostConfig.ReadonlyRootfs}} {{.HostConfig.Memory}} {{.State.Health.Status}}' $(docker compose ps -q relay)
docker image inspect --format '{{.Size}}' $(docker compose images -q relay)
```

The first command shows the read-only flag, memory limit in bytes, and health.
The second reports the image size in bytes. The packaging target is at most
200 MB.

## 部署（手机信令）

```bash
docker build -t bothouse-tunnel-relay .
docker run -d --name relay --restart unless-stopped -p 127.0.0.1:4321:4321 \
  -e RELAY_ADMISSION_CODE=<随机串> -e RELAY_TRUST_PROXY=1 bothouse-tunnel-relay
```

前面套 HTTPS：Caddy `reverse_proxy 127.0.0.1:4321 { flush_interval -1 }`，或 `cloudflared tunnel --url http://127.0.0.1:4321`。

环境变量：`RELAY_FORWARD=1`（打开 /t 转发，默认关）、`PORT`（4321）、`RELAY_BIND`、`RELAY_ADMISSION_CODE`（设了就只收带这个码的宿主）、`RELAY_TRUST_PROXY=1`（在反代后面时按 X-Forwarded-For 限流）、`RELAY_MAX_HOSTS`、`RELAY_MAX_BODY`。

结构改自 [Kooyu](https://github.com/sh2001sh/Kooyu/blob/e33137b/services/relay/src/server.mjs)（MIT），去掉了账号网关、信箱、推送和预览。
