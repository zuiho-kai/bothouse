# Session scope and bridge tools: interfaces

This page covers two interfaces of the bridge and where follow-up work plugs into them.
All code paths are relative to the repository root.

- **A. Folder rules → CLI.** The folders and the permission mode that the engine already decides for a session reach each CLI adapter through one entry file.
- **B. Bridge tools.** The bridge mounts one MCP server into each CLI. The server runs as a bridge subcommand. Every tool call is recorded with its project and channel.

Nothing here adds message fields, config fields or switches. A session outside a channel folder behaves as before. It gets the same flags and mounts no new MCP server.

## Package `bridge/scope`

`scope` imports `core`. `core` never imports `scope`. Agents and `cmd/cc-connect` import it.

| Symbol | File | Purpose |
|---|---|---|
| `Scope{WorkDir, AddDirs, RoleDir, Mode}` | `bridge/scope/scope.go` | The session's folder rules as the engine decided them. |
| `FromOptions(opts) Scope` | `bridge/scope/scope.go` | Reads the agent options that the engine sets on a per-channel-folder agent (`core/engine_turn.go`, `core.ChannelFolderOptions`). |
| `Scope.InChannel() bool` | `bridge/scope/scope.go` | True for a session in a channel folder. Only these sessions mount bridge tools today. |
| `MCPServers(Scope) []MCPServer` | `bridge/scope/tools.go` | **The** decision "this session → these MCP servers". Today it returns one server: `<bridge binary> mcp-tap`, which needs `CC_PROJECT`, `CC_SESSION_KEY` and `CC_DATA_DIR`. |
| `ClaudeArgs(servers, env)` | `bridge/scope/tools.go` | Renders the servers as one `--mcp-config <inline JSON>` flag. Writes the env values into the config. |
| `CodexArgs(servers)` | `bridge/scope/tools.go` | Renders the servers as `-c mcp_servers.<name>.{command,args,env_vars}`. Codex forwards the env by name. |
| `ACPServers(servers, env)` | `bridge/scope/tools.go` | Renders the servers as the ACP `mcpServers` list for `session/new` and `session/load`. The env is passed as explicit values. The list is never null. |
| `Serve(ctx, in, out, CallFunc)` | `bridge/scope/mcp.go` | The stdio MCP server: newline-delimited JSON-RPC with `initialize`, `ping`, `tools/list` and `tools/call`. |
| `Tools`, `ProbeTool` | `bridge/scope/mcp.go` | The listed tools. Today there is one probe, `bothouse_whoami`. |

## A. Folder rules → each CLI

Each CLI adapter has one file, `agent/<cli>/scope.go`, with two separate functions. Its startup flow calls both.

| CLI | Fence function | Tool function | Called from |
|---|---|---|---|
| Claude Code | `scopeFenceArgs`: the existing channel-folder flags (`--add-dir`, `--settings`, `CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD`) | `scopeToolArgs` → `--mcp-config` | `startSessionWithEnv`, through `scopeArgs` |
| Codex | `scopeFencePrompt`: the existing channel-folder preamble (`channelFolderInstructions`) | `scopeToolArgs` → `-c mcp_servers.*` (on `exec` through the CLI extra args; on `app-server` through `configArgs`) | fence: `New`; tools: `startSessionWith` |
| ACP | `scopeFenceArgs`: adds nothing (ACP gets only its cwd, as before) | `scopeMCPServers` → `mcpServers` | `startSessionWithEnv` |
| DSH | not wired | not wired | see "Known gaps" below |

The fence functions return exactly what the adapters passed before. The fence itself is not implemented yet.

The permission mode is in `Scope.Mode`. Each adapter keeps mapping it as it did before. Examples: Codex sandbox by mode in `agent/codex/session.go`; Claude Code `--permission-mode`.

## B. Bridge tools

```
CLI (Claude Code / Codex / ACP agent)
  └─ stdio ─ bothouse mcp-tap            cmd/cc-connect/mcp_tap.go  (scope.Serve)
                └─ unix socket POST /tap  core/api_tap.go           (log + caller + scope)
```

