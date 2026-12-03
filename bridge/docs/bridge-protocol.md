# Bridge Platform Protocol Specification

> Version: 1.0-draft  
> Status: Draft — subject to change before implementation

## Overview

The Bridge Protocol allows **external platform adapters** written in any programming language to connect to bothouse at runtime via WebSocket. This eliminates the requirement to write Go code and recompile the binary for every new platform integration.

### Architecture

```
┌──────────────────────────────────────────────────────┐
│                    bothouse                        │
│                                                      │
│   ┌────────────┐ ┌────────────┐ ┌────────────────┐  │
│   │  Telegram   │ │   Feishu   │ │ BridgePlatform │  │
│   │  (native)   │ │  (native)  │ │  (WebSocket)   │  │
│   └─────┬──────┘ └─────┬──────┘ └───────┬────────┘  │
│         │              │                │            │
│         └──────────────┴────────────────┘            │
│                        │                             │
│                  ┌─────┴─────┐                       │
│                  │   Engine   │                       │
│                  └───────────┘                       │
└──────────────────────────────────────────────────────┘
                         │ WebSocket
              ┌──────────┴───────────┐
              │                      │
   ┌──────────┴──────┐  ┌───────────┴─────┐
   │  Python Adapter  │  │ Node.js Adapter  │
   │ (WeChat, Line…)  │  │ (Custom Chat…)   │
   └─────────────────┘  └─────────────────┘
```

The `BridgePlatform` is a built-in platform inside bothouse that:

1. Exposes a WebSocket endpoint for external adapters to connect.
2. Translates WebSocket messages into `core.Platform` interface calls.
3. Routes engine replies back to the adapter over the same WebSocket connection.

---

## Connection

### Endpoint

```
ws://<host>:<port>/bridge/ws
```

The listen address, port, and path are configured in `config.toml`. For an
adapter on the same machine, use a loopback address:

```toml
[bridge]
enabled = true
host = "127.0.0.1"
port = 9810
path = "/bridge/ws"       # optional, default "/bridge/ws"
token = "your-secret"     # required for authentication
```

Omit `host` or leave it empty to listen on all interfaces. For IPv6 loopback,
set `host = "::1"` and connect to `ws://[::1]:9810/bridge/ws`.

Look for `bridge: server started` in the startup log. The `addr` and `path`
fields report the bound address and WebSocket path. If you see
`bridge: listen failed`, use its address and error details to check that the
host address belongs to this machine and the port is available.

### Authentication

The adapter must authenticate on connection using one of:

| Method | Example |
|--------|---------|
| Query parameter | `ws://host:9810/bridge/ws?token=your-secret` |
| Header | `Authorization: Bearer your-secret` |
| Header | `X-Bridge-Token: your-secret` |

Unauthenticated connections are rejected with HTTP 401.

### Connection Lifecycle

```
Adapter                          bothouse
  │                                  │
  │──── WebSocket Connect ──────────→│  (with token)
  │                                  │
  │──── register ──────────────────→│  (declare platform name & capabilities)
  │←─── register_ack ──────────────│  (confirm or reject)
  │                                  │
  │←──→ message / reply exchange ──→│  (bidirectional)
  │                                  │
  │──── ping ──────────────────────→│  (keepalive, every 30s recommended)
  │←─── pong ──────────────────────│
  │                                  │
  │──── close ─────────────────────→│  (graceful disconnect)
```

---

## Message Protocol

All messages are JSON objects with a required `type` field. The protocol uses newline-delimited JSON over WebSocket text frames (one JSON object per frame).

### Adapter → bothouse

#### `register`

Must be the first message after connection. Declares the adapter identity and capabilities.

```json
{
  "type": "register",
  "platform": "wechat",
  "capabilities": ["text", "image", "file", "audio", "card", "buttons", "typing", "update_message", "preview"],
  "metadata": {
    "version": "1.0.0",
    "description": "WeChat Official Account adapter"
  }
}
```

