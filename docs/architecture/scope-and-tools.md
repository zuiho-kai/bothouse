# Session scope and bridge tools: interfaces

This page covers two interfaces of the bridge and where follow-up work plugs into them.
All code paths are relative to the repository root.

- **A. Folder rules → CLI.** The folders and the permission mode that the engine already decides for a session reach each CLI adapter through one entry file.
- **B. Bridge tools.** The bridge mounts one MCP server into each CLI. The server runs as a bridge subcommand. Every tool call is recorded with its project and channel.

Nothing here adds message fields, config fields or switches. A session outside a channel folder gets the same folder flags as before. It mounts the bridge's MCP server only when the bridge has a tool that is not a probe. A release build today has only the probe, so such a session starts as it did before.

## Package `bridge/scope`

`scope` imports `core`. `core` never imports `scope`. Agents and `cmd/cc-connect` import it.

| Symbol | File | Purpose |
|---|---|---|
| `Scope{WorkDir, AddDirs, RoleDir, Mode}` | `bridge/scope/scope.go` | The session's folder rules as the engine decided them. |
| `FromOptions(opts) Scope` | `bridge/scope/scope.go` | Reads the agent options that the engine sets on a per-channel-folder agent (`core/engine_turn.go`, `core.ChannelFolderOptions`). |
| `Scope.InChannel() bool` | `bridge/scope/scope.go` | True for a session in a channel folder. These sessions always mount the bridge's server; other sessions mount it only when `HasTools()` is true. |
| `MCPServers(Scope) []MCPServer` | `bridge/scope/tools.go` | **The** decision "this session → these MCP servers". It returns one server, `<bridge binary> mcp-tap` (needs `CC_PROJECT`, `CC_SESSION_KEY` and `CC_DATA_DIR`), when the session is in a channel folder or `HasTools()` is true. It returns nothing for a session outside a channel folder while the bridge has only probe tools. |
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
| Codex | `scopeFencePrompt`: the existing channel-folder preamble (`channelFolderInstructions`) | `scopeToolArgs` → `-c mcp_servers.*` (on `exec` through the CLI extra args; on `app-server` through `configArgs`) | both: `startSessionWith` (the preamble reads the role's `AGENTS.md` at each session start) |
| ACP | `scopeFenceArgs`: adds nothing (ACP gets only its cwd, as before) | `scopeMCPServers` → `mcpServers` | `startSessionWithEnv` |
| DSH | `scopeFenceArgs`: the fence-guard hook through the role's DSH overlay (`--patch`), plus the channel's extra folders | the ACP row: DSH runs on the ACP adapter (`agent/dsh/dsh.go` calls `acp.New`), so its sessions carry the same `mcpServers` | `agent/dsh/steer_heal.go` `StartSession` → ACP `StartSession` |

The fence is implemented in `bridge/scope/fence.go`. `Level(cli, Scope)` returns the level that really holds: `off` (not fenced), `remind` (folders only named in the prompt), `half` (the CLI's file-writing tools are refused outside the folders; shell commands are not held), or `full` (an OS sandbox also holds shell commands). Every adapter's fence function is listed in `cliFences`; a CLI that is not listed is only `remind`. The UI reads `Level` through `GET /api/v1/access` and does not work it out again.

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
  - `mcp-tap` is the same binary, so `tools/list` shows the tool with no other change. Do not edit `scope/mcp.go`, `scope/tools.go` or `handleTap`; a CLI with the feature built in is left out with `NativeIn` (see Computer use).
  - `Probe: true` marks a tool that only reports bridge state.
  - `Handle` returns the text the CLI gets. An error becomes an MCP tool error with the error's text.
  - A working sample with arguments and approval is `core/api_tap_testtool.go` (`bothouse_test_echo`). It is compiled only with `-tags taptest`.
- **Approval.** No second approval logic exists. `/tap` uses the turn's permission flow:
  - `Approval(args)` returns one line that says what the call will do, and whether to ask. A nil `Approval`, or `ask == false`, runs the handler at once.
  - When it asks, `/tap` hands the turn that is running in the caller's session one more `core.EventPermissionRequest` (`askTapApproval`). `onTurnPermissionRequest` (`core/interactive_turn_events.go`) shows the usual permission card with the tool name and that line. In an approve-all mode the turn answers at once, as for any other request.
  - The user's answer arrives in `handlePendingPermission` (`core/engine_permission.go`) and resolves through `respondTurnPermission` (`core/proactive_turn.go`), which routes an answer for a `/tap` request to the waiting call (`tapPermissionSession`).
  - "Allow" runs the handler. "Deny" returns a tool error to the CLI and the handler does not run.
  - A session with no running turn cannot ask. The call is refused with a text that says so.
  - The CLI itself must not ask for the same call: Codex is told so in `CodexArgs`. One call shows one card.
- **Only a chat message states the channel folder.** A chat frame from the gateway sets `Message.Folder` (`work_dir` / `add_dirs`; no `work_dir` = the room has no folder), and the engine binds or unbinds the session's folder from it (`core/channel_folder.go`, `routeChannelFolder`). Every other message leaves `Message.Folder` nil and keeps the session's folder: button clicks, recalls, scheduled jobs, heartbeats, relays, messages of other platforms. A platform does not copy the folder onto the messages it makes itself.
- **The channel folder binding is kept, and every turn in the channel uses it.** The stated folder is recorded per session in the project state (`channel_folders`) and restored at startup, so it does not wait for the channel's next chat message. Scheduled jobs, timers, heartbeats, webhooks, external task events and slash commands get the folder's agent and session store from one place (`channelFolderContext`): they run in the folder's conversation, and `/new` resets that conversation, not the role's own.

### Measured: which CLIs take the bridge's server

Measured on 2026-12-11 in an isolated bridge with the desktop page, in a channel bound to a folder. Each member was asked to call `bothouse_whoami`; the bridge log has one `bridge tool call` line for each.

| Member | How the server reaches it | Result |
|---|---|---|
| Claude Code | `--mcp-config` | calls the tool |
| Codex (app-server) | `-c mcp_servers.bothouse.*` | calls the tool |
| DSH (`dsh --profile acp`) | ACP `mcpServers` on `session/new` | calls the tool; no DSH-side MCP configuration is needed |
| ACP agent (`claude-agent-acp` 0.23.1 as an `acp` member) | ACP `mcpServers` on `session/new` | calls the tool |

An ACP agent that ignores `mcpServers` in `session/new` will not list the tools. That depends on the agent and is not checked by the bridge.

In a channel that is not bound to a folder, a bridge with only the probe starts Claude Code and Codex without the server (same arguments as before). A bridge built with a tool that is not a probe (`-tags taptest`) mounts the server there and both CLIs call the tool.

## Computer use

Issue #3205. Off until `bothouse computer install`; user guide: [computer-use.md](../computer-use.md).

| Piece | File | What |
|---|---|---|
| `IsDesktopApp()` | `core/desktop_app.go` | **The** "is this the desktop app" check, also for the built-in browser (#3206). macOS: the program runs inside a `.app` bundle (the launchd service runs the same program), or LaunchServices opened it (`XPC_SERVICE_NAME=application.*`, same test as `daemon.OpenedAsApp`). Windows: the tray entry marked the process (`MarkDesktopApp`). A program installed by `install.sh` is not the desktop app. |
| Driver host | `core/computer_driver.go` | `StartComputerDriver(dataDir)` (from `main` after the API server) starts one resident `cua-driver serve --embedded --socket <data>/run/cua.sock` on the desktop app with the driver installed; `StopComputerDriver` (from `APIServer.Stop`) stops it. The bridge program starts it itself, never through `open`, so macOS counts the permissions against Bothouse. A driver that exits is started again on the next call (at most 5 starts a minute). Calls go through `cua-driver call --socket`; cancelling the call's context (the CLI's call ended, `/stop`) kills it. |
| Pinned driver | `core/computer_driver.go` | `ComputerDriverVersion` and `computerDriverPackages` (release URL + SHA-256 per arch). `InstallComputerDriver` downloads, checks the checksum, unpacks as released (vendor signature kept) into `<data>/tools/cua-driver/<version>`. The driver's environment points HOME and `CUA_*` at `<data>/tools/cua-driver/home` and turns telemetry and update checks off. |
| Command | `cmd/cc-connect/computer.go` | `bothouse computer install|status|uninstall`. `install` refuses on a bridge that is not the desktop app ("needs the desktop app"). |
| Tool | `core/api_tap_computer.go` | `bothouse_computer {action, args}`: `action` is one of an allow-list of cua-driver tools (no browser, clipboard, script, kill, virtual display, config or update tools), `args` goes to the driver unchanged. Screenshots come back as file paths. `Enabled` is `computerAvailable` (desktop app + driver installed), so a command-line bridge never lists it. |

- **Native first.** `TapTool.NativeIn` lists the agents with the feature built in (`codex`). `/tap/tools?project=` (sent by `mcp-tap`) leaves the tool out for them and `/tap` refuses their calls; `scope.MCPServersFor(sc, "codex")` (Codex `scopeToolArgs`) does not count it, so the tool alone does not mount the bridge's server in a Codex session. Claude Code's own computer use needs an interactive session (the bridge runs stream-json), so Claude Code uses the bridge's tool.
- **Approval.** `TapTool.Ask(call)` sees the caller and returns a `TapInsist`, carried on the request as `Event.PermissionInsist`; `permissionAutoApproves` (`core/api_tap.go`) decides in `onTurnPermissionRequest`. The first action on an app in a session asks with `TapInsistOverMode`: the card shows even in an approve-all mode; "allow all for this session" still answers. `delivery_mode: "foreground"`, `scope: "desktop"` and `bring_to_front` ask with `TapInsistAlways`. A refusal from the driver is returned as is; the bridge never retries in the foreground.
- **Recording.** `/tap` logs each call with project and channel. The driver runs one action at a time; the bridge has no queue.

## Persona files and `/memory`

A role's persona file is `<role directory>/CLAUDE.md` (Claude Code) or `<role directory>/AGENTS.md` (Codex, DSH). It is the same file whether or not the channel is bound to a folder.

- `/memory`, `/memory add` and `/memory show` edit the role's own file in both cases: `memoryAgent` (`core/engine_cmd_sched.go`) returns the project's agent in a channel folder instead of the per-folder agent, whose `ProjectMemoryFile()` would be the channel folder's file.
- `/memory global` uses the directory the member's CLI really runs with: Claude Code's `GlobalMemoryFile` is `UserInstructionsPath` (the `account_home` option, else `CLAUDE_CONFIG_DIR`, else `~/.claude`), and Codex's is `usageCodexHome` (the `codex_home` option, else `CODEX_HOME`, else `~/.codex`).
- A session in a channel folder gets the persona its CLI's way (see `core/channel_folder.go`). Each way reads the role's file again when a session starts, so an edit reaches the next new conversation in a bound channel as it does in an unbound one: Claude Code loads the file itself (`--add-dir`), Codex gets it in the preamble that `startSessionWith` builds and the first message of a new thread carries (a resumed thread keeps what it was started with), and DSH gets a copy that `StartSession` builds again (`refreshChannelFolderPersona`).
- DSH and plain ACP members do not implement `core.MemoryFileProvider`; `/memory` answers that the agent has no memory file.

## Where the follow-up lines plug in

| Line | Plugs in at | Owns these files |
|---|---|---|
| Folder fence | The fence functions in each `agent/<cli>/scope.go`. Reads `Scope.WorkDir`, `AddDirs`, `RoleDir` and `Mode`. | `agent/claudecode/scope.go` (`scopeFenceArgs`), `agent/codex/scope.go` (`scopeFencePrompt`), `agent/acp/scope.go` (`scopeFenceArgs`), `bridge/scope/scope.go` (fields of `Scope`, if it needs more), DSH entry (`agent/dsh/dsh.go`) |
| Browser | `core.RegisterTapTool` in its own file. If a CLI has its own browser tool, the mount decision goes in `MCPServers` or in that CLI's `scopeToolArgs`. | new `core/api_tap_browser.go` |
| Computer use | The same as Browser. CLIs with native computer use keep it, and the decision whether to mount the bridge's tool goes in `MCPServers` or the CLI's `scopeToolArgs`. Approval is the tool's `Approval` function (above). | new `core/api_tap_computer.go` |
| UI | Shows channel folders and approvals. It already sends `work_dir` / `add_dirs` on every frame. The calls recorded by `/tap` are in the bridge log. | `dsh/collab/folders.mjs` (`accessOf`, folder store), `dsh/collab/cloudweb.mjs` (frame fields), `dsh/collab/approvals.mjs` (approval cards) |

## Windows: the level that really holds

Windows has no ShellFence, so `osShellFence` returns false for every CLI and `Level` can never report `full`. The levels below are what the code really enforces, not a target:

| CLI | Windows | What holds |
|---|---|---|
| Claude Code | `half` (2.1.314+), `remind` (older) | `permissions.blockWritesOutsideWorkingDirectories` refuses `Write`/`Edit`/`NotebookEdit` outside the folders; it does not cover shell commands. The setting is ignored before 2.1.314, so `Level` checks the installed CLI and claims only `remind` then. |
| Codex | `remind` | The bridge passes `sandbox_workspace_write.writable_roots`, but `osShellFence("codex")` is false until a real Windows run proves the native Windows sandbox holds. Codex can enforce more on Windows (MXC or the elevated setup), so this row under-reports rather than over-claims. |
| DSH, pi | `half` | The fence-guard hook refuses their file-writing tools; shell commands are not held. The hook is a Python entry (`run.py` → `fence-guard.py`) and the path list uses `os.PathListSeparator`, so the code is cross-platform; a Windows machine run has not been done yet. |
| OpenCode, Kimi, others | `remind` | Folders are written into the prompt only. OpenCode is wired but deliberately unlisted until it has run on a real CLI. |

Evidence: [Claude Code settings reference](https://code.claude.com/docs/en/settings-reference#permissions-blockwritesoutsideworkingdirectories) (the key, the tools it covers, and v2.1.314); [Claude Code sandboxing](https://code.claude.com/docs/en/sandboxing) ("Bash sandboxing runs on macOS, Linux, and WSL2. On Windows, run Claude Code in WSL2"); [Codex Windows sandbox](https://developers.openai.com/codex/windows/windows-sandbox.md) (mxc / elevated / unelevated).

## The self-use area the fence keeps writable

When the fence is turned on, the bot must still be able to write these places, or it breaks:

- its role directory (`Scope.RoleDir`), except the files listed below;
- its memory (the memory/notes directories the role uses);
- the task board (`BOARD_DIR`, set in `core/role_env.go`);
- temp directories (`$TMPDIR`, `/tmp`);
- the bridge's local socket (`<data dir>/run/api.sock`): `bothouse send`, `mcp-tap` and the other subcommands talk to the bridge through it.

`scope.FenceEnv` adds the task board and the bridge socket to the writable roots; the temp directories stay writable. The persona files and the hook configuration are refused by `Scope.ProtectedFiles`:

- `CLAUDE.md`, `AGENTS.md` and the other persona files in the role directory;
- `.claude/settings.json`, `.codex/hooks.json` and the channel CODEX_HOME hooks.

## Per-channel permission level

A channel can set a permission level for each member: `full`, `edit`, `ask` or `readonly`. The web side resolves the effective level (the member's pick in the channel, else the channel-wide level, else the member's own mode). The bridge only receives it as `access` on each chat frame and keeps it per session key in the project state (`channel_access`). A frame that omits `access` changes nothing; an empty string clears the level.

- **Start.** Every `StartSession` carries `SessionSettings.Mode`. Claude Code, Codex and ACP read it with `core.SessionMode` and use it instead of the agent's own mode. If the level maps to the agent's own mode, `Mode` stays empty.
- **Fence.** The fence reads the same mode in `Scope.Mode`, so the folder rules follow the level the session really runs at.
- **Change.** `SessionSettings` is compared at the start of every turn. A different level recycles the session and resumes the same conversation on the next turn. There is no hot switch.
- **Auto-approve.** Approval follows the session's real mode (`stateAutoApproves`, `startApproveAll`), not the agent's own mode.
- **Tables.** Claude Code: full=bypassPermissions, edit=acceptEdits, ask=default, readonly=plan. Codex: full=yolo, edit=full-auto, ask=suggest, readonly=suggest (Codex has no stricter mode, so it reports `ask`). ACP and DSH use the modes the agent advertises at run time (a level with no matching mode is not offered). Other agents do not support per-channel levels and keep their own mode.
- **Report.** `GET /api/v1/access` lists, per project, its own mode, level and fence, and the levels it can run at. A project with no `levels` keeps its own level.

## Known gaps (left to later work)

- **DSH and pi are half.** Their fence-guard hook holds the file-writing tools, not shell commands. A Windows run has not been done; the level claims `half`, never `full`.
- **ACP channel folders.** An ACP agent gets the channel folder only as its cwd. No other folder rule reaches the agent.
- **Claude Code MCP env.** `ClaudeArgs` writes the caller variables into the config's `env`, so the server gets them even if Claude Code passes its MCP children a reduced environment.