- **Command.** Fixed: `<bridge binary> mcp-tap` with no arguments (`scope.ServeArg`).
- **Caller identity.** The server takes `CC_PROJECT` and `CC_SESSION_KEY` from its env. The engine already sets them for every session (`core/role_env.go`, `roleSessionEnv`). `CC_DATA_DIR` locates the socket.
- **Recording.** `/tap` logs each call: `slog.Info("bridge tool call", project, session, platform, channel, tool)`. It answers with `core.TapResult`: the project, the session, the platform, the channel, the channel folder (`work_dir`, `add_dirs`) and the mode.
- **Approval.** No new approval logic exists. A tool that needs the user's approval must use the existing flow:
  - The session's agent emits `core.EventPermissionRequest`. `onTurnPermissionRequest` (`core/interactive_turn_events.go`) shows the prompt.
  - The user's answer arrives in `handlePendingPermission` (`core/engine_permission.go`). It resolves through `respondTurnPermission` / `respondTaskPermission`.
  - One way in for an out-of-process caller already exists: `agent/antigravity/permission_bridge.go`. There, a local listener turns hook requests into `EventPermissionRequest` events on the agent's event channel.
  - The tool line decides how `/tap` reaches the session's event stream. That decision is not made here.
- **Adding a tool.**
  1. Add it to `scope.Tools`.
  2. Handle it on the bridge side: `core/api_tap.go`, or a new core file that `handleTap` dispatches to.
  3. Mounting needs no change. All three CLIs already list every tool of the server.

## Where the follow-up lines plug in

| Line | Plugs in at | Owns these files |
|---|---|---|
| Folder fence | The fence functions in each `agent/<cli>/scope.go`. Reads `Scope.WorkDir`, `AddDirs`, `RoleDir` and `Mode`. | `agent/claudecode/scope.go` (`scopeFenceArgs`), `agent/codex/scope.go` (`scopeFencePrompt`), `agent/acp/scope.go` (`scopeFenceArgs`), `bridge/scope/scope.go` (fields of `Scope`, if it needs more), DSH entry (`agent/dsh/dsh.go`) |
| Browser | New tools in `scope.Tools` and their bridge handlers. If a CLI has its own browser tool, the mount decision goes in `MCPServers` or in that CLI's `scopeToolArgs`. | `bridge/scope/mcp.go` (tools), `core/api_tap.go` or a new `core/api_tap_*.go` (handlers), `bridge/scope/tools.go` (`MCPServers`) |
| Computer use | The same as Browser. CLIs with native computer use keep it, and the decision whether to mount the bridge's tool goes in `MCPServers` or the CLI's `scopeToolArgs`. Approval goes through the existing permission flow (above). | `bridge/scope/mcp.go`, `bridge/scope/tools.go`, new core handler file, `core/engine_permission.go` (read, extend only via the existing flow) |
| UI | Shows channel folders and approvals. It already sends `work_dir` / `add_dirs` on every frame. The calls recorded by `/tap` are in the bridge log. | `dsh/collab/folders.mjs` (`accessOf`, folder store), `dsh/collab/cloudweb.mjs` (frame fields), `dsh/collab/approvals.mjs` (approval cards) |

## Reminder for the fence line: the self-use area

This is a reminder only; nothing here implements it. When the fence is turned on, the bot must still be able to write these places, or it breaks:

- its role directory (`Scope.RoleDir`), except the files listed below;
- its memory (the memory/notes directories the role uses);
- the task board (`BOARD_DIR`, set in `core/role_env.go`);
- temp directories (`$TMPDIR`, `/tmp`);
- the bridge's local socket (`<data dir>/run/api.sock`): `bothouse send`, `mcp-tap` and the other subcommands talk to the bridge through it.

The persona files and the hook configuration must be write-protected:

- `CLAUDE.md`, `AGENTS.md` and the other persona files in the role directory;
- `.claude/settings.json`, `.codex/hooks.json` and the channel CODEX_HOME hooks.

## Known gaps (left to later work)

- **DSH mount.** DSH gets neither the fence nor the bridge tools through `scope`. `agent/dsh/dsh.go` reads only the role directory (`withChannelFolderPersona`) and drops the channel's extra folders. Mounting `mcp-tap` in DSH needs DSH's own MCP configuration path and is not done here.
- **ACP channel folders.** An ACP agent gets the channel folder only as its cwd. No other folder rule reaches the agent.
- **Claude Code MCP env.** `ClaudeArgs` writes the caller variables into the config's `env`, so the server gets them even if Claude Code passes its MCP children a reduced environment.
