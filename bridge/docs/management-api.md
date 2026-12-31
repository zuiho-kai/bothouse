# bothouse Management API Specification

> **Version:** 1.1-draft  
> **Status:** Draft — subject to change before implementation  
> **Last Updated:** 2026-03-24

---

## 1. Overview

The bothouse Management API is an HTTP-based REST API that enables external applications (web dashboards, TUI clients, GUI desktop apps, Mac tray apps) to manage and monitor bothouse instances. It complements the existing internal Unix socket API by providing a network-accessible, token-authenticated interface suitable for remote and local management tools.

### 1.1 Architecture

```
┌─────────────────────────────────────────────────────────────────────────┐
│                         bothouse Process                               │
│                                                                          │
│  ┌──────────────────┐    ┌──────────────────┐    ┌──────────────────┐  │
│  │  Unix Socket API │    │  Management API   │    │  Bridge Server   │  │
│  │  (internal)      │    │  (HTTP :9820)     │    │  (WebSocket)     │  │
│  └────────┬─────────┘    └────────┬─────────┘    └────────┬─────────┘  │
│           │                       │                       │             │
│           └───────────────────────┼───────────────────────┘             │
│                                   │                                      │
│                          ┌────────┴────────┐                            │
│                          │  Core Engine(s)  │                            │
│                          │  Projects       │                            │
│                          │  Sessions      │                            │
│                          │  Cron/Heartbeat │                            │
│                          └─────────────────┘                            │
└─────────────────────────────────────────────────────────────────────────┘
                                    │
              ┌─────────────────────┼─────────────────────┐
              │                     │                     │
     ┌────────┴────────┐   ┌───────┴───────┐   ┌─────────┴─────────┐
     │  Web Dashboard  │   │  TUI Client   │   │  Mac Tray App      │
     └─────────────────┘   └───────────────┘   └────────────────────┘
```

### 1.2 Design Principles

- **RESTful:** Resource-oriented URLs, standard HTTP methods
- **JSON:** All request/response bodies use `application/json`
- **Consistent envelope:** Every response uses `{"ok": true|false, "data"|"error": ...}`
- **Token auth:** Bearer token or query parameter for all endpoints

---

## 2. Configuration

### 2.1 Management Block

Add the following to `config.toml`:

```toml
[management]
enabled = true
port = 9820
token = "mgmt-secret"
```

| Field    | Type    | Default   | Description                                      |
|----------|---------|-----------|--------------------------------------------------|
| `enabled`| boolean | `false`   | Enable the Management API server                 |
| `port`   | integer | `9820`    | TCP port to listen on                            |
| `token`  | string  | (required)| Shared secret for authentication                 |

When `enabled` is `false`, the Management API is not started. The token should be a strong, random string (e.g. 32+ characters).

### 2.2 Base URL

All endpoints are relative to:

```
http://<host>:<port>/api/v1
```

Example: `http://localhost:9820/api/v1/status`

---

## 3. Authentication

Every request must include a valid token. Two methods are supported:

### 3.1 Bearer Token (Recommended)

```
Authorization: Bearer <token>
```

Example:

```bash
curl -H "Authorization: Bearer mgmt-secret" http://localhost:9820/api/v1/status
```

### 3.2 Query Parameter

```
GET /api/v1/status?token=mgmt-secret
```

> **Note:** Query parameter auth is provided for environments where setting headers is difficult. Prefer Bearer token for security (tokens in URLs may be logged).

### 3.3 Unauthorized Response

If the token is missing or invalid:

- **HTTP Status:** `401 Unauthorized`
- **Body:**

```json
{
  "ok": false,
  "error": "unauthorized: missing or invalid token"
}
```

---

## 4. Response Format

### 4.1 Success

```json
{
  "ok": true,
  "data": { ... }
}
```

### 4.2 Error

```json
{
  "ok": false,
  "error": "human-readable error message"
}
```

### 4.3 HTTP Status Codes

| Code | Meaning                                      |
|------|----------------------------------------------|
| 200  | Success                                      |
| 400  | Bad request (invalid body, missing params)   |
| 401  | Unauthorized (missing/invalid token)        |
| 404  | Resource not found (project, session, etc.) |
| 405  | Method not allowed                          |
| 500  | Internal server error                        |

---

## 5. Endpoint Reference

### 5.1 System

#### GET /api/v1/status

Returns system status and summary.

**Response:**

```json
{
  "ok": true,
  "data": {
    "version": "v1.2.0",
    "uptime_seconds": 3600,
    "connected_platforms": ["feishu", "telegram"],
    "projects_count": 2,
    "bridge_adapters": [
      {
        "platform": "custom",
        "project": "my-backend",
        "capabilities": ["text", "images"]
      }
    ]
  }
}
```

| Field                 | Type     | Description                                      |
|-----------------------|----------|--------------------------------------------------|
| `version`             | string   | bothouse version (e.g. `v1.2.0`)              |
| `uptime_seconds`      | number   | Process uptime in seconds                        |
| `connected_platforms` | string[] | Platform types currently connected               |
| `projects_count`      | number   | Number of configured projects                    |
| `bridge_adapters`     | array   | External adapters connected via Bridge WebSocket |

---

#### GET /api/v1/activity

Returns a snapshot of running bridge sessions, delegated relay work, and active DSH channels. The response uses the existing management authentication and includes `Cache-Control: no-store`. It contains activity metadata only.

```json
{
  "ok": true,
  "data": {
    "projects": [
      {
        "name": "review",
        "display_name": "Review team",
        "sessions": [
          {"key": "turn:project:s1", "name": "Code review", "platform": "discord", "session_id": "s1"}
        ]
      }
    ],
    "dsh": {"status": "running"},
    "dsh_channels": [
      {"key": "3", "name": "planning", "members": ["Reviewer"]}
    ]
  }
}
```

- `projects` includes projects with busy sessions or active relay jobs. A session row has an opaque `key`, a `name` that may be empty, and an optional `platform`. `session_id` is present when the project session detail endpoint can resolve the session. Relay rows have `relay: true`.
- `dsh_channels` includes channels with online members currently working. Its `key` is the DSH channel ID, and `members` contains display names. Local bridge bots are represented on the bridge side.
- `dsh.status` is `running`, `stopped`, or `error`. When DSH cannot be read, `dsh_channels` is empty and bridge activity is still returned. An error may include `dsh.error`.
- `channel_key` groups live rows by channel across projects. It is opaque and can be absent when no channel is known. A
  bridge row may also include `channel_name` when the platform reported one.
- A relay row uses the channel where the delegated work runs. Its optional `relay_from` reports the source project, display
  name, platform and channel key. A source channel can participate without an open bridge session. The relay does not
  identify an originating saved session or carry the message body.
- `channel_leads` maps active channel keys to the established lead's display name and any known model or agent type.
  Local DSH rooms use their effective lead. Bridge teams use the configured or selected primary where the channel is
  associated with that team. Channels without an established lead have no entry.
- Both arrays are empty when their respective source has no running work. The snapshot is based on busy state at request time, and rows leave the snapshot when execution ends.

---

#### POST /api/v1/restart

Triggers a graceful restart. The process will shut down cleanly and exec itself. A "restart successful" message may be sent to the session that initiated the restart (if applicable).

**Request body (optional):**

```json
{
  "session_key": "telegram:123:456",
  "platform": "telegram"
}
```

