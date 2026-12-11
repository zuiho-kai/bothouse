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
| `CodexArgs(servers)` | `bridge/scope/tools.go` | Renders the servers as `-c mcp_servers.<name>.{command,args,env_vars,default_tools_approval_mode}`. Codex forwards the env by name. The approval mode is `"approve"`: the bridge asks for its own tools (see "Approval"), so Codex does not ask a second time. |
| `ACPServers(servers, env)` | `bridge/scope/tools.go` | Renders the servers as the ACP `mcpServers` list for `session/new` and `session/load`. The env is passed as explicit values. The list is never null. |
| `Serve(ctx, in, out, CallFunc)` | `bridge/scope/mcp.go` | The stdio MCP server: newline-delimited JSON-RPC with `initialize`, `ping`, `tools/list` and `tools/call`. |
| `Tools()`, `HasTools()`, `ProbeTool` | `bridge/scope/mcp.go` | The listed tools, read from the bridge's registry (`core.TapTools`). `HasTools` is true when a tool that is not a probe exists. The only tool in a release build today is the probe `bothouse_whoami`. |
| `CallFunc(ctx, tool, args)` | `bridge/scope/mcp.go` | What `Serve` calls for each `tools/call`. `args` is the call's `arguments` object, unchanged. Each call runs on its own goroutine, so a call that waits for approval does not block the next one. |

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
- **Arguments.** `mcp-tap` sends the `arguments` object of `tools/call` to `/tap` as `TapRequest.Args` (raw JSON). The handler gets the same bytes in `TapCall.Args`.
- **Recording.** `/tap` logs each call: `slog.Info("bridge tool call", project, session, platform, channel, tool, args)`.
- **Caller.** The handler gets `TapCall.Caller` (`core.TapResult`): the project, the session, the platform, the channel, the channel folder (`work_dir`, `add_dirs`) and the mode.
- **Adding a tool.** One call in the tool's own file, for example `core/api_tap_computer.go`:

  ```go
  func init() {
      core.RegisterTapTool(core.TapTool{
          Name:        "bothouse_example",
          Description: "What the CLI sees.",
          InputSchema: map[string]any{"type": "object", "properties": map[string]any{ /* JSON Schema */ }},
          Approval:    func(args json.RawMessage) (what string, ask bool) { return "what this call will do", true },
          Handle:      func(ctx context.Context, call core.TapCall) (string, error) { /* call.Args, call.Caller */ },
      })
  }
  ```

  - `RegisterTapTool` panics on a name registered twice, so a clash between two lines shows at startup.
  - `mcp-tap` is the same binary, so `tools/list` shows the tool with no other change. Do not edit `scope/mcp.go`, `scope/tools.go` or `handleTap`.
  - `Probe: true` marks a tool that only reports bridge state.
  - `Handle` returns the text the CLI gets. An error becomes an MCP tool error with the error's text.
  - A working sample with arguments and approval is `core/api_tap_testtool.go` (`bothouse_test_echo`). It is compiled only with `-tags taptest`.
- **Approval.** No second approval logic exists. `/tap` uses the turn's permission flow:
  - `Approval(args)` returns one line that says what the call will do, and whether to ask. A nil `Approval`, or `ask == false`, runs the handler at once.
  - When it asks, `/tap` hands the turn that is running in the caller's session one more `core.EventPermissionRequest` (`askTapApproval`). `onTurnPermissionRequest` (`core/interactive_turn_events.go`) shows the usual permission card with the tool name and that line. In an approve-all mode the turn answers at once, as for any other request.
  - The user's answer arrives in `handlePendingPermission` (`core/engine_permission.go`) and resolves through `respondTurnPermission`, which routes an answer for a `/tap` request to the waiting call (`tapPermissionSession`).
  - "Allow" runs the handler. "Deny" returns a tool error to the CLI and the handler does not run.
  - A session with no running turn cannot ask. The call is refused with a text that says so.
  - The CLI itself must not ask for the same call: Codex is told so in `CodexArgs`. One call shows one card.
- **Only a chat message states the channel folder.** A chat frame from the gateway sets `Message.Folder` (`work_dir` / `add_dirs`; no `work_dir` = the room has no folder), and the engine binds or unbinds the session's folder from it (`core/channel_folder.go`, `routeChannelFolder`). Every other message leaves `Message.Folder` nil and keeps the session's folder: button clicks, recalls, scheduled jobs, heartbeats, relays, messages of other platforms. A platform does not copy the folder onto the messages it makes itself.

## Where the follow-up lines plug in

| Line | Plugs in at | Owns these files |
|---|---|---|
| Folder fence | The fence functions in each `agent/<cli>/scope.go`. Reads `Scope.WorkDir`, `AddDirs`, `RoleDir` and `Mode`. | `agent/claudecode/scope.go` (`scopeFenceArgs`), `agent/codex/scope.go` (`scopeFencePrompt`), `agent/acp/scope.go` (`scopeFenceArgs`), `bridge/scope/scope.go` (fields of `Scope`, if it needs more), DSH entry (`agent/dsh/dsh.go`) |
| Browser | `core.RegisterTapTool` in its own file. If a CLI has its own browser tool, the mount decision goes in `MCPServers` or in that CLI's `scopeToolArgs`. | new `core/api_tap_browser.go` |
| Computer use | The same as Browser. CLIs with native computer use keep it, and the decision whether to mount the bridge's tool goes in `MCPServers` or the CLI's `scopeToolArgs`. Approval is the tool's `Approval` function (above). | new `core/api_tap_computer.go` |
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
