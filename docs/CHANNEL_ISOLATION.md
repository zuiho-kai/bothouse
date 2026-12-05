# Channel Memory & Context Isolation

Channel memory & context isolation lets you block designated roles (or all other roles) from accessing a sensitive channel's memory, session history, task sync, wiki ingestion/export, and cross-channel context.

It is **off by default** (`[channel_isolation] enabled = false`) so existing setups keep their current behavior unless explicitly enabled.

## Configuration

### 1. Feature switch (`config.toml`)

```toml
[channel_isolation]
enabled = true
```

You can also toggle `channel_isolation.enabled` from:
- Web dashboard: **Feature switches** (`/features`) or **Channel isolation** (`/isolation`)
- CLI: `bothouse isolation enable` / `bothouse isolation disable` (also visible in `bothouse features list`)

Flipping the switch takes effect immediately without restarting the bridge.

### 2. Channel rules (`<data_dir>/channel_isolation.json`)

Rules map `<platform>:<channel_id>` to a `deny_bots` array of role/project names (or `"*"` to block all roles):

```json
{
  "channels": {
    "discord:1234567890": {
      "deny_bots": ["role-b", "role-c"]
    },
    "feishu:oc_private_room": {
      "deny_bots": ["*"]
    }
  }
}
```

- Setting `CC_CHANNEL_ISOLATION=/path/to/channel_isolation.json` overrides the rules file path (for testing or custom deployments).
- `dsh:` prefixes on role names are normalized automatically.

## CLI Usage

```sh
# Check status and current rules
bothouse isolation status

# Configure blocked roles for a channel (add --enable to also flip enabled = true)
bothouse isolation set discord:1234567890 --deny role-b,role-c --enable

# Block all roles for a channel
bothouse isolation set discord:9876543210 --deny '*'

# List or remove rules
bothouse isolation list
bothouse isolation remove discord:1234567890

# Turn the feature switch on or off
bothouse isolation enable
bothouse isolation disable
```

## Web Management Panel

Open the **Channel isolation** page (`/isolation`, linked from **Settings** and from `channel_isolation.enabled` on the **Feature switches** page) to:
- Enable or disable `channel_isolation.enabled`
- Pick known channels or enter `<platform>:<channel_id>` manually
- Select blocked roles (or `*` for all roles)
- View the rules file location and security boundaries

## What Is Isolated

When enabled, a denied role is blocked from:

1. **Bridge runtime & APIs**:
   - Inbound turn admission, queued message draining, and task-forum replies (`engine.go`, `engine_turn.go`, `engine_turn_loop.go`, `gate.go`, `team_task_forum_inbound.go`)
   - Cross-session channel history API (`GET /api/v1/history`) and CLI `bothouse sessions list` / `show`
   - Context stash lookups (`bothouse ctx`) via `.scope` sidecar ownership tracking (`ctxstore.go`)
   - Speaker logs (`people_said`), correction digests (`session_seal`), team status summaries, and lead handoff snapshots
2. **Pooled workspaces (time-windowed)**:
   - Shared workspace channels serving an isolated channel are also treated as isolated during their active handoff window (and historical windows around `at`), preventing leaks through reused workspace channels.
3. **Gate, Lead, and Tools (`bridge/contrib/`)**:
   - Gate routing (`gate.py`), context memory push (`ctxsvc.py`), memory forum rendering (`forum_page.py`), nightly reflection and scoring (`reflector.py`, `score_night.py`), and task board visibility/operations (`board.py`)
   - Lead recall/search (`_recall.py`, `_existing.py`), channel log search (`chanlog`), and `ws-handoff` / `ws-forward`
   - Teammate activity inspection (`tools/peek.py`)
4. **Wiki ingestion & export (`bridge/contrib/wiki/`)**:
   - Channel message export (`discord_said.py`), transcript export/ingest (`export.py`, `ingest.py`), manual sync (`manuals.py`), and speaker profile extraction (`profiles.py`)

## Security & Scope Boundaries

- **Application-layer isolation only**: This feature enforces isolation inside `bothouse`, `gate`, and bundled helper scripts. It does **not** isolate filesystem permissions at the operating-system level.
- **Same-OS-user agents**: If an agent runs under the same OS user with unrestricted shell or file-read tools, it can still read files directly from disk. For hard filesystem isolation, run separate OS accounts (see [Reference permission gate](docs/ARCHITECTURE.md) / `bothouse guard`) or containers.
- **Pre-existing external artifacts**: Enabling isolation prevents new exports and blocks future reads through `bothouse` / `gate` / `wiki` pipelines, but does not automatically scrub artifacts already pushed to external repositories or third-party services before isolation was enabled.