If provided, the restart notification will be sent to the specified session after the new process starts.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "restart initiated"
  }
}
```

---

#### POST /api/v1/reload

Reloads configuration from disk without restarting the process. New projects may be added; removed projects are stopped. Changed project settings take effect.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "config reloaded",
    "projects_added": ["new-project"],
    "projects_removed": [],
    "projects_updated": ["my-backend"]
  }
}
```

---

#### GET /api/v1/config

Returns the current configuration file as TOML text with secrets redacted. The panel's System → Config page renders this text as-is, so comments, key order and formatting are preserved — only credential values change.

**Query parameters:** None

**Response:** `text/plain; charset=utf-8`, the config file with every credential-looking value replaced by `"***"`:

```toml
[management]
port = 51442
token = "***"

[feishu]
app_id = "cli_xxxxxxxx"     # not a secret, kept as written
app_secret = "***"

[[projects.agent.providers]]
name = "anthropic"
api_key = "***"
max_tokens = 8192           # token counters are not secrets
```

Redaction is by key name, case- and separator-insensitive, and applies recursively through tables, arrays and inline tables (`env = { ANTHROPIC_API_KEY = "***", REGION = "us" }`). A key is masked when it contains `secret`, `password`, `credential`, `api_key`, `private_key` or `access_key`, or ends in `token`, `_aes_key`, `encrypt_key` or `_signing_key`. Names that only locate a credential — `token_endpoint`, `token_url`, `credentials_file` — and counters such as `max_tokens`, `min_tokens`, `max_context_tokens` are left alone.

If the file cannot be read or redacted the endpoint returns an error and no content, so a failure never leaks secrets.

---

#### GET /api/v1/logs

Returns recent log entries.

**Query parameters:**

| Param   | Type   | Default | Description                          |
|---------|--------|---------|--------------------------------------|
| `level` | string | `info`  | Minimum level: `debug`, `info`, `warn`, `error` |
| `limit` | int    | `100`   | Max entries to return (1–1000)       |

**Response:**

```json
{
  "ok": true,
  "data": {
    "entries": [
      {
        "time": "2026-03-10T10:30:00Z",
        "level": "info",
        "message": "api server started",
        "attrs": {"socket": "/home/user/.bothouse/run/api.sock"}
      }
    ]
  }
}
```

---

### 5.2 Projects

#### GET /api/v1/projects

Lists all projects with a summary.

**Response:**

```json
{
  "ok": true,
  "data": {
    "projects": [
      {
        "name": "my-backend",
        "agent_type": "claudecode",
        "platforms": ["feishu", "telegram"],
        "sessions_count": 3,
        "heartbeat_enabled": true
      }
    ]
  }
}
```

---

#### GET /api/v1/projects/{name}

Returns detailed information for a single project.

**Path parameters:**

| Param  | Type   | Description        |
|--------|--------|--------------------|
| `name` | string | Project name       |

**Response:**

`platforms[].connected` is that platform's runtime readiness, not "it is written in
config.toml": a platform that failed to start, or an async one still reconnecting, is
listed with `"connected": false`. The bridge transport is reported under `bridge` in
`GET /api/v1/status` and is not listed here.

```json
{
  "ok": true,
  "data": {
    "name": "my-backend",
    "agent_type": "claudecode",
    "platforms": [
      {
        "type": "feishu",
        "connected": true
      },
      {
        "type": "telegram",
        "connected": true
      }
    ],
    "sessions_count": 3,
    "active_session_keys": ["telegram:123:456", "feishu:ou_xxx:chat_xxx"],
    "heartbeat": {
      "enabled": true,
      "paused": false,
      "interval_mins": 30,
      "session_key": "telegram:123:456"
    },
    "settings": {
      "quiet": false,
      "admin_from": "user1,user2",
      "language": "en",
      "disabled_commands": ["restart", "upgrade"]
    }
  }
}
```

**Error (404):**

```json
{
  "ok": false,
  "error": "project not found: my-backend"
}
```

---

#### PATCH /api/v1/projects/{name}

Updates project settings. Only provided fields are updated.

**Request body:**

```json
{
  "quiet": true,
  "admin_from": "user1,user2,user3",
  "language": "zh",
  "disabled_commands": ["restart", "upgrade", "cron"]
}
```

| Field               | Type     | Description                                              |
|---------------------|----------|----------------------------------------------------------|
| `quiet`             | boolean  | Suppress thinking/tool progress messages                 |
| `admin_from`        | string   | Comma-separated user IDs for privileged commands; `"*"` = all |
| `language`          | string   | UI language: `en`, `zh`, `zh-TW`, `ja`, `es`             |
| `disabled_commands` | string[] | Commands to disable (e.g. `restart`, `upgrade`, `cron`)  |
| `platform_allow_from` | object | Writes `allow_from` per platform type, e.g. `{"qq": "12345", "discord": "user1,user2"}`; keys match the platform `type` case-insensitively. This is the **single writer** of `allow_from`: `PATCH /projects/{name}/qq/settings` and the `qqbot` panel answer `400` when sent it. `""` clears that platform's allow list |

**Response:**

```json
{
  "ok": true,
  "data": {
    "name": "my-backend",
    "settings": {
      "quiet": true,
      "admin_from": "user1,user2,user3",
      "language": "zh",
      "disabled_commands": ["restart", "upgrade", "cron"]
    }
  }
}
```

---

#### GET /api/v1/projects/{name}/qq/settings

Reads the saved OneBot v11 (`qq`) connection settings of a project. The access
token is never returned — `token_set` only says whether one is stored. A project
with no `qq` platform answers `200` with `configured: false`. This route works
whether or not the project's engine is running.

**Response:**

```json
{
  "ok": true,
  "data": {
    "configured": true,
    "settings": {
      "ws_url": "ws://127.0.0.1:3001",
      "http_url": "http://127.0.0.1:3000",
      "token_set": true,
      "allow_from": "12345",
      "share_session_in_channel": false,
      "split_bubbles": false,
      "allow_groups_with": "",
      "command_allow_from": "",
      "save_images_dir": "",
      "allow_qzone": false,
      "allow_avatar": false
    }
  }
}
```

---

#### PATCH /api/v1/projects/{name}/qq/settings

Saves a partial update. Only the fields present in the body change; an unknown
field is a `400`. For the string fields, `""` removes the key from
`config.toml`, which is how the adapter reads "not set". Booleans are tri-state:
omitting one leaves it alone, and an explicit `false` is written as `false`.

| Field | Type | Description |
|-------|------|-------------|
| `ws_url` | string | OneBot forward WebSocket URL; required when set, must be `ws://` or `wss://` |
| `http_url` | string | OneBot HTTP API URL for file sends; `""` removes it |
| `token` | string | Access token; omitted keeps it, `""` removes it |
| `share_session_in_channel` | boolean | Group members share one agent session |
| `split_bubbles` | boolean | One message per blank-line paragraph (`platform/qq`) |
| `allow_groups_with` | string | Comma-separated QQ IDs whose groups may also be answered |
| `command_allow_from` | string | Who may submit slash-prefixed commands; `""` keeps the default |
| `save_images_dir` | string | Where received images are also stored; `""` stops storing |
| `allow_qzone` | boolean | Read/post/replace/delete this account's own 说说 (NapCat extension) |
| `allow_avatar` | boolean | Change this account's own avatar (NapCat extension) |