**Fields:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `type` | string | yes | `"register"` |
| `platform` | string | yes | Unique platform name (lowercase, alphanumeric + hyphens). Used in session keys. |
| `capabilities` | string[] | yes | List of supported capabilities (see [Capabilities](#capabilities)). |
| `metadata` | object | no | Free-form metadata for logging/debugging. |

#### `message`

Delivers an incoming user message to the engine.

```json
{
  "type": "message",
  "msg_id": "msg-001",
  "session_key": "wechat:user123:user123",
  "user_id": "user123",
  "user_name": "Alice",
  "content": "Hello, what can you do?",
  "reply_ctx": "conv-abc-123",
  "images": [],
  "files": [],
  "audio": null
}
```

**Fields:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `type` | string | yes | `"message"` |
| `msg_id` | string | yes | Platform-specific message ID for tracing. |
| `session_key` | string | yes | Unique session identifier. Format: `{platform}:{scope}:{user}`. The adapter defines how to compose this. |
| `user_id` | string | yes | User identifier on the platform. |
| `user_name` | string | no | Display name. |
| `content` | string | yes | Text content. |
| `reply_ctx` | string | yes | Opaque context string the adapter needs to route replies back. bothouse echoes this in every reply. |
| `images` | Image[] | no | Attached images (see [Image Object](#image-object)). |
| `files` | File[] | no | Attached files (see [File Object](#file-object)). |
| `audio` | Audio | no | Voice message (see [Audio Object](#audio-object)). |

#### `card_action`

User clicked a button or selected an option on a card.

```json
{
  "type": "card_action",
  "session_key": "wechat:user123:user123",
  "action": "cmd:/new",
  "reply_ctx": "conv-abc-123"
}
```

**Fields:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `type` | string | yes | `"card_action"` |
| `session_key` | string | yes | Session that triggered the action. |
| `action` | string | yes | The callback value from the button (e.g., `"cmd:/new"`, `"nav:/model"`, `"act:/heartbeat pause"`). |
| `reply_ctx` | string | yes | Reply context for routing the response. |

#### `preview_ack`

Acknowledges a preview start and returns a handle for subsequent updates.

```json
{
  "type": "preview_ack",
  "ref_id": "preview-req-001",
  "preview_handle": "platform-msg-id-789"
}
```

#### `ping`

Keepalive. bothouse responds with `pong`.

```json
{
  "type": "ping",
  "ts": 1710000000000
}
```

---

### bothouse → Adapter

#### `register_ack`

Confirms or rejects registration.

```json
{
  "type": "register_ack",
  "ok": true,
  "error": ""
}
```

#### `reply`

A complete reply message to send to the user.

```json
{
  "type": "reply",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "content": "I can help you with coding tasks!",
  "format": "text"
}
```

**Fields:**

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `type` | string | yes | `"reply"` |
| `session_key` | string | yes | Target session. |
| `reply_ctx` | string | yes | Echoed from the original message. |
| `content` | string | yes | Reply text content. |
| `format` | string | no | `"text"` (default) or `"markdown"`. |

#### Opt-in private text turn receipts

On a plain text adapter, offer `private_text_turn_v1` in `register.capabilities`. Only use this extension when the same connection's successful `register_ack.accepted_capabilities` contains that exact value. The ordinary capability snapshot is unchanged. For an authorized direct plain-text message (not a command or attachment), set `receipt_mode: "private_text_turn_v1"` and provide nonempty project, user_id, msg_id, session_key and reply_ctx. Messages without a mode keep their existing behavior.

The originating socket receives the original string `msg_id`, `session_key` and `reply_ctx` on each receipt. Optional `{"type":"private_text_turn","event":"queued"}` is progress only. Committed text uses the existing `reply` with `format:"text"` and consecutive integer `part` starting at 1. Persist each (request, part) once. Identical text at different positions is valid. A terminal frame has `type:"private_text_turn", event:"end", outcome, parts`. Only `answered` with all 1…parts committed (at least one) confirms a complete text answer. `no_text` and `merged` have zero parts. `failed` and `cancelled` may retain partial text. At most 32 unique parts; a subsequent part fails the turn without emitting extra text. Reserve room for both the optional queue event and end.

Do not infer completion from an unmarked reply, typing, preview, silence or localized notice. Keep the original application deadline even after the first frame. On disconnect, expired authorization, missing parts or conflicting frames keep the outcome unconfirmed. No replay or resume is provided across registrations. A legacy host does not accept this capability.

#### Optional media on a private text turn

An adapter that can keep a media listener after the text is complete may also offer `private_turn_media_v1`. The same socket must have received both this capability and `private_text_turn_v1` in its registration acknowledgement. Opt in for each eligible direct text request with `media: {"mode":"private_turn_media_v1","kinds":["audio","image"],"expires_at_ms":<original Unix milliseconds>}`. Omit `media` on fallback. An extension offer does not enable the general audio/image capabilities. Do not send the message twice.

Every item uses the original socket and the text turn's three correlation strings. `{"type":"private_turn_media","event":"accepted","media_id":1,"kind":"audio"}` declares actual admitted work. IDs are consecutive within a turn. The existing audio/image frame delivers that item, adding the three keys and media_id. Alternatively, `private_turn_media` event `end` carries the same ID and kind, and outcome `failed` or `cancelled`. Persist each authorized item once. An agent result image may arrive before any text. Asynchronous speech can arrive after text completion.

The original text end settles text immediately. Its optional `media_pending` array lists exactly the previously accepted IDs still outstanding at that point. An empty set is omitted. No IDs may be added after that end. Close immediately with no outstanding items. Otherwise retain only the existing socket for those IDs, until their settlement, disconnection, revocation or the original deadline. No replay. Keep the original 300-second and 512-event limits, 32 unique text parts and at most 32 media items including one asynchronous speech item. Cap a decoded item at 4 MiB and the cumulative encoded payload at 16,777,224 bytes. The defined media are static PNG/JPEG and canonical 16 kHz mono PCM16 WAV (0.2–120 seconds). An application must validate bytes and authorization on receipt before exposing the attachment.

#### `reply_stream`

Streaming delta for real-time typing preview. Only sent if the adapter declared `"preview"` capability.

```json
{
  "type": "reply_stream",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "delta": "partial content...",
  "full_text": "accumulated full text so far...",
  "preview_handle": "platform-msg-id-789",
  "done": false
}
```

| Field | Type | Description |
|-------|------|-------------|
| `delta` | string | New text since last stream message. |
| `full_text` | string | Full accumulated text. Adapters can use this for "replace entire message" updates. |
| `preview_handle` | string | Handle returned by `preview_ack`. Empty on first stream message. |
| `done` | bool | `true` on the final stream message. |

#### `preview_start`

Requests the adapter to create an initial preview message (for streaming).

```json
{
  "type": "preview_start",
  "ref_id": "preview-req-001",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "content": "Thinking..."
}
```

The adapter should send the message and respond with `preview_ack` containing the platform message ID.

#### `update_message`

Requests the adapter to edit an existing message in-place. Used for streaming preview updates.

```json
{
  "type": "update_message",
  "session_key": "wechat:user123:user123",
  "preview_handle": "platform-msg-id-789",
  "content": "Updated text content..."
}
```

#### `delete_message`

Requests the adapter to delete a message (e.g., cleaning up preview messages).

```json
{
  "type": "delete_message",
  "session_key": "wechat:user123:user123",
  "preview_handle": "platform-msg-id-789"
}
```

#### `card`

Send a structured card to the user. Only sent if the adapter declared `"card"` capability; otherwise bothouse falls back to `reply` with `card.RenderText()`.

```json
{
  "type": "card",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "card": {
    "header": {
      "title": "Model Selection",
      "color": "blue"
    },
    "elements": [
      {
        "type": "markdown",
        "content": "Choose a model:"
      },
      {
        "type": "actions",
        "buttons": [
          {"text": "GPT-4", "btn_type": "primary", "value": "cmd:/model switch gpt-4"},
          {"text": "Claude", "btn_type": "default", "value": "cmd:/model switch claude"}
        ],
        "layout": "row"
      },
      {
        "type": "divider"
      },
      {
        "type": "note",
        "text": "Current: gpt-4"
      }
    ]
  }
}
```

See [Card Schema](#card-schema) for the full card element reference.

#### `buttons`

Send a message with inline buttons. Only sent if the adapter declared `"buttons"` capability.

```json
{
  "type": "buttons",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "content": "Allow tool execution: bash(rm -rf /tmp/old)?",
  "buttons": [
    [
      {"text": "✅ Allow", "data": "perm:req-123:allow"},
      {"text": "❌ Deny", "data": "perm:req-123:deny"}
    ]
  ]
}
```

`buttons` is a 2D array: each inner array is one row.

#### `typing_start`

Requests the adapter to show a typing indicator.

```json
{
  "type": "typing_start",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123"
}
```

#### `typing_stop`

Requests the adapter to hide the typing indicator.

```json
{
  "type": "typing_stop",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123"
}
```

#### `audio`

Send a voice/audio message. Only sent if the adapter declared `"audio"` capability.

```json
{
  "type": "audio",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "data": "<base64-encoded-audio>",
  "format": "mp3"
}
```

#### `image`

Send an image to the user. Only sent if the adapter declared `"image"` capability.

```json
{
  "type": "image",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "data": "<base64-encoded-image>",
  "mime_type": "image/png",
  "file_name": "screenshot.png"
}
```

#### `file`

Send a file to the user. Only sent if the adapter declared `"file"` capability.

```json
{
  "type": "file",
  "session_key": "wechat:user123:user123",
  "reply_ctx": "conv-abc-123",
  "data": "<base64-encoded-file>",
  "mime_type": "application/pdf",
  "file_name": "report.pdf"
}
```

#### `pong`

Response to `ping`.

```json
{
  "type": "pong",
  "ts": 1710000000000
}
```

#### `error`

Notify the adapter of a server-side error.

```json
{
  "type": "error",
  "code": "session_not_found",
  "message": "No active session for the given key"
}
```

---

## Data Schemas

### Capabilities

| Capability | Description | Enables |
|------------|-------------|---------|
| `text` | Basic text messaging (required) | `message`, `reply` |
| `image` | Sending/receiving images | `message.images`, `image` reply |
| `file` | Sending/receiving files | `message.files`, `file` reply |
| `audio` | Sending/receiving voice messages | `message.audio`, `audio` reply |
| `card` | Structured rich card rendering | `card` reply |
| `buttons` | Inline clickable buttons | `buttons` reply, `card_action` |
| `typing` | Typing indicator | `typing_start`, `typing_stop` |
| `update_message` | Edit existing messages | `update_message` |
| `preview` | Streaming preview (requires `update_message`) | `preview_start`, `reply_stream` |
| `delete_message` | Delete messages | `delete_message` |
| `reconstruct_reply` | Can reconstruct reply context from session_key | Enables cron/heartbeat messages |

If a capability is not declared, bothouse will automatically degrade:
- No `card` → cards are rendered as plain text via `RenderText()`.
- No `buttons` → buttons are omitted or rendered as text hints.
- No `preview` → streaming is disabled; only the final reply is sent.
- No `typing` → typing indicators are skipped.

### Image Object

```json
{
  "mime_type": "image/png",
  "data": "<base64-encoded>",
  "file_name": "screenshot.png"
}
```

### File Object

```json
{
  "mime_type": "application/pdf",
  "data": "<base64-encoded>",
  "file_name": "report.pdf"
}
```

### Audio Object

```json
{
  "mime_type": "audio/ogg",
  "data": "<base64-encoded>",
  "format": "ogg",
  "duration": 5
}
```

### Card Schema

A card consists of an optional header and a list of elements:

```json
{
  "header": {
    "title": "Card Title",
    "color": "blue"
  },
  "elements": [ ... ]
}
```

**Supported colors:** `blue`, `green`, `red`, `orange`, `purple`, `grey`, `turquoise`, `violet`, `indigo`, `wathet`, `yellow`, `carmine`.

#### Element Types

**Markdown**
```json
{"type": "markdown", "content": "**Bold** and _italic_"}
```

**Divider**
```json
{"type": "divider"}
```

**Actions (Button Row)**
```json
{
  "type": "actions",
  "buttons": [
    {"text": "Click Me", "btn_type": "primary", "value": "cmd:/do-something"}
  ],
  "layout": "row"
}
```

`btn_type`: `"primary"`, `"default"`, `"danger"`.  
`layout`: `"row"` (default), `"equal_columns"`.

**List Item (Description + Button)**
```json
{
  "type": "list_item",
  "text": "GPT-4 — Most capable model",
  "btn_text": "Select",
  "btn_type": "primary",
  "btn_value": "cmd:/model switch gpt-4"
}
```

**Select (Dropdown)**
```json
{
  "type": "select",
  "placeholder": "Choose a model",
  "options": [
    {"text": "GPT-4", "value": "cmd:/model switch gpt-4"},
    {"text": "Claude", "value": "cmd:/model switch claude"}
  ],
  "init_value": "cmd:/model switch gpt-4"
}
```

**Note (Footnote)**
```json
{
  "type": "note",
  "text": "Tip: use /help to see all commands",
  "tag": "optional-machine-tag"
}
```

---

## Session Key Format

Session keys follow the pattern:

```
{platform}:{scope}:{user_id}
```

- **platform**: The `platform` name from registration (e.g., `wechat`).
- **scope**: A grouping scope — could be a group/channel ID, or the same as `user_id` for 1-on-1 chats.
- **user_id**: The unique user identifier.

Examples:
- `wechat:user123:user123` — personal DM
- `wechat:group456:user123` — user in a group chat
- `matrix:room789:alice` — Matrix room

The adapter is responsible for constructing consistent session keys.

---

## Session Management REST API

In addition to the WebSocket protocol for real-time messaging, the Bridge Server exposes HTTP REST endpoints on the same port for session management. This allows adapters to list, create, switch, and delete sessions without requiring the separate Management API.

### Authentication

The same token used for WebSocket connections applies to REST endpoints:

| Method | Example |
|--------|---------|
| Header | `Authorization: Bearer your-secret` |
| Query param | `?token=your-secret` |

### Response Format

All responses use the same envelope as the Management API:

```json
{"ok": true, "data": { ... }}
{"ok": false, "error": "message"}
```

### Endpoints

All endpoints are relative to the Bridge Server base URL (e.g., `http://localhost:9810`).

#### GET /bridge/sessions

Lists sessions for a given session key prefix (typically `platform:chatId`).

**Query parameters:**

| Param | Type | Required | Description |
|-------|------|----------|-------------|
| `session_key` | string | yes | The session key to list sessions for (e.g., `wechat:user123:user123`). |

**Response:**

```json
{
  "ok": true,
  "data": {
    "sessions": [
      {
        "id": "s1",
        "name": "default",
        "history_count": 12
      },
      {
        "id": "s2",
        "name": "work",
        "history_count": 5
      }
    ],
    "active_session_id": "s1"
  }
}
```

---

#### POST /bridge/sessions

Creates a new named session.

**Request body:**

```json
{
  "session_key": "wechat:user123:user123",
  "name": "work"
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `session_key` | string | yes | Session key for the user. |
| `name` | string | no | Human-readable session name. Defaults to `"default"`. |

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "s3",
    "name": "work",
    "message": "session created"
  }
}
```

---

#### GET /bridge/sessions/{id}

Returns session detail with message history.

**Query parameters:**

| Param | Type | Default | Description |
|-------|------|---------|-------------|
| `session_key` | string | (required) | Session key to identify the project context. |
| `history_limit` | int | 50 | Max history entries to return. |

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "s1",
    "name": "default",
    "history": [
      {"role": "user", "content": "Hello"},
      {"role": "assistant", "content": "Hi! How can I help?"}
    ]
  }
}
```

---

#### DELETE /bridge/sessions/{id}

Deletes a session and its history.

**Query parameters:**

| Param | Type | Required | Description |
|-------|------|----------|-------------|
| `session_key` | string | yes | Session key to identify the project context. |

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "session deleted"
  }
}
```

---

#### POST /bridge/sessions/switch

Switches the active session for a session key.

**Request body:**

```json
{
  "session_key": "wechat:user123:user123",
  "target": "s2"
}
```

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `session_key` | string | yes | Session key. |
| `target` | string | yes | Session ID or name to switch to. |

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "session switched",
    "active_session_id": "s2"
  }
}
```

---

## Error Handling

### Reconnection

If the WebSocket connection drops, the adapter should:

1. Wait with exponential backoff (starting at 1s, max 60s).
2. Reconnect and send a new `register` message.
3. Resume normal operation — bothouse maintains session state independently of the connection.

### Message Ordering

Messages within a single WebSocket connection are ordered. bothouse processes adapter messages sequentially per session key.

### Timeouts

- **Ping interval**: Adapters should send `ping` at least every 30 seconds.
- **Connection timeout**: bothouse closes idle connections after 90 seconds without a ping.
- **Reply timeout**: If an agent takes too long, bothouse may send an error reply. The adapter does not need to handle this specially.

---

## Configuration Example

```toml
[bridge]
enabled = true
port = 9810
token = "a-strong-random-secret"

# Optional: restrict which adapters can connect (by platform name).
# Default: allow all registered adapters.
# allow_platforms = ["wechat", "matrix"]
```

No per-adapter project configuration is needed — adapters are associated with the **default project** or specify a `project` field in the `register` message to bind to a specific project.

---

## SDK Guidelines

When building an adapter, follow these guidelines:

1. **Keep it stateless** — the adapter should be a thin translation layer. All session state lives in bothouse.
2. **Handle reconnection** — network failures are normal. Implement exponential backoff.
3. **Declare capabilities honestly** — only declare capabilities your platform actually supports.
4. **Use `reply_ctx` faithfully** — always echo back the `reply_ctx` from the original message.
5. **Base64 for binary data** — images, files, and audio are transferred as base64-encoded strings.
6. **Log errors, don't crash** — if you receive an unknown message type, log it and continue.

### Minimal Adapter Example (Python pseudocode)

```python
import asyncio
import json
import websockets

async def main():
    uri = "ws://localhost:9810/bridge/ws?token=your-secret"
    async with websockets.connect(uri) as ws:
        # 1. Register
        await ws.send(json.dumps({
            "type": "register",
            "platform": "my-chat",
            "capabilities": ["text", "buttons"]
        }))
        ack = json.loads(await ws.recv())
        assert ack["ok"], f"Registration failed: {ack['error']}"

        # 2. Start message loop
        async def recv_loop():
            async for raw in ws:
                msg = json.loads(raw)
                if msg["type"] == "reply":
                    send_to_chat_platform(msg["reply_ctx"], msg["content"])
                elif msg["type"] == "buttons":
                    send_buttons_to_chat(msg["reply_ctx"], msg["content"], msg["buttons"])
                # ... handle other types

        async def send_loop():
            while True:
                chat_msg = await get_next_chat_message()
                await ws.send(json.dumps({
                    "type": "message",
                    "msg_id": chat_msg.id,
                    "session_key": f"my-chat:{chat_msg.user_id}:{chat_msg.user_id}",
                    "user_id": chat_msg.user_id,
                    "user_name": chat_msg.user_name,
                    "content": chat_msg.text,
                    "reply_ctx": chat_msg.conversation_id
                }))

        await asyncio.gather(recv_loop(), send_loop())

asyncio.run(main())
```

---

## Versioning

The protocol version is declared in the `register` message via `metadata.protocol_version`. The current version is `1`. bothouse will reject connections with incompatible versions and respond with a `register_ack` containing an error.

```json
{
  "type": "register",
  "platform": "my-chat",
  "capabilities": ["text"],
  "metadata": {
    "protocol_version": 1
  }
}
```