`allow_from` is **not** writable here: it has a single writer, `PATCH
/api/v1/projects/{name}` with `platform_allow_from`. Sending it answers `400`
instead of silently doing nothing.

**Request body:**

```json
{
  "split_bubbles": true,
  "allow_groups_with": "12345,67890",
  "save_images_dir": "/path/to/received-images"
}
```

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "qq settings saved",
    "changed": ["split_bubbles", "allow_groups_with", "save_images_dir"],
    "restart_required": true,
    "settings": { "ws_url": "ws://127.0.0.1:3001", "split_bubbles": true }
  }
}
```

`changed` lists only the fields that actually differ from what was stored, and
`restart_required` follows it: an unchanged save reports `false` and does not
rewrite the file. The platform reads these options when the project starts, so a
change takes effect after a restart.

Errors: `404` unknown project, `400` invalid value / no `qq` platform / read-only
`allow_from`, `503` when the management API has no settings callbacks wired.

---

#### GET /api/v1/projects/{name}/qqbot/settings

Reads a project's saved official QQ Bot (`qqbot`) settings. **Neither the AppID nor
the AppSecret is returned**: `app_id_set` / `app_secret_set` only say whether one is
stored, because the panel neither prefills nor shows them; a different AppID means
adding a new Bot. A project with no `qqbot` platform answers `200` with
`configured: false`. Works whether or not the engine is running.

**Response:**

```json
{
  "ok": true,
  "data": {
    "configured": true,
    "settings": {
      "app_id_set": true,
      "app_secret_set": true,
      "sandbox": false,
      "allow_from": "OPEN_ID_1",
      "share_session_in_channel": false,
      "markdown_support": false
    }
  }
}
```

---

#### PATCH /api/v1/projects/{name}/qqbot/settings

Saves a partial update. Only the fields present in the body change; an unknown field
is a `400`. Booleans are tri-state: omitting one leaves it alone, and an explicit
`false` is written as `false`.

| Field | Type | Description |
|-------|------|-------------|
| `app_secret` | string | Rotate the AppSecret; **an empty or omitted value keeps the stored one** and is never read as "delete the credential" |
| `sandbox` | boolean | Use the sandbox API instead of production |
| `share_session_in_channel` | boolean | Group members share one agent session |
| `markdown_support` | boolean | Send Markdown messages (the bot needs that permission in the QQ console) |

`app_id` is not writable here: it is the bot's identity, the panel neither shows nor
edits it, and a different one means adding a new Bot. `allow_from` is **not**
writable here either: only `PATCH /api/v1/projects/{name}` with `platform_allow_from`
writes it, and sending it answers `400`.

**Request body:**

```json
{
  "sandbox": true,
  "markdown_support": true
}
```

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "qqbot settings saved",
    "changed": ["sandbox", "markdown_support"],
    "restart_required": true,
    "settings": { "app_id_set": true, "sandbox": true, "markdown_support": true }
  }
}
```

`changed` lists only the fields that actually differ; an unchanged save reports
`restart_required: false` and does not rewrite the file. The adapter reads these
options when the project starts, so a change takes effect after a restart.

Errors: `404` unknown project, `400` invalid value / no `qqbot` platform / read-only
`allow_from`, `503` when no settings callbacks are wired. A config read/write failure
is a `500` with one fixed sentence; the detail goes to the log.

---

### 5.3 Sessions

Sessions are conversation contexts within a project. A session is identified by a `session_key` (format: `platform:chatId:userId`) and optionally by an internal `id` for named sessions (e.g. `/new work` creates a named session).

#### GET /api/v1/projects/{name}/sessions

Lists sessions for a project with summary info including the last message preview.

The optional `reset_session_key` query returns a `reset_target` containing the routing key, current storage `session_id` (empty when unbound), and opaque activation `revision`. After confirming the target, send those fields unchanged as `reset_target` on a Bridge `confirmed_new_session` frame with the usual project, key, user, unique `msg_id` and `content: "/new"`. The originating connection receives `session_reset_result` with the request ID, project, key, `ok` and `active_session_id`. Switching away and back, replaying a completed reset or restarting the instance invalidates the confirmation. If disconnected, read back the active session before any further action.

**Response:**

```json
{
  "ok": true,
  "data": {
    "sessions": [
      {
        "id": "sess_abc123",
        "session_key": "telegram:123:456",
        "name": "work",
        "platform": "telegram",
        "agent_type": "claudecode",
        "active": true,
        "live": true,
        "history_count": 12,
        "created_at": "2026-03-10T09:00:00Z",
        "updated_at": "2026-03-10T10:30:00Z",
        "last_message": {
          "role": "assistant",
          "content": "Done! The tests are passing now...",
          "timestamp": "2026-03-10T10:30:00Z"
        },
        "user_name": "Alice",
        "chat_name": "dev-channel"
      }
    ],
    "active_keys": {
      "telegram:123:456": "telegram"
    }
  }
}
```

| Field          | Type    | Description                                                       |
|----------------|---------|-------------------------------------------------------------------|
| `active`       | boolean | Whether this is the selected session for its user key             |
| `live`         | boolean | Whether there is a running agent process for this session         |
| `last_message` | object  | Preview of the last message (role, content truncated to 200 chars, timestamp). `null` if no history. |
| `user_name`    | string  | Display name of the user (from platform metadata)                 |
| `chat_name`    | string  | Name of the chat/channel (from platform metadata)                 |
| `active_keys`  | object  | Map of session keys with active agent connections → platform name |

---

#### POST /api/v1/projects/{name}/sessions

Creates a new session.

**Request body:**

```json
{
  "session_key": "telegram:123:456",
  "name": "work"
}
```

| Field        | Type   | Required | Description                          |
|--------------|--------|----------|--------------------------------------|
| `session_key`| string | yes      | Platform routing key (e.g. `telegram:123:456`) |
| `name`       | string | no       | Human-readable session name           |

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "sess_xyz789",
    "session_key": "telegram:123:456",
    "name": "work",
    "created_at": "2026-03-10T10:35:00Z"
  }
}
```

---

#### GET /api/v1/projects/{name}/sessions/{id}

Returns session detail including message history.

**Path parameters:**

| Param  | Type   | Description                          |
|--------|--------|--------------------------------------|
| `name` | string | Project name                         |
| `id`   | string | Session ID                           |

**Query parameters:**

| Param   | Type | Default | Description                    |
|---------|------|---------|--------------------------------|
| `history_limit` | int | 50 | Max history entries to return |
| `history_before` | int | end of history | Exclusive zero-based position. Use the previous response’s `history_start` to request the preceding page. |

Pages are chronological. At `history_start: 0` the reader has reached the beginning. A position beyond the current history returns HTTP 409; reload the session. In Chat or Sessions, scroll to the top and select **Load earlier messages** to read another page.

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "sess_abc123",
    "session_key": "telegram:123:456",
    "name": "work",
    "platform": "telegram",
    "agent_type": "claudecode",
    "agent_session_id": "as_xxx",
    "active": true,
    "live": true,
    "history_count": 12,
    "created_at": "2026-03-10T09:00:00Z",
    "updated_at": "2026-03-10T10:30:00Z",
    "history": [
      {
        "role": "user",
        "content": "Hello",
        "timestamp": "2026-03-10T09:00:05Z"
      },
      {
        "role": "assistant",
        "content": "Hi! How can I help?",
        "timestamp": "2026-03-10T09:00:10Z"
      }
    ]
  }
}
```

| Field   | Type    | Description                                                   |
|---------|---------|---------------------------------------------------------------|
| `live`  | boolean | Whether the session has an active agent process (can receive messages via `/send`) |

---

#### DELETE /api/v1/projects/{name}/sessions/{id}

Deletes a session and its history.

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

#### POST /api/v1/projects/{name}/sessions/switch

Switches the active session for a given session_key (e.g. when a user has multiple named sessions).

**Request body:**

```json
{
  "session_key": "telegram:123:456",
  "session_id": "sess_xyz789"
}
```

| Field         | Type   | Required | Description                    |
|---------------|--------|----------|--------------------------------|
| `session_key` | string | yes      | Platform routing key           |
| `session_id`  | string | yes      | Session ID to make active      |

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "active session switched",
    "active_session_id": "sess_xyz789"
  }
}
```

---

#### POST /api/v1/projects/{name}/send

Sends a message to a session. The message is delivered to the agent as if the user had sent it via the platform. **Requires the session to be live** (i.e., have an active agent process). Check the `live` field from session detail to verify before sending.

**Request body:**

```json
{
  "session_key": "telegram:123:456",
  "message": "Review the latest commit"
}
```

| Field         | Type   | Required | Description                    |
|---------------|--------|----------|--------------------------------|
| `session_key`| string | yes      | Platform routing key           |
| `message`    | string | yes      | Text to send to the agent      |

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "message sent"
  }
}
```

---

### 5.4 Providers

Providers are API backends (e.g. Anthropic, OpenAI, custom endpoints) that supply the AI model for a project's agent.

#### GET /api/v1/projects/{name}/providers

Lists providers with active indicator.

**Response:**

```json
{
  "ok": true,
  "data": {
    "providers": [
      {
        "name": "anthropic",
        "active": true,
        "model": "claude-sonnet-4-20250514",
        "base_url": ""
      },
      {
        "name": "relay",
        "active": false,
        "model": "claude-sonnet-4-20250514",
        "base_url": "https://api.relay.example.com"
      }
    ],
    "active_provider": "anthropic"
  }
}
```

---

#### POST /api/v1/projects/{name}/providers

Adds a new provider.

**Request body:**

```json
{
  "name": "relay",
  "api_key": "sk-xxx",
  "base_url": "https://api.relay.example.com",
  "model": "claude-sonnet-4-20250514",
  "thinking": "disabled",
  "env": {
    "CLAUDE_CODE_USE_BEDROCK": "1",
    "AWS_PROFILE": "bedrock"
  }
}
```

| Field     | Type            | Required | Description                              |
|-----------|-----------------|----------|------------------------------------------|
| `name`    | string          | yes      | Provider identifier                      |
| `api_key` | string          | no*      | API key (*required if no `env`)          |
| `base_url`| string          | no       | Custom API endpoint                      |
| `model`   | string          | no       | Model override                           |
| `thinking`| string          | no       | `"disabled"` for providers without adaptive thinking |
| `env`     | object (k/v)    | no       | Extra environment variables              |

**Response:**

```json
{
  "ok": true,
  "data": {
    "name": "relay",
    "message": "provider added"
  }
}
```

---

#### DELETE /api/v1/projects/{name}/providers/{provider}

Removes a provider. The active provider cannot be removed; switch first.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "provider removed"
  }
}
```

**Error (400):**

```json
{
  "ok": false,
  "error": "cannot remove active provider; switch to another first"
}
```

---

#### POST /api/v1/projects/{name}/providers/{provider}/activate

Switches the active provider.

**Response:**

```json
{
  "ok": true,
  "data": {
    "active_provider": "relay",
    "message": "provider activated"
  }
}
```

---

#### GET /api/v1/projects/{name}/models

Lists available models for the project's agent type.

`?refresh=1` asks an agent that supports `core.ModelRefresher` (ACP: a fresh session
handshake) for its current catalog instead of the one remembered from its last session.
The regular call stays cheap and may answer from that cache. A refresh that fails returns
an error (`502`) rather than the old list.

**Response:**

```json
{
  "ok": true,
  "data": {
    "models": [
      "claude-sonnet-4-20250514",
      "claude-3-5-sonnet-20241022",
      "claude-3-opus-20240229"
    ],
    "current": "claude-sonnet-4-20250514"
  }
}
```

---

#### GET /api/v1/projects/{name}/model?session_key=...

Returns the selected or recorded model for the active conversation on the given session key. Pass `session_id` to look up a specific conversation from the project session list. Older conversations return their last recorded model. The model is empty when unavailable.

#### POST /api/v1/projects/{name}/model

Sets the model for the project.

**Request body:**

```json
{
  "model": "claude-3-5-sonnet-20241022"
}
```

**Response:**

```json
{
  "ok": true,
  "data": {
    "model": "claude-3-5-sonnet-20241022",
    "message": "model updated"
  }
}
```

---

### 5.5 Cron Jobs

#### GET /api/v1/cron

Lists all cron jobs, optionally filtered by project.

**Query parameters:**

| Param     | Type   | Description        |
|-----------|--------|--------------------|
| `project` | string | Filter by project  |

**Response:**

```json
{
  "ok": true,
  "data": {
    "jobs": [
      {
        "id": "cron_abc123",
        "project": "my-backend",
        "session_key": "telegram:123:456",
        "cron_expr": "0 6 * * *",
        "prompt": "Summarize GitHub trending",
        "exec": "",
        "work_dir": "",
        "description": "Daily GitHub Trending",
        "enabled": true,
        "silent": true,
        "created_at": "2026-03-10T08:00:00Z",
        "last_run": "2026-03-10T06:00:00Z",
        "last_error": ""
      }
    ]
  }
}
```

---

#### POST /api/v1/cron

Adds a cron job. Either `prompt` or `exec` must be provided, not both. `session_key` is required for both kinds: the run posts its start notice and result to that chat, so a job without one is rejected with `400 session_key is required` (it used to be persisted and then fail at fire-time).

**Request body (prompt job):**

```json
{
  "project": "my-backend",
  "session_key": "telegram:123:456",
  "cron_expr": "0 6 * * *",
  "prompt": "Summarize GitHub trending",
  "description": "Daily GitHub Trending",
  "silent": true
}
```

**Request body (exec job):**

```json
{
  "project": "my-backend",
  "session_key": "telegram:123:456",
  "cron_expr": "0 9 * * 1",
  "exec": "npm run weekly-report",
  "work_dir": "/path/to/project",
  "description": "Weekly Report",
  "silent": false
}
```

| Field        | Type    | Required | Description                                    |
|--------------|---------|----------|------------------------------------------------|
| `project`    | string  | no*      | Project name (*required if multiple projects) |
| `session_key`| string  | yes      | Chat the job reports to when it fires (`platform:chatId[:userId]`, e.g. `qq:10001`); required for exec jobs too |
| `cron_expr`  | string  | yes      | Cron expression (5 or 6 fields)                |
| `prompt`     | string  | no*      | Prompt to send (*required if no `exec`)        |
| `exec`       | string  | no*      | Shell command (*required if no `prompt`)       |
| `work_dir`   | string  | no       | Working directory for exec                    |
| `description`| string  | no       | Human-readable label                           |
| `silent`     | boolean | no       | Suppress start notification                   |
| `session_mode` | string | no       | `reuse` (default) or `new_per_run` — new agent session each run |
| `timeout_mins` | int    | no       | Scheduler wait per run: omit = 30 min, `0` = no time limit |

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "cron_xyz789",
    "project": "my-backend",
    "session_key": "telegram:123:456",
    "cron_expr": "0 6 * * *",
    "prompt": "Summarize GitHub trending",
    "description": "Daily GitHub Trending",
    "enabled": true,
    "created_at": "2026-03-10T10:40:00Z"
  }
}
```

---

#### DELETE /api/v1/cron/{id}

Deletes a cron job.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "cron job deleted"
  }
}
```

#### POST /api/v1/cron/{id}/exec

Triggers an existing cron job immediately. Disabled jobs can still be triggered manually.
`/api/v1/cron/{id}/run` is accepted as a compatibility alias.

**Response:**

```json
{
  "ok": true,
  "data": {
    "id": "cron_xyz789",
    "status": "triggered"
  }
}
```

---

### 5.6 Heartbeat

Heartbeat runs periodic prompts in a session (e.g. "check inbox") to keep the agent aware of the environment.

#### GET /api/v1/projects/{name}/heartbeat

Returns heartbeat status.

**Response:**

```json
{
  "ok": true,
  "data": {
    "enabled": true,
    "paused": false,
    "interval_mins": 30,
    "only_when_idle": true,
    "session_key": "telegram:123:456",
    "silent": true,
    "run_count": 42,
    "error_count": 0,
    "skipped_busy": 5,
    "last_run": "2026-03-10T10:00:00Z",
    "last_error": ""
  }
}
```

---

#### PUT /api/v1/projects/{name}/heartbeat

Switches the heartbeat on or off without editing `config.toml`; takes effect at once and survives a restart. Answers the status (as GET). Body: `{"enabled": true, "interval_mins": 60, "session_key": "cloud_web:room-1"}`. Without `session_key` it keeps its channel, or uses the chat a person last spoke in. `409` = it could not be switched on (the reason is in `error`).

#### POST /api/v1/projects/{name}/heartbeat/pause

Pauses heartbeat.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "heartbeat paused"
  }
}
```

---

#### POST /api/v1/projects/{name}/heartbeat/resume

Resumes heartbeat.

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "heartbeat resumed"
  }
}
```

---

#### POST /api/v1/projects/{name}/heartbeat/run

Triggers heartbeat immediately (one-shot).

**Response:**

```json
{
  "ok": true,
  "data": {
    "message": "heartbeat triggered"
  }
}
```

---

#### POST /api/v1/projects/{name}/heartbeat/interval

Sets the heartbeat interval.

**Request body:**

```json
{
  "minutes": 15
}
```

**Response:**

```json
{
  "ok": true,
  "data": {
    "interval_mins": 15,
    "message": "interval updated"
  }
}
```

---

### 5.7 Bridge

#### GET /api/v1/bridge/adapters

Lists connected bridge adapters (external platforms via WebSocket).

**Response:**

```json
{
  "ok": true,
  "data": {
    "adapters": [
      {
        "platform": "custom",
        "project": "my-backend",
        "capabilities": ["text", "images", "files"],
        "connected_at": "2026-03-10T09:00:00Z"
      }
    ]
  }
}
```

---

### 5.8 Social (QQ 说说 / avatar, optional)

These routes act as the bot's own QQ account: a 说说 is visible to other people and an
avatar is visible everywhere. Both are **off by default** and stay unavailable until the
project's `qq` platform options turn them on:

```toml
[projects.platforms.options]
allow_qzone = true    # list / post / delete this account's own 说说
allow_avatar = true   # change this account's own avatar
```

They are capability-based, not platform-name-based: a project whose platform does not
implement the capability answers `not_supported` instead of guessing by platform name.
Nothing here runs on a schedule — posting on a timer is the cron section's job and stays a
separate decision.

#### GET /api/v1/projects/{name}/social

Reads the capability flags and the account's own recent posts (newest first).

**Query:** `limit` — how many posts to read (default 20, max 50).

**Response:**

```json
{
  "ok": true,
  "data": {
    "status": "ready",
    "platform": "qq",
    "capabilities": {
      "list_moments": true,
      "post_moment": true,
      "remove_moment": true,
      "replace_moment": true,
      "set_avatar": true,
      "disabled_reason": ""
    },
    "moments": [
      {
        "id": "d43708d9240ae56ae9670e00",
        "text": "今天画了张图",
        "time": "2026-11-05T06:21:06+08:00",
        "images": [],
        "private": false,
        "private_known": true
      }
    ]
  }
}
```

`status` is one of:

| status | meaning |
|--------|---------|
| `ready` | the actions are on; `moments` holds the list |
| `off` | the capability exists but config has not turned it on; `message` names the config key |
| `error` | reading the list failed; `message` says why, the write actions still follow `capabilities` |
| `not_supported` | this project's platform cannot do it at all |

`moments` is always an array (`[]`, never `null`), so a panel can read `.length` directly.

`private` and `private_known` are two fields, not one. `private_known: true` means the platform
actually answered: `private: false` is "everyone can see it", `private: true` is "only some
people (or nobody but the owner) can". `private_known: false` means it **did not answer** —
`private` then carries no meaning and a client must not read it as "public". The QQ side gets
this from `is_private` on each row of `get_qzone_msg_list`; a row without that field, or with a
value that is not a boolean / a number / a numeric string, comes back as unknown.

One thing that field cannot tell you, and that matters for replace: on the SnowLuma path
`is_private` is a required boolean, so it is essentially always present — and the upstream fills
in `false` when the raw `secret` it is derived from is missing. A `private: false` row can
therefore mean either "really visible to everyone" or "the audience was never read", and the two
are indistinguishable here. Treat `private_known && !private` as "nothing says this is limited",
not as proof that it is public.

---

#### POST /api/v1/projects/{name}/social/moment

Publishes one 说说 (text only for now; pictures go through the QQ client's own picture path).

**Request body:**

```json
{ "text": "今天画了张图" }
```

**Response:**

```json
{ "ok": true, "data": { "moment": { "id": "stub01", "text": "今天画了张图", "time": "2026-11-05T06:21:06+08:00", "images": [], "private": false, "private_known": true } } }
```

Errors: `400` empty text, `403` the action is off (message names `allow_qzone`), `501` the
platform cannot post, `502` the OneBot implementation rejected it (the message names the
upstream action and says to upgrade NapCat when the extension is missing).

---

#### POST /api/v1/projects/{name}/social/moment/replace

Replaces one existing post's words. One action in one call, not the panel posting a new one
and then deleting the old one as two separate steps — that way a failure in between leaves
two posts or none.

**Request body:**

```json
{ "id": "d43708d9240ae56ae9670e00", "text": "Said it differently", "accept_audience_change": true }
```

`accept_audience_change` is required and defaults to `false`: without it the route answers `400`
and publishes nothing. It is the caller's statement that the person was shown that replacing may
change who can see the post, and that deleting the old one is final. See **Visibility** below for
why the server cannot answer that question itself.

**Response:**

```json
{ "ok": true, "data": { "moment": { "id": "new-tid", "text": "Said it differently", "time": "2026-11-08T06:00:00+08:00", "images": [], "private": false, "private_known": true } } }
```

**Order and failure** (important): QQ空间 has no upstream call that edits a post's words; it
has publish, delete, read and visibility only. So the implementation **publishes the new post
first and only then deletes the old one**, and the order cannot be reversed. **This is not an
atomic swap.** There are three outcomes:

1. **Clean replace**: new post out, old post deleted → `200`, `data.moment` is the new post.
2. **Publish failed** → the old post is **untouched** and no extra post exists; non-2xx, and the
   message says the old one is kept as it was.
3. **Partial**: the new post went out but the old one survived — the delete failed, or the
   upstream gave no tid for the new post so it cannot be known which one to remove. The route
   answers non-2xx with `ok:false`, the message says both posts now exist (or likely do), and the
   **same body carries `moment`** (the new post) so the panel can show it and re-read the list:

```json
{ "ok": false, "error": "replace: the new post is out (tid=…) but the old … could not be removed; there are two posts now", "moment": { "id": "new-tid", "text": "…" } }
```

In that state **pressing replace again publishes another copy**; the panel does not retry by
itself — the extra post has to be deleted first.

**Pictures**: replace only changes the words; it takes no image parameter. Pictures on the old
post are read back by the platform itself (looked up by tid among the most recent 50 posts) and
published with the new post, so "replace" never drops them. When the old post cannot be read back
(too old, outside those 50, or the list call failed) **nothing is published at all**: the call
fails and the original stays. The same holds when a row says it has pictures but one of them
comes back without a URL — carrying the rest over and dropping that one would delete a picture
the caller never agreed to lose. Better no replace than a picture-less copy after deleting the
one with pictures.

**Visibility**: there are three answers to "who can see the old post", and they are not
interchangeable. Two of them stop the call before anything is published (`400`, `ErrSocialCannotReplace`
on the wire: "this post cannot be replaced as it is"):

- `private_known: false` — the list row said nothing, so this response is not the shape we know.
  It might have been public, it might have been limited to some people, and both are equally
  live: not a safe "everyone", so nothing is published or deleted.
- `private: true` — the old post is marked "visible to some people only". Upstream gives only a
  boolean (`is_private`, derived from whether `secret` is 0); it cannot tell friend-only,
  some-friends, private and hidden-from-some apart, and posting without `ugc_right` defaults to
  1 (everyone). Replacing that way would turn a restricted post into a public one, and deleting
  the old one makes it irreversible — change it in QQ by hand instead. This one is refused even
  when `accept_audience_change` is `true`: it is not a *possible* widening, it is a certain one.

The third answer is `private_known: true, private: false` — and it is the reason
`accept_audience_change` exists. The upstream derives that boolean from the raw `secret` field
and, when `secret` is missing, **fills in `false`**. So the value the bridge receives has two
possible origins that are byte-for-byte identical:

- the post is really visible to everyone (`secret` was 0), or
- the upstream never read the audience at all and substituted its own default.

Nothing else in the response separates them: `get_qzone_msg_detail` returns neither pictures nor
an audience field, the native list shape has no audience field either, and the row itself is just
one boolean. Rather than treat a default that arrived over the wire as permission to widen who
can see a post and then delete the original, the route asks the caller — and only goes ahead when
`accept_audience_change` is `true`, i.e. when a person was told exactly that and agreed. With the
flag set, the call proceeds as an ordinary replace; without it, `400` and no upstream write.

The panel does the same thing one level up: the replace editor has a checkbox that starts
unticked ("I understand replacing it may change who can see it") which is cleared every time the
editor is opened, and the save button stays disabled until it is ticked.

**Reading the list**: the QQ side asks `get_qzone_msg_list` for `format=snowluma` on purpose.
Without `format` the upstream switches to its other format as soon as a cursor is passed, and
that one carries no visibility field and a different picture shape — exactly the two things a
replace needs.

**What else does not carry over**: comments, likes, the publish time and the `tid` all change.
Replace means "publish a new one, delete the old one", not an in-place edit; the panel's
confirmation text says so too.

The flag is `capabilities.replace_moment`; when a platform does not implement `MomentReplacer`
the panel hides the button and the route answers `501`.

Errors: `400` missing `id`, empty text, or `accept_audience_change` not `true` (that last one
publishes nothing and does not even read the post); `403` not enabled (the message names
`allow_qzone`, same as posting — checked before the acknowledgement, because when it is off no
acknowledgement would help); `501` the platform cannot replace; `502` upstream refused (with
`moment` on partial success as above).

---

#### POST /api/v1/projects/{name}/social/moment/delete

Deletes one of the account's own posts. A post that is already gone counts as deleted.

**Request body:**

```json
{ "id": "stub01" }
```

**Response:**

```json
{ "ok": true, "data": { "result": "deleted" } }
```

---

#### POST /api/v1/projects/{name}/social/avatar

Replaces the account's avatar.

**Request:** `multipart/form-data` with a `file` field. Accepted: any file whose sniffed
type is `image/*`, up to 2 MiB.

**Response:**

```json
{ "ok": true, "data": { "result": "changed", "mime": "image/png", "bytes": 94 } }
```

Errors: `400` not an image or empty, `403` the action is off (message names `allow_avatar`),
`413` over 2 MiB, `501` the platform cannot change its avatar.

---

### 5.9 Image Generation (optional)

Opt-in: these routes answer `not_configured` unless `config.toml` has an `[image_gen]` section with
`enabled = true` and a key (`[image_gen.openai] api_key`). Nothing is drawn automatically and nothing
is sent to a channel: a picture is written to `<data_dir>/images` and the caller decides what to do
with the path. Only OpenAI-compatible `/images/generations` endpoints are supported.

`out_dir` must stay inside `data_dir` (default `<data_dir>/images`); a wider directory is refused with
`status: "error"` and nothing is drawn. The bytes route below has no token, so the directory it can
reach is the boundary that keeps it from serving other pictures on this machine. Picture names are
`gen-<YYYYMMDD-HHMMSS>-<8 hex>.png` — the random suffix exists so two pictures finished in the same
second cannot overwrite each other.

`POST` additionally requires the management `token` to be set (else `403`): reads are cheap, a draw
spends the owner's money, and an empty token means the port is open to the whole network.

#### GET /api/v1/image-gen

**Response:**

```json
{
  "ok": true,
  "data": {
    "status": "ready",
    "can_draw": true,
    "provider": "openai",
    "model": "gpt-image-1",
    "base_url": "https://api.openai.com/v1",
    "out_dir": "/home/me/.bothouse/images",
    "api_key_set": true,
    "pictures": [
      { "name": "gen-20261105-052031-3f9a1c02.png", "file": "/home/me/.bothouse/images/gen-20261105-052031-3f9a1c02.png",
        "url": "/api/v1/image-gen/file/gen-20261105-052031-3f9a1c02.png", "bytes": 1384211, "mime": "image/png",
        "seconds": 24.3, "model": "gpt-image-1" }
    ]
  }
}
```

`status` is `ready`, `not_configured` or `error` (with `message`). `api_key_set` says whether a key
exists; the key itself is never returned. `base_url` still names the endpoint — host, path and
parameters like `size` come through — but credentials written into it are replaced with `***`:
`https://user:sk-…@relay/v1` comes back as `https://***@relay/v1`, and `…?token=sk-…` as
`…?token=***`. Parameter names such as `token`, `api_key`, `secret`, `password` and `signature`
(including spellings like `x-api-key`) count as credentials; other parameters are untouched. Error
text (a failed request, the provider's own message, a failed download) is masked the same way before
it is returned.

#### POST /api/v1/image-gen

```json
{ "prompt": "an orange cat with glasses, pixel avatar" }
```

**Response:** the drawn picture, same shape as one `pictures` item above. `400` when `prompt` is empty
or blank (nothing is sent to the provider), `403` when the management API has no `token` (a draw spends
money, so it needs authentication even though reads do not), `409` when a picture is still being drawn
(each queued request would buy another one), `503` when not configured or when `out_dir` is outside
`data_dir`, `502` when the provider refused (the message carries the status code and the provider's own
text).

#### GET /api/v1/image-gen/file/<name>

Picture bytes, like `library/avatar-image` **not** behind the token, because an `<img>` tag cannot
send a `Bearer` header. Only plain file names this server wrote are served; anything else is `404` —
a name with a separator or `..`, a symlink (even to a file inside `out_dir`), a file whose real path
falls outside the resolved `out_dir`, and a file whose bytes are not `image/*` when sniffed.

---

### 5.10 Plugins (DSH profile)

The DSH profile's own plugin list, and the two writes a person actually needs: install a package
(`dsh plugin --profile <profile> add`, the same command a user would type) and switch a bundle on or
off. The page is a window on the profile files (`package.json` dependencies +
`dsh.profile.bundles`), not a second registry: DSH's own Plugins page reads and writes exactly the
same files, so the two agree.

Both writes require a management token. With none configured the routes answer `403`, because an
unauthenticated management port cannot tell the owner from anyone else on the machine.

#### GET /api/v1/plugins

**Response:**

```json
{
  "ok": true,
  "data": {
    "profile": "web",
    "profile_dir": "/Users/me/.dsh/profiles/web",
    "can_install": true,
    "writes_allowed": true,
    "allow_non_registry": false,
    "registry": "https://registry.npmjs.org/",
    "plugins": [
      {
        "name": "@deepseek-ai/dsh-base",
        "version": "0.2.1-rc.5",
        "description": "DSH base surface",
        "layer": true,
        "client_only": false,
        "enabled": true,
        "shipped": true,
        "rows": [{"id": "web", "name": "@deepseek-ai/dsh-web", "disabled": false}]
      }
    ]
  }
}
```

`shipped` marks a bundle that resolves from the DSH installation rather than this profile; those are
the panel's own surface, so the response lists them but the page offers no switch. A dependency that
does not declare `dsh.bundle` has `layer: false`: it is installed, but DSH never loads it as a plugin.
`client_only` (added in #1376) separates the two kinds of non-layer dependency: `true` means the
package declares `dsh.client` (at least `platform`), i.e. a client UI package such as
`@deepseek-ai/dsh-experimental-client-ui-discord` that the install script puts into the profile and DSH
renders; `false` means it declares neither block, a plain dependency such as `is-odd`. It is a
separate field on purpose: `layer: false` still means "not a bundle", and `client_only` never turns it
into one. A client UI package gets no switch here — whether DSH can turn it off is not this page's
question.

#### GET /api/v1/plugins/inspect?spec=<package spec>

Describes a spec **before** anything is installed. Nothing is written and no process runs.

```json
{
  "ok": true,
  "data": {
    "spec": "demo-bundle@next",
    "name": "demo-bundle",
    "kind": "registry",
    "version": "0.4.2",
    "registry": "https://registry.npmjs.org/",
    "publisher": "publisher-x",
    "description": "Demo bundle",
    "bundle": true,
    "runtime": "0.2.1-rc.5",
    "requires": "engines.dsh ^0.2.0",
    "compatible": true,
    "required": "插件和面板、agent 在同一个进程里跑，没有单独的沙箱：…",
    "allowed": true
  }
}
```

- `kind` is one of `registry`, `git`, `tarball`, `path`. Only `registry` is accepted unless
  `[plugins] allow_non_registry = true`; the other kinds then report `allowed: false` with a
  `reason`, and `POST /plugins/install` refuses them with `403`.
- `compatible` is present only when the declared `engines.dsh` (or `@deepseek-ai/dsh`
  peer) range is one this build evaluates. Absent means "left to DSH at install", which is honest:
  a wrong pre-flight answer is worse than none.
- `required` is what the plugin may do once loaded. DSH plugins run in the same process as the panel
  and the agent, in-process, with no per-plugin sandbox.
- `error` reports a registry read that failed. The install can still be attempted; the run's own
  output is the authority.

#### POST /api/v1/plugins/install

```json
{"spec": "demo-bundle@1.2.3"}
```

Only an npm registry package name is accepted by default: lowercase, optional `@scope/`, optional
`@version` or tag, at most 214 characters, and never a leading `-`. A `git:`/`github:` shorthand, a
git URL, an `http(s)://…tgz`, or a `file:`/`link:`/absolute path is a different risk (the bytes are
not the ones the registry published) and needs both the config switch and a second confirmation in
the page.

The response is an NDJSON stream, because the run takes minutes on a cold npm cache:

```
{"line": "Progress: resolved 1, reused 0, downloaded 0, added 0"}
{"done": true, "state": { …the same shape as GET /plugins …}}
```

On failure the last line carries `error` (pnpm's own line) and `kind`, which the page turns into its
own language: `pnpm-missing`, `build-blocked`, `not-found`, `no-matching-version`, `disk-full`,
`permission`, `integrity`, `network`, `timeout`, `unknown`.

A version rejection is `kind: "incompatible"`. For those, DSH itself prints the exact remedy, and
the line also carries it as `allow_version` (empty when DSH printed none):

```
{"error": "…", "kind": "incompatible", "log": "…",
 "allow_version": "dsh plugin --profile web allow-version dsh-ops@0.5.2 --dsh-version 0.2.1-rc.5 --accept-risk"}
```

The panel shows that sentence and never runs it: approving an incompatible version is DSH's own
exact-version exemption, scoped to that package and that runtime version, and it is the person's
decision to take the risk the command warns about.

#### POST /api/v1/plugins/switch

```json
{"name": "some-bundle", "enabled": false}
```

Rewrites only the `dsh.profile.bundles` array of the profile's `package.json`, byte-for-byte
elsewhere, under the same `package.json.lock` that DSH and `dsh plugin` take; a timestamped backup is
written first. Nothing is uninstalled, so switching back on restores the old state. `changed: false`
when the profile already had that state.

`@deepseek-ai/dsh-base` is refused: it is the panel itself, and switching it off removes the UI.
A DSH restart is needed for either write to take effect; the response reports
`restart_required: true`.

#### GET /api/v1/plugins/config?id=<row id>

```json
{
  "ok": true,
  "data": {
    "id": "demo-tool",
    "name": "demo-tool",
    "layer": "bundle",
    "editable": true,
    "config_yaml": "dataDir: !!js process.env.DEMO_DATA || (process.env.HOME + '/.demo')",
    "overridden": false
  }
}
```

One plugin row's own config — `id` is a row id from `GET /api/v1/plugins`, not a package name.

`config_yaml` is **YAML text, not a JSON object**, and that is deliberate. The fields belong to the
plugin, which validates them itself, and a value may be a `!!js` expression that DSH evaluates at
boot. Decoding the config into JSON and re-encoding it would turn `!!js process.env.X` into the
string it renders to, silently changing the meaning of the person's file. The panel therefore shows
and accepts text, and the `!!js` tag goes back untouched.

Both GET and POST responses mask nonempty credential values with tagged placeholders, for
example `token: !bothouse/secret /token`. Detection follows the existing environment redactor:
case-insensitive key names containing key, token, secret, password or credential, plus
authorization and cookie. Nested mappings and sequences are covered. Anchors and aliases are
also kept opaque so an alternate reference cannot reveal a credential. Arbitrary secrets
embedded in other field names or comments are outside this field-name heuristic.

Keep a placeholder unchanged to preserve the latest stored value under the profile lock.
Replace the entire tagged value with a new value to update it; use an empty string/null or
remove the field to clear it. Removing all editor text still means restoring bundle defaults,
which may include a bundle credential. Placeholder paths cannot be moved or forged; an invalid
placeholder or a removed anchor needed by a retained alias is rejected before any file write.

`layer` says which layer set the value that is in effect, in DSH's own apply order:

| `layer` | meaning |
| --- | --- |
| `bundle` | the plugin's own patch; saving here writes an override into the profile patch |
| `profile` | this profile's `cordis.patch.yml` — what a save writes (`overridden: true`) |
| `home` | `$DSH_HOME/cordis.patch.yml`, which applies after the profile and to every profile |
| `none` | nothing sets it; the row runs on the plugin's code defaults (`config_yaml` is empty) |

A bundle whose patch list cannot be read is an error, not `none`: "nothing set it" and "I could not
read what set it" lead to different actions, and only the first one is safe to show as an empty box.

`editable` is `false` only for `home`: a profile write there would look saved and change nothing,
so the response carries a `reason` naming the file to edit instead.

#### POST /api/v1/plugins/config

```json
{"id": "demo-tool", "config_yaml": "dataDir: /srv/demo\nverbose: true\n"}
```

Writes the text as that row's `config` in the profile's `cordis.patch.yml`, replacing an existing
override rather than appending a second one, and appending a new `- id:` entry when the row had none.
Everything else in the file is preserved — other entries, their order, comments, and `!!js` tags.
The whole read-modify-write runs under the profile's `package.json.lock`, the same lock DSH and
`dsh plugin` take, so a concurrent edit from DSH's own Plugins page is not dropped. A timestamped
`.bak-` of the previous file is written first; the file stays `0600`. Saving text that renders to
the file that is already there is not a change: it answers `changed: false` and leaves no new
`.bak-`, so a repeated save does not pile up copies of an unchanged file.

An empty `config_yaml` **removes all profile overrides** for that row (and bare entries without comments), which
restores whatever the bundle layer says. Refused with `400`: text that is not valid YAML, text that
is not a `key: value` mapping, an unknown row id, or a `home`-controlled row. An empty mapping
(`{}`) is a valid override. JavaScript syntax and plugin field validation remain with DSH/the plugin;
the editor preserves expressions without executing them. A successful save proves persistence,
not that the plugin will accept the configuration. Like the other profile writes, it takes
effect on the next DSH start (`restart_required: true` when `changed`).

Requires the management token, exactly like install and switch: an unauthenticated management
server cannot attest an owner, and this route changes what this machine loads.

The entire POST body, including the JSON envelope and trailing whitespace, is limited to 1 MiB
(the same limit as the DSH member management endpoint). Oversized bodies return `413` before
parsing or writing a backup, including requests with an unknown Content-Length. Disabled bundles
and disabled rows remain listed and configurable; saving config does not enable them.

---

## 6. Error Handling Conventions

### 6.1 Standard Error Response

All errors use the same envelope:

```json
{
  "ok": false,
  "error": "human-readable message"
}
```

### 6.2 Common Errors

| HTTP | Error message example                          | Cause                          |
|------|-------------------------------------------------|--------------------------------|
| 400  | `"project is required (multiple projects)"`     | Missing required parameter     |
| 400  | `"either prompt or exec is required"`           | Invalid cron job body          |
| 401  | `"unauthorized: missing or invalid token"`      | Auth failure                   |
| 404  | `"project not found: xyz"`                      | Unknown project/session/cron   |
| 404  | `"session not found"`                           | Unknown session ID             |
| 405  | `"method not allowed"`                          | Wrong HTTP method              |
| 500  | `"internal error"`                              | Unexpected server error        |

### 6.3 Validation Errors

When request body validation fails:

```json
{
  "ok": false,
  "error": "invalid request: session_key is required"
}
```

---

## 7. Session Key Format

The `session_key` is a composite identifier used to route messages to the correct platform and chat:

```
<platform>:<chat_id>:<user_id>
```

Examples:

- `telegram:123456789:123456789` — Telegram user 123456789 in chat 123456789
- `feishu:ou_xxx:chat_yyy` — Feishu user in chat
- `slack:C01234:U05678` — Slack channel and user
- `discord:123456789:987654321` — Discord guild and user

For multi-workspace mode, the format may include a workspace prefix:

```
<workspace>:<platform>:<chat_id>:<user_id>
```

---

## 8. CORS

When the Management API is used by web dashboards, CORS headers should be configurable. A suggested config extension:

```toml
[management]
enabled = true
port = 9820
token = "mgmt-secret"
cors_origins = ["http://localhost:3000", "https://dashboard.example.com"]
```

If not configured, CORS may be disabled or use a default (e.g. `*` for same-origin only).

---

## 9. Changelog

| Version   | Date       | Changes                    |
|-----------|------------|----------------------------|
| 1.1-draft | 2026-03-24 | Enrich session list/detail with `live`, `last_message`, `agent_type`, `user_name`, `chat_name`, `active_keys` fields |
| 1.2-draft | 2026-11-05 | Add optional QQ 说说 / avatar routes (`/projects/{name}/social…`), off unless `allow_qzone` / `allow_avatar` |
| 1.2-draft | 2026-11-08 | Add `POST /projects/{name}/social/moment/replace` (replace a post: publish new, then delete old) and `capabilities.replace_moment`; posts visible to some people only are refused; `Moment` gains `private_known`, and a post whose audience could not be read is refused too rather than treated as public |
| 1.2-draft | 2026-11-08 | Replace now requires `accept_audience_change: true`: the upstream fills `is_private` with `false` when the raw `secret` is missing, so "everyone can see it" cannot be proven from that row, and widening who can see a post is not a decision the server makes on a default |
| 1.2-draft | 2026-11-05 | Add optional image generation routes (`/image-gen`, `/image-gen/file/<name>`) |
| 1.2-draft | 2026-11-09 | Mask credentials in the image-gen `base_url` echo and in error text: URL userinfo (`https://…@relay`) and `token` / `api_key` / `secret` query parameters become `***`; the endpoint itself is still shown |
| 1.2-draft | 2026-11-08 | Add `GET`/`POST /plugins/config`: one plugin row's own config as YAML text, read from the layer that sets it (bundle / profile / HOME) and written into the profile patch under DSH's own lock |
| 1.2-draft | 2026-11-05 | Add the DSH plugin page routes (`/plugins…`), writes need the management token |
| 1.0-draft | 2026-03-10 | Initial specification      |

---

## 10. References

- [Bridge Protocol](bridge-protocol.md) — WebSocket protocol for external platform adapters
- [Usage Guide](usage.md) — End-user features and slash commands
- [config.example.toml](../config.example.toml) — Configuration template
