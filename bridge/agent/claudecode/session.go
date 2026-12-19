package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// claudeSession manages a long-running Claude Code process using
// --input-format stream-json and --permission-prompt-tool stdio.
//
// In "auto" mode, permission requests are auto-approved internally
// (avoiding --dangerously-skip-permissions which fails under root).
type claudeSession struct {
	workerTools     map[string]core.Event // scanner-owned, pending tool_use_id to invocation
	inputs          queuedInputs          // #2687: user messages the CLI has not taken yet
	cmd             *exec.Cmd
	stdin           io.WriteCloser
	stdinMu         sync.Mutex
	events          chan core.Event
	sessionID       atomic.Value // stores string
	permissionMode  atomic.Value // stores string
	autoApprove     atomic.Bool
	acceptEditsOnly atomic.Bool
	dontAsk         atomic.Bool
	workDir         string
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	alive           atomic.Bool

	// maomao fork: on --resume the CLI reports background tasks the previous
	// process left behind (system/task_notification before the first init) and
	// answers that report with an empty, zero-turn result before it reads our
	// message. sawInit/startupNotice let handleResult drop that result instead
	// of ending the user's turn with "(empty response)".
	sawInit       atomic.Bool
	startupNotice atomic.Bool

	// #2042: the CLI's current API retry attempt (0 = not retrying), polled by
	// the engine for the progress card's wait line (APIRetryAttempt). Kept out of
	// the event channel on purpose, see the api_retry case (#1562).
	apiRetry atomic.Int64

	// maomao fork: background tasks still running (see bgtasks.go).
	bgTasks        atomic.Int32
	bgTasksEndedAt atomic.Int64 // unix nanos when the count last dropped to 0

	// maomao fork: sub-agent table (see subtasks.go).
	subTasks subTaskTable

	// activeModel stores the model id reported by the CLI's init event (e.g.
	// "claude-opus-4-7[1m]"). It may be empty if the init event hasn't
	// carried a model field yet; callers should fall back to the Agent's
	// configured model.
	activeModel atomic.Value // stores string

	// usageMu guards lastUsage. Populated from the most recent result event.
	usageMu   sync.Mutex
	lastUsage *core.ContextUsage
	// lastCostUSD: the CLI's total_cost_usd at the previous result. It is the running
	// total of this process (measured 11-11: 0.0054 then 0.0064 over two turns, num_turns
	// 1 then 2), so a turn's cost is the difference (#1448).
	lastCostUSD float64
	// reportedWindow is modelUsage[*].contextWindow from the last result event (guarded by
	// usageMu): the window the CLI itself uses, e.g. 1000000 for claude-opus-5-5 (no "[1m]" in
	// the id) or 200000 for a model it does not recognise. 0 until a result is seen.
	reportedWindow int

	// maomao fork: an API error (e.g. usage limit) ends the turn; if the CLI
	// never follows it with a result event, apiErrTimer synthesizes one so the
	// turn (typing, busy flag) cannot hang. apiErrFired drops the late real one.
	apiErrMu sync.Mutex
	// Reply text seen before a Stop hook blocked the turn. When the model
	// answers the block with only a short addendum, the CLI result holds just
	// that addendum; handleResult puts the blocked reply back in front of it.
	replyMu         sync.Mutex
	lastText        string
	preStopText     string
	preStopWithhold bool // #1907 copy gate: never merge the blocked draft back
	apiErrTimer     *time.Timer
	apiErrFired     bool
	apiErrClosed    bool // events channel closed; guarded by apiErrMu
	// quotaPending/quotaReset: this turn's API error was an exhausted quota; the
	// turn-ending result carries core.MetaQuotaExhausted. Guarded by apiErrMu.
	quotaPending bool
	quotaReset   string

	// gracefulStopTimeout is how long Close() waits for a clean exit
	// (stdin close → Stop hooks → process exit) before escalating to
	// SIGTERM and then SIGKILL. Default: 120s to match claude-mem's
	// Stop hook timeout. The wait ends as soon as the process exits,
	// so typical shutdowns take seconds, not the full timeout.
	gracefulStopTimeout time.Duration
	ccHooks             *ccPermissionHookRunner // Claude Code PermissionRequest hook runner

	// startupWarning holds a one-time message to surface to the IM user at
	// session start (e.g. when a permission mode was silently downgraded).
	startupWarning string

	// promptFilePath is the per-spawn temp file holding the merged
	// content for --append-system-prompt-file when this session needs
	// platform- or user-specific append text that the shared
	// cc-connect-system.md cannot represent. Removed on Close. Empty
	// when the session reuses the shared file (the common 99% case)
	// or when there is nothing to append.
	promptFilePath string
	speechBlocks   map[int]bool // scanner-owned; only explicit text blocks

	// maomao fork: CancelTurn sent an interrupt control_request; the turn's
	// non-success result then ends it with an EventError (core only logs it).
	interrupting atomic.Bool
	interruptSeq atomic.Int64
	// Control requests this session sent and waits for the answer of, by request_id
	// (chan map[string]any); see handleControlResponse.
	controlWaiters sync.Map
}

// StartupWarning implements core.StartupWarner. Returns a non-empty string
// when the session was started under degraded conditions that the user should
// know about (e.g. bypassPermissions downgraded to auto under root).
func (cs *claudeSession) StartupWarning() string { return cs.startupWarning }

// sharedSystemPromptRelPath is the location under ccDataDir where the
// shared cc-connect system prompt file lives. Reused across every spawn
// that doesn't need per-session customization (the 99% case).
const sharedSystemPromptRelPath = "agent-prompts/bothouse-system.md"

// ensureSharedSystemPromptFile lazily writes <ccDataDir>/agent-prompts/
// cc-connect-system.md with the cc-connect default AgentSystemPrompt
// content, returning the path. The file is the workaround for the
// Windows 8192-byte command-line limit (issue #1376): cc-connect's
// built-in prompt is ~9KB on its own, so passing it inline via
// --append-system-prompt blows past the cap regardless of whether the
// user configured any customization.
//
// The file is only (re)written when missing or when its content differs
// from the current AgentSystemPrompt() — this lets cc-connect upgrades
// refresh the prompt automatically without per-spawn overhead. claude
// only reads the file at startup and never writes it, so there is no
// concurrent-write race even when multiple sessions spawn at once.
//
// If ccDataDir is empty (unlikely in production, but possible in tests),
// the file lands in os.TempDir.
func ensureSharedSystemPromptFile(ccDataDir, content string) (string, error) {
	base := ccDataDir
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "agent-prompts")
	path := filepath.Join(base, sharedSystemPromptRelPath)

	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// writeTempAppendPromptFile writes the merged prompt content to a
// per-spawn temp file under ccDataDir/agent-prompts/, returning the
// path. Used only when the prompt has session-specific bits (platform
// FormattingInstructions or user-configured append_system_prompt) that
// the shared file cannot represent. A unique name from CreateTemp
// avoids two concurrent customised sessions overwriting each other.
//
// The caller is responsible for removing the file on session Close.
func writeTempAppendPromptFile(ccDataDir, content string) (string, error) {
	base := ccDataDir
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "agent-prompts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "bothouse-system-*.md")
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", err
	}
	// os.CreateTemp defaults to mode 0600 owned by the cc-connect process
	// user (often root when launched by systemd). When the agent is spawned
	// under run_as_user, the target user is different and gets EACCES on
	// 0600 root-owned files (issue #1429). The shared prompt file already
	// uses 0o644 (see ensureSharedSystemPromptFile → writeFileAtomic);
	// the per-spawn temp file is just a superset of the shared content
	// and is equally non-secret, so we mirror that mode here.
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("claudecode: chmod per-spawn prompt file 0o644: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// writeFileAtomic writes data to path via a temp file + rename, so a
// crash mid-write does not leave a half-written prompt file that the
// next spawn would mistake for valid content.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".bothouse-system-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// buildAppendSystemPrompt concatenates the cc-connect functionality prompt,
// platform formatting instructions, and the user's custom append prompt into
// the single string passed to Claude's --append-system-prompt-file flag.
// That flag only honors its last occurrence (a second flag overwrites the
// first), so all appended content must be merged here. Returns "" when
// nothing is to append.
func buildAppendSystemPrompt(agentPrompt, platformPrompt, userAppend string) string {
	var parts []string
	if agentPrompt != "" {
		if platformPrompt != "" {
			agentPrompt += "\n## Formatting\n" + platformPrompt + "\n"
		}
		parts = append(parts, agentPrompt)
	}
	if userAppend != "" {
		parts = append(parts, userAppend)
	}
	return strings.Join(parts, "\n")
}

// withSessionEnvKeys adds the keys this session sets on purpose to the spawn allowlist, so they cross
// the sudo boundary under run_as_user. Those are the role env (CC_PROJECT / CC_SESSION_KEY /
// CC_DATA_DIR / CC_BIN, without which `bothouse member` inside the role cannot tell whose turn it is),
// provider keys and run_as_env. Only these keys are added, per spawn: DefaultEnvAllowlist stays as
// narrow as it is. codex does the same (agent/codex/runas.go:codexCommand).
func withSessionEnvKeys(allow, extraEnv []string) []string {
	out := append([]string(nil), allow...)
	for _, kv := range extraEnv {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			out = append(out, k)
		}
	}
	return out
}

func newClaudeSession(ctx context.Context, workDir, cliBin string, cliExtraArgs []string, cmdArgsFlag string, model, effort, sessionID, mode, systemPrompt, appendSystemPrompt string, allowedTools, disallowedTools []string, pluginDirs []string, extraEnv []string, platformPrompt string, disableVerbose bool, spawnOpts core.SpawnOptions, maxContextTokens int, ccDataDir string, voiceStream bool, channelArgs ...string) (*claudeSession, error) {
	sessionCtx, cancel := context.WithCancel(ctx)

	// Claude Code rejects bypassPermissions when running as root.
	// Downgrade to "auto" which auto-approves internally in cc-connect.
	var rootDowngradeWarning string
	if mode == "bypassPermissions" && os.Geteuid() == 0 {
		slog.Warn("claudeSession: bypassPermissions not allowed under root, downgrading to auto mode")
		mode = "auto"
		rootDowngradeWarning = "⚠️ Running as root: bypassPermissions mode is not supported and has been downgraded to auto. The agent may still pause on high-risk operations."
	}

	// innerArgs are Claude Code CLI flags — when a wrapper is used with
	// cmdArgsFlag these get bundled into a single passthrough string.
	// outerArgs are flags the wrapper itself understands (e.g. --model).
	innerArgs := []string{
		"--output-format", "stream-json",
		"--input-format", "stream-json",
		"--permission-prompt-tool", "stdio",
		"--replay-user-messages",
	}
	if voiceStream {
		innerArgs = append(innerArgs, "--include-partial-messages")
	}
	innerArgs = append(innerArgs, channelArgs...) // #2751 channel folder: role dir + extra folders
	if !disableVerbose {
		innerArgs = append(innerArgs, "--verbose")
	}

	if mode != "" && mode != "default" {
		innerArgs = append(innerArgs, "--permission-mode", mode)
	}
	switch sessionID {
	case "", core.ContinueSession:
		// Truly fresh session — no resume, no continue.
	default:
		// Resuming a known session ID — this is cc-connect's own session
		// from a previous connection, safe to resume directly.
		innerArgs = append(innerArgs, "--resume", sessionID)
	}
	if len(allowedTools) > 0 {
		innerArgs = append(innerArgs, "--allowedTools", strings.Join(allowedTools, ","))
	}
	if len(disallowedTools) > 0 {
		innerArgs = append(innerArgs, "--disallowedTools", strings.Join(disallowedTools, ","))
	}

	// Load plugins from specified directories.
	for _, dir := range pluginDirs {
		innerArgs = append(innerArgs, "--plugin-dir", dir)
	}

	// Handle custom system prompt (replaces Claude's default system prompt).
	if systemPrompt != "" {
		innerArgs = append(innerArgs, "--system-prompt", systemPrompt)
	}

	// Append the cc-connect functionality prompt, platform formatting hints,
	// and the user's custom append prompt — via Claude's
	// --append-system-prompt-file flag (not --append-system-prompt). Writing
	// to a file avoids the Windows 8192-byte command-line limit (#1376):
	// AgentSystemPrompt is ~9KB on its own and grew past the cap in v1.3.3,
	// so even users with no customization need this workaround.
	//
	// Two paths exist to keep the common case zero-overhead:
	//   • 99% case (no platform formatting, no user append) — reuse the
	//     shared cc-connect-system.md file written once at startup; no
	//     per-spawn write, no cleanup needed.
	//   • 1% edge case (Slack/Weixin/MAX platform formatting or user-set
	//     append_system_prompt) — write a per-spawn temp file containing
	//     the merged content, removed on Close.
	//
	// Claude only reads the file at startup and never writes it, so the
	// shared file is safe under concurrent spawns.
	var promptFilePath string
	var promptFileIsShared bool
	if appended := buildAppendSystemPrompt(core.AgentSystemPrompt(), platformPrompt, appendSystemPrompt); appended != "" {
		if platformPrompt == "" && appendSystemPrompt == "" {
			path, err := ensureSharedSystemPromptFile(ccDataDir, appended)
			if err != nil {
				cancel()
				return nil, fmt.Errorf("claudeSession: ensure shared prompt file: %w", err)
			}
			promptFilePath = path
			promptFileIsShared = true
		} else {
			path, err := writeTempAppendPromptFile(ccDataDir, appended)
			if err != nil {
				cancel()
				return nil, fmt.Errorf("claudeSession: write per-spawn prompt file: %w", err)
			}
			promptFilePath = path
		}
		innerArgs = append(innerArgs, "--append-system-prompt-file", promptFilePath)
	}

	if effort != "" {
		innerArgs = append(innerArgs, "--effort", effort)
	}
	if maxContextTokens > 0 {
		innerArgs = append(innerArgs, "--max-context-tokens", strconv.Itoa(maxContextTokens))
	}

	// outerArgs are understood by both the wrapper and Claude CLI directly.
	var outerArgs []string
	if model != "" {
		outerArgs = append(outerArgs, "--model", model)
	}

	slog.Debug("claudeSession: starting", "innerArgs", core.RedactArgs(innerArgs), "outerArgs", core.RedactArgs(outerArgs), "dir", workDir, "mode", mode, "run_as_user", spawnOpts.RunAsUser)

	// Per-spawn defense in depth: if run_as_user is set, re-run the cheap
	// preflight (sudo still works + target still can't escalate) right
	// before we build the command. This catches sudoers being edited
	// between startup preflight and now.
	if spawnOpts.IsolationMode() {
		verifyCtx, verifyCancel := context.WithTimeout(sessionCtx, 10*time.Second)
		err := core.VerifyRunAsUserCheap(verifyCtx, core.ExecSudoRunner{}, spawnOpts.RunAsUser)
		verifyCancel()
		if err != nil {
			cancel()
			return nil, fmt.Errorf("claudeSession: run_as_user spawn refused: %w", err)
		}
	}

	// Build final argument list.
	// When cmdArgsFlag is set (e.g. "-a"), inner args are bundled into a
	// single passthrough string via that flag, while outer args (--model etc.)
	// are appended directly so the wrapper can also interpret them.
	// Args containing spaces/newlines are quoted so the wrapper's command-line
	// parser (e.g. splitCommandLine) keeps them as single tokens.
	// Result: my-cli code -t foo -a "--verbose --append-system-prompt 'long text'" --model x
	var allArgs []string
	if cmdArgsFlag != "" {
		allArgs = append(allArgs, cliExtraArgs...)
		allArgs = append(allArgs, cmdArgsFlag, shellJoinArgs(innerArgs))
		allArgs = append(allArgs, outerArgs...)
	} else {
		allArgs = append(allArgs, cliExtraArgs...)
		allArgs = append(allArgs, innerArgs...)
		allArgs = append(allArgs, outerArgs...)
	}
	// Under run_as_user isolation, sudo -i ignores cmd.Dir (it chdirs to the
	// target user's HOME), so the workspace must be re-applied inside the
	// spawn. WorkDir tells BuildSpawnCommand to wrap the command with a chdir;
	// the path itself is passed through RunAsChdirEnv below.
	spawnOpts.WorkDir = workDir
	if spawnOpts.IsolationMode() {
		spawnOpts.EnvAllowlist = withSessionEnvKeys(spawnOpts.EnvAllowlist, extraEnv)
	}
	cmd := core.BuildSpawnCommand(sessionCtx, spawnOpts, cliBin, allArgs...)
	cmd.Dir = workDir
	// Put the child into its own process group so Close() can terminate the
	// entire descendant tree (claude CLI → MCP server bridges → ...) with a
	// single signal. Without this, killing only the direct child can leave
	// MCP grandchildren (e.g. the Telegram bridge bun process) spinning at
	// 100% CPU after their parent's stdio pipe closes.
	prepareCmdForKill(cmd)
	// Filter out CLAUDECODE env var to prevent "nested session" detection,
	// since cc-connect is a bridge, not a nested Claude Code session.
	env := filterEnv(os.Environ(), "CLAUDECODE")
	// A bridge started from inside a Claude Code session of an older bridge inherits
	// that session's DISABLE_AUTO_COMPACT=1, which would switch subagent compaction
	// off again (see compactionEnv); only config.toml [env] may set it.
	env = filterEnv(env, "DISABLE_AUTO_COMPACT")
	if len(extraEnv) > 0 {
		env = core.MergeEnv(env, extraEnv)
	}
	// Signal to PermissionRequest hooks that they are running inside
	// cc-connect. Hooks can check this env var to skip LLM calls on
	// the Claude Code side (the hook result is ignored anyway when
	// --permission-prompt-tool stdio is active). cc-connect runs the
	// hook itself without this env var, so the real work happens only
	// once.
	env = core.MergeEnv(env, []string{"CC_CONNECT_PERMISSION_HOOK_SKIP=1"})
	// Carry the intended working directory across the sudo -i boundary so the
	// re-chdir wrapper in BuildSpawnCommand can restore it (sudo -i would
	// otherwise leave the agent in the target user's HOME). Only meaningful
	// under isolation; FilterEnvForSpawn keeps it because mergedAllowlist
	// includes RunAsChdirEnv whenever WorkDir is set.
	if spawnOpts.IsolationMode() && workDir != "" {
		env = core.MergeEnv(env, []string{core.RunAsChdirEnv + "=" + workDir})
	}
	// When run_as_user is set, strip the supervisor's environment down to
	// the allowlist before passing it to sudo. sudo --preserve-env also
	// enforces this, but filtering here makes the cc-connect spawn argv
	// the single source of truth.
	env = core.FilterEnvForSpawn(env, spawnOpts)
	env = core.MergeEnv(env, []string{"CLAUDE_CODE_ENTRYPOINT=" + core.ClaudeEntrypointForEnv(env)})
	cmd.Env = env

	var providerEnvSnapshot []string
	for _, e := range env {
		for _, prefix := range []string{"ANTHROPIC_", "CLAUDE_", "AWS_", "NO_PROXY", "DISABLE_"} {
			if strings.HasPrefix(e, prefix) {
				providerEnvSnapshot = append(providerEnvSnapshot, e)
				break
			}
		}
	}
	slog.Debug("claudeSession: spawn details",
		"bin", cliBin,
		"allArgs", core.RedactArgs(allArgs),
		"model", model,
		"providerEnv", core.RedactEnv(providerEnvSnapshot))

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("claudeSession: stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("claudeSession: stdout pipe: %w", err)
	}

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		if promptFilePath != "" && !promptFileIsShared {
			_ = os.Remove(promptFilePath)
		}
		cancel()
		return nil, fmt.Errorf("claudeSession: start: %w", err)
	}

	// Only remember the prompt path for cleanup when it is the per-spawn
	// temp variant. The shared cc-connect-system.md file is reused across
	// all sessions and must never be deleted by an individual session's
	// Close.
	var cleanupPromptPath string
	if !promptFileIsShared {
		cleanupPromptPath = promptFilePath
	}

	cs := &claudeSession{
		cmd:                 cmd,
		stdin:               stdin,
		events:              make(chan core.Event, 64),
		workDir:             workDir,
		ctx:                 sessionCtx,
		cancel:              cancel,
		done:                make(chan struct{}),
		gracefulStopTimeout: 120 * time.Second,
		ccHooks:             newCCPermissionHookRunner(workDir),
		startupWarning:      rootDowngradeWarning,
		promptFilePath:      cleanupPromptPath,
	}
	if slices.Contains(channelArgs, "--restricted") {
		cs.workerTools = make(map[string]core.Event)
	}
	cs.setPermissionMode(mode)
	cs.sessionID.Store(sessionID)
	cs.alive.Store(true)

	go cs.readLoop(stdout, &stderrBuf)

	return cs, nil
}

func (cs *claudeSession) readLoop(stdout io.ReadCloser, stderrBuf *bytes.Buffer) {
	waitErrCh, waitDone := cs.startReadLoopWait(stdout)
	defer cs.finishReadLoop(waitErrCh, stderrBuf)

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		cs.handleReadLoopLine(scanner.Text())
	}

	cs.handleReadLoopScanErr(scanner.Err(), waitDone)
}

func (cs *claudeSession) startReadLoopWait(stdout io.ReadCloser) (<-chan error, <-chan struct{}) {
	waitErrCh := make(chan error, 1)
	waitDone := make(chan struct{})

	go func() {
		waitErrCh <- cs.cmd.Wait()
		close(waitDone)
	}()

	go func() {
		select {
		case <-cs.ctx.Done():
			_ = stdout.Close()
			return
		case <-waitDone:
		}

		// Grace period: give scanner a brief window to drain any data the
		// agent wrote to the pipe buffer before exiting. If scanner finishes
		// on its own (pipe fully closed, no descendants holding it),
		// cs.done fires first and we skip the force-close entirely
		select {
		case <-cs.done:
			return
		case <-time.After(50 * time.Millisecond):
		}
		_ = stdout.Close()
	}()

	return waitErrCh, waitDone
}

func (cs *claudeSession) finishReadLoop(waitErrCh <-chan error, stderrBuf *bytes.Buffer) {
	err := <-waitErrCh

	cs.alive.Store(false)
	if err != nil {
		stderrMsg := ""
		if stderrBuf != nil {
			stderrMsg = strings.TrimSpace(stderrBuf.String())
		}
		if stderrMsg != "" {
			slog.Error("claudeSession: process failed", "error", err, "stderr", stderrMsg)
			evt := core.Event{Type: core.EventError, Error: fmt.Errorf("%s", stderrMsg)}
			select {
			case cs.events <- evt:
			case <-cs.ctx.Done():
				// INVARIANT: readLoop must close cs.events and cs.done exactly once
				// on every termination path. Callers (engine event loop) rely on
				// these closures to observe session end.
			}
		}
	}
	cs.apiErrMu.Lock()
	cs.apiErrClosed = true // the fallback timer must not send after close
	if cs.apiErrTimer != nil {
		cs.apiErrTimer.Stop()
		cs.apiErrTimer = nil
	}
	cs.apiErrMu.Unlock()
	cs.closeSubTasks()
	close(cs.events)
	close(cs.done)
}

func (cs *claudeSession) handleReadLoopScanErr(err error, waitDone <-chan struct{}) {
	if err == nil {
		return
	}

	select {
	case <-cs.ctx.Done():
		return
	case <-waitDone:
		return
	default:
	}

	slog.Error("claudeSession: scanner error", "error", err)
	evt := core.Event{Type: core.EventError, Error: fmt.Errorf("read stdout: %w", err)}
	select {
	case cs.events <- evt:
	case <-cs.ctx.Done():
		return
	}
}

func (cs *claudeSession) handleReadLoopLine(line string) {
	if line == "" {
		return
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		slog.Debug("claudeSession: non-JSON line", "line", line)
		return
	}

	eventType, _ := raw["type"].(string)
	slog.Debug("claudeSession: event", "type", eventType)

	if eventType == "assistant" || eventType == "result" || eventType == "stream_event" {
		cs.apiRetry.Store(0) // #2042: the model answered, the retry is over
	}
	switch eventType {
	case "system":
		cs.handleSystem(raw)
	case "stream_event":
		cs.handleSpeechDelta(raw)
	case "assistant":
		cs.handleAssistant(raw)
	case "user":
		if replay, _ := raw["isReplay"].(bool); replay && !isSubAgentMessage(raw) {
			cs.inputs.echoed()
		}
		cs.handleUser(raw)
	case "result":
		if !isCompactionResult(raw) {
			cs.inputs.resulted() // before the result reaches the engine, which may close the process on it
		}
		cs.handleResult(raw)
	case "control_request":
		cs.handleControlRequest(raw)
	case "control_response":
		cs.handleControlResponse(raw)
	case "control_cancel_request":
		requestID, _ := raw["request_id"].(string)
		slog.Debug("claudeSession: permission cancelled", "request_id", requestID)
	default:
		// Unknown event types are not silently dropped — they are logged
		// at debug level with the full payload so future diagnosis of
		// new Claude Code event shapes (e.g. compaction, hook events)
		// is possible from the log stream. Compaction events are
		// recognized in handleResult via their `result` subtype rather
		// than the top-level event type.
		slog.Debug("claudeSession: unrecognized event type", "type", eventType, "raw", raw)
	}
}

// isCompactionResult reports whether a `type:"result"` event is actually
// a mid-turn compaction notification. Claude Code uses the value
// `compact` in newer CLI versions and `compaction` in older ones; we
// accept both to be safe across CLI rollouts (issue #481).
func isCompactionResult(raw map[string]any) bool {
	return resultSubtype(raw) == "compact" || resultSubtype(raw) == "compaction"
}

// resultSubtype extracts the optional `subtype` field from a result
// event payload. Empty string when missing.
func resultSubtype(raw map[string]any) string {
	if s, ok := raw["subtype"].(string); ok {
		return s
	}
	return ""
}

func (cs *claudeSession) handleSystem(raw map[string]any) {
	switch sub, _ := raw["subtype"].(string); sub {
	case "init":
		cs.sawInit.Store(true)
	case "task_notification":
		if !cs.sawInit.Load() {
			cs.startupNotice.Store(true)
		}
		cs.handleSubTaskEvent(sub, raw)
	case "task_started", "task_progress", "task_updated":
		cs.handleSubTaskEvent(sub, raw)
	case "background_tasks_changed":
		cs.handleBackgroundTasksChanged(raw)
	case "api_retry":
		// #1562: the CLI retrying a failed request is not the agent doing anything. Forwarding
		// it (the session_id event below) bumped the engine's last-event time, and the team
		// watch renewed a Qwen workspace 10 times while every request returned 500
		// "Context size has been exceeded" (11-13 10:15–10:55).
		if sid, ok := raw["session_id"].(string); ok && sid != "" {
			cs.sessionID.Store(sid)
		}
		slog.Info("claudeSession: CLI retrying an API request", "attempt", raw["attempt"], "status", raw["error_status"], "error", raw["error"])
		n, _ := raw["attempt"].(float64)
		if n < 1 {
			n = float64(cs.apiRetry.Load() + 1)
		}
		cs.apiRetry.Store(int64(n))
		return
	case "compact_boundary":
		evt := core.Event{Type: core.EventText, Metadata: map[string]any{core.MetaContextCompacted: true}}
		select {
		case cs.events <- evt:
		case <-cs.ctx.Done():
			return
		}
	}
	if model, ok := raw["model"].(string); ok && model != "" {
		cs.activeModel.Store(model)
	}
	if sid, ok := raw["session_id"].(string); ok && sid != "" {
		cs.sessionID.Store(sid)
		evt := core.Event{Type: core.EventText, SessionID: sid}
		select {
		case cs.events <- evt:
		case <-cs.ctx.Done():
			return
		}
	}
}

// parseClaudeUsage extracts the four token counts Claude reports per API call.
// Missing fields default to zero.
func parseClaudeUsage(usage map[string]any) (input, output, cacheCreation, cacheRead int) {
	if v, ok := usage["input_tokens"].(float64); ok {
		input = int(v)
	}
	if v, ok := usage["output_tokens"].(float64); ok {
		output = int(v)
	}
	if v, ok := usage["cache_creation_input_tokens"].(float64); ok {
		cacheCreation = int(v)
	}
	if v, ok := usage["cache_read_input_tokens"].(float64); ok {
		cacheRead = int(v)
	}
	return
}

// apiErrorResultGrace is how long to wait for the CLI's own result event after
// an API error message before synthesizing one (maomao fork).
var apiErrorResultGrace = 10 * time.Second

// armAPIErrorFallback is called when an assistant event carries an API error.
func (cs *claudeSession) armAPIErrorFallback(raw map[string]any) {
	msg, _ := raw["message"].(map[string]any)
	text := assistantText(msg)
	errKind, _ := raw["error"].(string)
	slog.Warn("claudeSession: API error message, arming result fallback", "error", errKind, "text", text)
	cs.apiErrMu.Lock()
	defer cs.apiErrMu.Unlock()
	if cs.apiErrTimer != nil {
		cs.apiErrTimer.Stop()
	}
	if reset, ok := claudeQuotaExhausted(errKind, text); ok {
		cs.quotaPending, cs.quotaReset = true, reset
	}
	cs.apiErrTimer = time.AfterFunc(apiErrorResultGrace, func() {
		// Hold apiErrMu while sending so finishReadLoop cannot close the
		// channel underneath us; the events buffer makes this non-blocking
		// in practice, and ctx/closed bound the wait otherwise.
		cs.apiErrMu.Lock()
		defer cs.apiErrMu.Unlock()
		cs.apiErrTimer = nil
		if cs.apiErrClosed {
			return
		}
		cs.apiErrFired = true
		slog.Warn("claudeSession: no result after API error, synthesizing turn end", "error", errKind)
		select {
		case cs.events <- core.Event{Type: core.EventResult, Content: text, SessionID: cs.CurrentSessionID(), Done: true, Metadata: cs.takeQuotaMetaLocked(map[string]any{core.MetaResultIsError: true})}:
		case <-cs.ctx.Done():
		}
	})
}

// assistantText joins the text blocks of an assistant message.
func assistantText(msg map[string]any) string {
	var text string
	if arr, ok := msg["content"].([]any); ok {
		for _, it := range arr {
			if m, ok := it.(map[string]any); ok {
				if t, _ := m["text"].(string); t != "" {
					text += t
				}
			}
		}
	}
	return text
}

// claudeQuotaPhrases are lower-cased fragments of the API error text Claude Code
// prints when the plan quota is used up. Source: actual stream-json assistant
// events with is_api_error_message=true and error="rate_limit" in local CLI
// transcripts (claude 2.1.x):
//   - "You've hit your session limit · resets 10pm (Asia/Tokyo)"
//   - "You've hit your weekly limit · resets <time> (<tz>)"
//   - "You've hit your 5-hour limit · resets 6:50pm (Asia/Tokyo)" (claude 2.1.3xx, 10-28)
//   - "API Error: Request rejected (429) · usage limit ..."
//
// The window name in "hit your <window> limit" keeps changing (session, weekly,
// 5-hour), so claudeQuotaHitRe matches the family rather than each wording.
var claudeQuotaPhrases = []string{"usage limit"}

// claudeQuotaHitRe matches "hit your <any window> limit".
var claudeQuotaHitRe = regexp.MustCompile(`(?i)\bhit your\s+[\w\- ]{1,30}?\s*limit\b`)

// claudeQuotaResetRe captures the reset time after " · resets " in the notices
// above, e.g. "10pm (Asia/Tokyo)".
var claudeQuotaResetRe = regexp.MustCompile(`(?i)\bresets\s+(.+?)\s*$`)

// claudeQuotaExhausted reports whether an API error message (error kind and
// text) is Claude Code's quota-exhausted notice, and the reset time it gives.
func claudeQuotaExhausted(errKind, text string) (reset string, ok bool) {
	if errKind != "rate_limit" {
		return "", false
	}
	lower := strings.ToLower(text)
	hit := claudeQuotaHitRe.MatchString(text)
	for _, p := range claudeQuotaPhrases {
		if hit || strings.Contains(lower, p) {
			if m := claudeQuotaResetRe.FindStringSubmatch(strings.TrimSpace(text)); m != nil {
				reset = m[1]
			}
			return reset, true
		}
	}
	return "", false
}

// takeQuotaMetaLocked adds the quota-exhausted mark to meta if this turn hit
// the quota, and clears it. Caller holds apiErrMu.
func (cs *claudeSession) takeQuotaMetaLocked(meta map[string]any) map[string]any {
	if !cs.quotaPending {
		return meta
	}
	meta = core.WithQuotaExhausted(meta, cs.quotaReset)
	cs.quotaPending, cs.quotaReset = false, ""
	return meta
}

// takeAPIErrorFallback disarms the fallback when the real result arrives and
// reports whether the fallback already ended this turn (drop the result then).
func (cs *claudeSession) takeAPIErrorFallback() (alreadyFired bool) {
	cs.apiErrMu.Lock()
	defer cs.apiErrMu.Unlock()
	if cs.apiErrTimer != nil {
		cs.apiErrTimer.Stop()
		cs.apiErrTimer = nil
	}
	alreadyFired = cs.apiErrFired
	cs.apiErrFired = false
	return alreadyFired
}

// isSubAgentMessage reports whether an assistant/user event belongs to a
// sub-agent rather than the main agent (maomao fork). claude 2.1.302 streams the
// sub-agents' own messages with parent_tool_use_id set to the Agent call
// (testdata/subagents_fg_bg.jsonl); their progress reaches the channel through
// the sub-agent table (task_progress), not as main-agent events.
func isSubAgentMessage(raw map[string]any) bool {
	id, _ := raw["parent_tool_use_id"].(string)
	return id != ""
}

func (cs *claudeSession) handleAssistant(raw map[string]any) {
	if isSubAgentMessage(raw) {
		return
	}
	msg, ok := raw["message"].(map[string]any)
	if !ok {
		return
	}
	if isErr, _ := raw["is_api_error_message"].(bool); isErr {
		errKind, _ := raw["error"].(string)
		// #1414: a classifier refusal is re-run on a fresh session by the engine;
		// do not stream its text either.
		_, quota := claudeQuotaExhausted(errKind, assistantText(msg))
		if quota || strings.Contains(strings.ToLower(assistantText(msg)), "safeguards flagged this message") {
			// The notice is not a reply: the turn-ending result carries the quota
			// mark and the engine words it, so do not stream the raw text.
			cs.armAPIErrorFallback(raw)
			return
		}
		defer cs.armAPIErrorFallback(raw)
	}

	// Capture per-sub-call input/cache values to drive the reply footer's
	// "ctx N%". Each tool-using turn produces several API sub-calls (one
	// per model turn between tool calls); the result event aggregates
	// usage across all of them, which sums cache_read_input_tokens — a
	// value that legitimately exceeds the context window once tool calls
	// recycle the same cached prefix many times. Using the LAST assistant
	// event's usage instead gives us the prompt size of the final
	// inference call, which is what "context used right now" actually
	// means.
	//
	// Note: `output_tokens` on stream-json assistant events is a placeholder
	// (typically 1), not the real per-call output. The accurate
	// turn-total output count only appears on the result event, so we
	// preserve any prior OutputTokens here and let handleResult populate
	// the final value.
	if usageRaw, ok := msg["usage"].(map[string]any); ok {
		input, _, cc, cr := parseClaudeUsage(usageRaw)
		used := input + cc + cr
		if used > 0 {
			model := cs.GetModel()
			window := claudeContextWindow(model)
			cs.usageMu.Lock()
			if cs.reportedWindow > 0 {
				window = cs.reportedWindow
			}
			prevOutput := 0
			if cs.lastUsage != nil {
				prevOutput = cs.lastUsage.OutputTokens
			}
			cs.lastUsage = &core.ContextUsage{
				UsedTokens:               used,
				TotalTokens:              used + prevOutput,
				InputTokens:              input,
				CachedInputTokens:        cr,
				CacheCreationInputTokens: cc,
				OutputTokens:             prevOutput,
				ContextWindow:            window,
			}
			cs.usageMu.Unlock()
		}
	}

	contentArr, ok := msg["content"].([]any)
	if !ok {
		return
	}
	for _, contentItem := range contentArr {
		item, ok := contentItem.(map[string]any)
		if !ok {
			continue
		}
		contentType, _ := item["type"].(string)
		switch contentType {
		case "tool_use":
			toolName, _ := item["name"].(string)
			if toolName == "AskUserQuestion" {
				continue
			}
			inputSummary := summarizeInput(toolName, item["input"])
			evt := core.Event{Type: core.EventToolUse, ToolName: toolName, ToolInput: inputSummary}
			if id, _ := item["id"].(string); id != "" && cs.workerTools != nil {
				input, _ := item["input"].(map[string]any)
				command, _ := input["command"].(string)
				cs.workerTools[id] = core.Event{ToolName: toolName, ToolInput: command}
			}
			select {
			case cs.events <- evt:
			case <-cs.ctx.Done():
				return
			}
		case "thinking":
			if thinking, ok := item["thinking"].(string); ok && thinking != "" {
				evt := core.Event{Type: core.EventThinking, Content: thinking}
				select {
				case cs.events <- evt:
				case <-cs.ctx.Done():
					return
				}
			}
		case "text":
			if text, ok := item["text"].(string); ok && text != "" {
				cs.noteReplyText(text)
				evt := core.Event{Type: core.EventText, Content: text}
				select {
				case cs.events <- evt:
				case <-cs.ctx.Done():
					return
				}
			}
		}
	}
}

// stopHookFeedbackPrefix starts the user message Claude Code injects when a
// Stop hook blocks the end of a turn.
const stopHookFeedbackPrefix = "Stop hook feedback:"

// copyGateWithheld is in the feedback when the copy gate (contrib/hooks/deliver-check.py, #1907)
// blocked the reply: that draft lacks its reference lines and must never be merged back.
const copyGateWithheld = "文案检查没过"

func (cs *claudeSession) noteReplyText(text string) {
	cs.replyMu.Lock()
	cs.lastText = text
	cs.replyMu.Unlock()
}

// noteStopBlocked keeps the reply that was blocked; with several blocks in one
// turn the longest one is kept.
func (cs *claudeSession) noteStopBlocked(feedback string) {
	cs.replyMu.Lock()
	if strings.Contains(feedback, copyGateWithheld) {
		cs.preStopWithhold = true
	}
	if len(cs.lastText) > len(cs.preStopText) {
		cs.preStopText = cs.lastText
	}
	cs.lastText = ""
	cs.replyMu.Unlock()
}

// takeStopBlockedReply returns the final reply for a turn and clears the
// per-turn state. If a Stop hook blocked a reply and the model then wrote
// only a short addendum, the blocked reply goes in front so the channel does
// not get the addendum alone. A rewrite (the hook asks for the whole reply
// again) replaces the blocked reply: the user gets one version, not both.
// blocked reports whether a Stop hook blocked the turn.
func (cs *claudeSession) takeStopBlockedReply(result string) (reply string, blocked bool) {
	cs.replyMu.Lock()
	pre, withhold := cs.preStopText, cs.preStopWithhold
	cs.preStopText, cs.lastText, cs.preStopWithhold = "", "", false
	cs.replyMu.Unlock()
	if withhold { // #1907: the blocked draft must not reach the channel
		return result, strings.TrimSpace(pre) != ""
	}
	return mergeStopBlockedReply(pre, result), strings.TrimSpace(pre) != ""
}

func mergeStopBlockedReply(pre, result string) string {
	return core.MergeStopBlockedReply(pre, result)
}

func (cs *claudeSession) handleUser(raw map[string]any) {
	if isSubAgentMessage(raw) {
		return
	}
	msg, ok := raw["message"].(map[string]any)
	if !ok {
		return
	}
	contentArr, ok := msg["content"].([]any)
	if !ok {
		return
	}
	for _, contentItem := range contentArr {
		item, ok := contentItem.(map[string]any)
		if !ok {
			continue
		}
		contentType, _ := item["type"].(string)
		if contentType == "text" {
			if t, _ := item["text"].(string); strings.HasPrefix(t, stopHookFeedbackPrefix) {
				cs.noteStopBlocked(t)
			}
			continue
		}
		if contentType == "tool_result" {
			isError, _ := item["is_error"].(bool)
			var result string
			switch c := item["content"].(type) {
			case string:
				result = c
			case []any:
				var parts []string
				for _, elem := range c {
					if m, ok := elem.(map[string]any); ok {
						if t, _ := m["text"].(string); t != "" {
							parts = append(parts, t)
						}
					}
				}
				result = strings.Join(parts, "\n")
			}
			if isError {
				slog.Debug("claudeSession: tool error", "content", result)
			}
			success := !isError
			code := 0
			if isError {
				code = 1
			}
			evt := core.Event{
				Type:         core.EventToolResult,
				ToolResult:   strings.TrimSpace(result),
				ToolExitCode: &code,
				ToolSuccess:  &success,
			}
			if cs.workerTools != nil {
				id, _ := item["tool_use_id"].(string)
				evt.ToolName, evt.ToolInput = cs.workerTools[id].ToolName, cs.workerTools[id].ToolInput
				delete(cs.workerTools, id)
			}
			select {
			case cs.events <- evt:
			case <-cs.ctx.Done():
				return
			}
		}
	}
}

func (cs *claudeSession) handleResult(raw map[string]any) {
	if !isCompactionResult(raw) && cs.takeAPIErrorFallback() {
		slog.Info("claudeSession: dropping late result, turn already ended by API error fallback")
		return
	}
	// Taken before any early return so the mark cannot leak into the next turn.
	var quotaMeta map[string]any
	if !isCompactionResult(raw) {
		cs.apiErrMu.Lock()
		quotaMeta = cs.takeQuotaMetaLocked(nil)
		cs.apiErrMu.Unlock()
	}
	var content string
	if result, ok := raw["result"].(string); ok {
		content = result
	}
	stopBlocked := false
	if !isCompactionResult(raw) {
		content, stopBlocked = cs.takeStopBlockedReply(content)
	}
	if sid, ok := raw["session_id"].(string); ok && sid != "" {
		cs.sessionID.Store(sid)
	}
	if !isCompactionResult(raw) && cs.startupNotice.Swap(false) {
		if turns, _ := raw["num_turns"].(float64); turns == 0 && content == "" {
			slog.Info("claudeSession: dropping empty result for a startup task notification")
			return
		}
	}

	// Compaction events arrive as `type:"result"` with `subtype:"compact"`
	// or `subtype:"compaction"`. They are NOT turn completion — the CLI
	// is mid-task and will continue streaming subsequent tool calls and
	// assistant messages after the compaction step. Treating these as
	// Done=true would make the engine's processInteractiveEvents return
	// early and drop the rest of the turn (issue #481).
	isCompaction := isCompactionResult(raw)
	if !isCompaction && cs.interrupting.Swap(false) && resultSubtype(raw) != "success" {
		// CancelTurn: the CLI ends an interrupted turn with error_during_execution.
		select {
		case cs.events <- core.Event{Type: core.EventError, Content: "claude: turn interrupted", SessionID: cs.CurrentSessionID()}:
		case <-cs.ctx.Done():
		}
		return
	}
	if isCompaction {
		slog.Info("claudeSession: mid-turn compaction event; continuing turn", "subtype", resultSubtype(raw))
	}

	// Aggregated usage across all sub-calls in this turn — used for billing-
	// style reporting in the EventResult event (slog turn-complete log etc.).
	// We do NOT pull input/cache values into cs.lastUsage from here:
	// cache_read_input_tokens is summed across every sub-call that hit the
	// cached prefix, so on long agentic turns it vastly exceeds the model
	// context window. The per-sub-call usage captured in handleAssistant
	// gives a faithful "context used right now" snapshot.
	//
	// We DO use the result's output_tokens to update lastUsage.OutputTokens
	// because output is additive (each sub-call's tokens are real new
	// tokens, never recycled) and the per-assistant-event output_tokens in
	// stream-json is a placeholder (typically 1). The result is the only
	// authoritative source of total tokens generated for this turn.
	var inputTokens, outputTokens, cacheCreationTokens, cacheReadTokens int
	if usage, ok := raw["usage"].(map[string]any); ok {
		inputTokens, outputTokens, cacheCreationTokens, cacheReadTokens = parseClaudeUsage(usage)
	}
	if outputTokens > 0 {
		cs.usageMu.Lock()
		if cs.lastUsage != nil {
			cs.lastUsage.OutputTokens = outputTokens
			cs.lastUsage.TotalTokens = cs.lastUsage.UsedTokens + outputTokens
		}
		cs.usageMu.Unlock()
	}
	if w := resultContextWindow(raw); w > 0 {
		cs.usageMu.Lock()
		cs.reportedWindow = w
		if cs.lastUsage != nil {
			cs.lastUsage.ContextWindow = w
		}
		cs.usageMu.Unlock()
	}

	var meta map[string]any
	if isCompaction {
		meta = map[string]any{core.MetaContextCompacted: true}
	} else {
		meta = quotaMeta
		if total, ok := raw["total_cost_usd"].(float64); ok {
			cs.usageMu.Lock()
			turn := total - cs.lastCostUSD
			if turn < 0 {
				turn = total // a new CLI process starts its total again
			}
			cs.lastCostUSD = total
			cs.usageMu.Unlock()
			if meta == nil {
				meta = map[string]any{}
			}
			meta[core.MetaTurnCostUSD] = turn
		}
		if isError, _ := raw["is_error"].(bool); isError {
			if meta == nil {
				meta = map[string]any{}
			}
			meta[core.MetaResultIsError] = true // #618 K4 S1
		}
		if stopBlocked {
			if meta == nil {
				meta = map[string]any{}
			}
			meta[core.MetaStopBlockedReply] = true // #1051
		}
	}
	evt := core.Event{
		Type:                     core.EventResult,
		Content:                  content,
		SessionID:                cs.CurrentSessionID(),
		Done:                     !isCompaction,
		Metadata:                 meta,
		UsageKnown:               raw["usage"] != nil,
		InputTokens:              inputTokens,
		OutputTokens:             outputTokens,
		CacheCreationInputTokens: cacheCreationTokens,
		CacheReadInputTokens:     cacheReadTokens,
	}
	select {
	case cs.events <- evt:
	case <-cs.ctx.Done():
		return
	}
}

func (cs *claudeSession) handleControlRequest(raw map[string]any) {
	requestID, _ := raw["request_id"].(string)
	request, _ := raw["request"].(map[string]any)
	if request == nil {
		return
	}
	subtype, _ := request["subtype"].(string)
	if subtype != "can_use_tool" {
		slog.Debug("claudeSession: unknown control request subtype", "subtype", subtype)
		return
	}

	toolName, _ := request["tool_name"].(string)
	input, _ := request["input"].(map[string]any)

	if cs.workerTools != nil {
		// The CLI handles edits within its working directory. Never approve
		// requests that exceeded the isolated worker's original permissions.
		_ = cs.RespondPermission(requestID, core.PermissionResult{Behavior: "deny", Message: "outside confirmed worker scope"})
		return
	}
	if cs.autoApprove.Load() {
		slog.Debug("claudeSession: auto-approving", "request_id", requestID, "tool", toolName)
		_ = cs.RespondPermission(requestID, core.PermissionResult{
			Behavior:     "allow",
			UpdatedInput: input,
		})
		return
	}
	if cs.dontAsk.Load() {
		slog.Debug("claudeSession: auto-denying", "request_id", requestID, "tool", toolName)
		_ = cs.RespondPermission(requestID, core.PermissionResult{
			Behavior: "deny",
			Message:  "Permission mode is set to dontAsk.",
		})
		return
	}
	if cs.acceptEditsOnly.Load() && isClaudeEditTool(toolName) {
		slog.Debug("claudeSession: auto-approving edit tool", "request_id", requestID, "tool", toolName)
		_ = cs.RespondPermission(requestID, core.PermissionResult{
			Behavior:     "allow",
			UpdatedInput: input,
		})
		return
	}

	// Check Claude Code's PermissionRequest hooks before forwarding to platform.
	hctx := hookContext{
		sessionID:      cs.CurrentSessionID(),
		toolName:       toolName,
		toolInput:      input,
		cwd:            cs.workDir,
		permissionMode: cs.permissionModeValue(),
		transcriptPath: cs.transcriptPath(),
	}
	if decision, ok := cs.ccHooks.tryHook(cs.ctx, hctx); ok {
		slog.Info("claudeSession: hook decided",
			"request_id", requestID, "tool", toolName, "behavior", decision.Behavior)
		result := core.PermissionResult{
			Behavior:     decision.Behavior,
			UpdatedInput: input,
		}
		if decision.Behavior == "deny" && decision.Message != "" {
			result.Message = decision.Message
		}
		_ = cs.RespondPermission(requestID, result)
		return
	}

	slog.Info("claudeSession: permission request", "request_id", requestID, "tool", toolName)
	evt := core.Event{
		Type:         core.EventPermissionRequest,
		RequestID:    requestID,
		ToolName:     toolName,
		ToolInput:    summarizeInput(toolName, input),
		ToolInputRaw: input,
	}

	if toolName == "AskUserQuestion" {
		evt.Questions = parseUserQuestions(input)
	}

	select {
	case cs.events <- evt:
	case <-cs.ctx.Done():
		return
	}
}

// Send writes a user message (with optional images and files) to the Claude process stdin.
// Images are sent as base64 in the multimodal content array.
// Files are saved to local temp files and referenced in the text prompt
// so Claude Code can read them with its built-in tools.
func (cs *claudeSession) Send(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	if !cs.alive.Load() {
		return fmt.Errorf("session process is not running")
	}
	cs.takeAPIErrorFallback()    // new turn: a stale fallback must not end it
	cs.interrupting.Store(false) // an interrupt sent while idle must not end this turn

	if len(images) == 0 && len(files) == 0 {
		return cs.writeUserInput(map[string]any{
			"type":    "user",
			"message": map[string]any{"role": "user", "content": prompt},
		})
	}

	attachDir := filepath.Join(cs.workDir, ".cc-connect", "attachments")
	if err := os.MkdirAll(attachDir, 0o755); err != nil {
		slog.Warn("claudeSession: mkdir attachments failed", "error", err, "path", attachDir)
	}

	var parts []map[string]any
	var savedPaths []string

	// Save and encode images
	for i, img := range images {
		ext := extFromMime(img.MimeType)
		fname := fmt.Sprintf("img_%d_%d%s", time.Now().UnixMilli(), i, ext)
		fpath := filepath.Join(attachDir, fname)
		// A failed local save only loses the archive copy; the model still gets the base64 image.
		if err := os.WriteFile(fpath, img.Data, 0o644); err != nil {
			slog.Error("claudeSession: save image failed", "error", err)
		} else {
			savedPaths = append(savedPaths, fpath)
			slog.Debug("claudeSession: image saved", "path", fpath, "size", len(img.Data))
		}

		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		parts = append(parts, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mimeType,
				"data":       base64.StdEncoding.EncodeToString(img.Data),
			},
		})
	}

	core.ArchiveAttachments(savedPaths) // maomao fork: straight to the NAS media library

	// Save files to disk so Claude Code can read them
	filePaths := core.SaveFilesToDisk(cs.workDir, messageID, files)

	// Build text part: user prompt + file path references
	textPart := prompt
	if textPart == "" && len(filePaths) > 0 {
		textPart = "Please analyze the attached file(s)."
	} else if textPart == "" {
		textPart = "Please analyze the attached image(s)."
	}
	if len(savedPaths) > 0 {
		textPart += "\n\n(Images also saved locally: " + strings.Join(savedPaths, ", ") + ")"
	}
	if len(filePaths) > 0 {
		textPart += "\n\n(Files saved locally, please read them: " + strings.Join(filePaths, ", ") + ")"
	}
	parts = append(parts, map[string]any{"type": "text", "text": textPart})

	return cs.writeUserInput(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": parts},
	})
}

// writeUserInput writes a user message and counts it as queued until the CLI takes it.
// Counted first: the CLI may echo it before writeJSON returns.
func (cs *claudeSession) writeUserInput(msg map[string]any) error {
	cs.inputs.wrote()
	if err := cs.writeJSON(msg); err != nil {
		cs.inputs.unwrote()
		return err
	}
	return nil
}

func extFromMime(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

// RespondPermission writes a control_response to the Claude process stdin.
func (cs *claudeSession) RespondPermission(requestID string, result core.PermissionResult) error {
	if !cs.alive.Load() {
		return fmt.Errorf("session process is not running")
	}

	var permResponse map[string]any
	if result.Behavior == "allow" {
		updatedInput := result.UpdatedInput
		if updatedInput == nil {
			updatedInput = make(map[string]any)
		}
		permResponse = map[string]any{
			"behavior":     "allow",
			"updatedInput": updatedInput,
		}
	} else {
		msg := result.Message
		if msg == "" {
			msg = "The user denied this tool use. Stop and wait for the user's instructions."
		}
		permResponse = map[string]any{
			"behavior": "deny",
			"message":  msg,
		}
	}

	controlResponse := map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   permResponse,
		},
	}

	slog.Debug("claudeSession: permission response", "request_id", requestID, "behavior", result.Behavior)
	return cs.writeJSON(controlResponse)
}

var _ core.AgentSessionCanceller = (*claudeSession)(nil)

// CancelTurn (maomao fork, user 10-23「取消后不报错」) interrupts the running turn
// with an interrupt control_request and keeps the CLI process and session, so
// the next Send continues the same conversation. The CLI ends the interrupted
// turn with an error_during_execution result, which handleResult turns into one
// EventError (core only logs it).
func (cs *claudeSession) CancelTurn() error {
	if !cs.alive.Load() {
		return fmt.Errorf("session process is not running")
	}
	cs.interrupting.Store(true)
	id := fmt.Sprintf("cc-interrupt-%d-%d", time.Now().UnixNano(), cs.interruptSeq.Add(1))
	if err := cs.writeJSON(map[string]any{
		"type":       "control_request",
		"request_id": id,
		"request":    map[string]any{"subtype": "interrupt"},
	}); err != nil {
		cs.interrupting.Store(false)
		return fmt.Errorf("claude interrupt: %w", err)
	}
	slog.Info("claudeSession: turn interrupt sent", "session_id", cs.CurrentSessionID(), "request_id", id)
	return nil
}

func (cs *claudeSession) writeJSON(v any) error {
	cs.stdinMu.Lock()
	defer cs.stdinMu.Unlock()

	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	if _, err := cs.stdin.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write stdin: %w", err)
	}
	return nil
}

func isClaudeEditTool(toolName string) bool {
	switch toolName {
	case "Edit", "Write", "NotebookEdit", "MultiEdit":
		return true
	default:
		return false
	}
}

func (cs *claudeSession) setPermissionMode(mode string) {
	cs.permissionMode.Store(mode)
	cs.autoApprove.Store(mode == "bypassPermissions")
	cs.acceptEditsOnly.Store(mode == "acceptEdits")
	cs.dontAsk.Store(mode == "dontAsk")
}

func (cs *claudeSession) SetLiveMode(mode string) bool {
	current, _ := cs.permissionMode.Load().(string)
	if mode == "auto" || mode == "plan" || current == "auto" || current == "plan" {
		return false
	}
	cs.setPermissionMode(mode)
	return true
}

func (cs *claudeSession) Events() <-chan core.Event {
	return cs.events
}

func (cs *claudeSession) CurrentSessionID() string {
	v, _ := cs.sessionID.Load().(string)
	return v
}

func (cs *claudeSession) permissionModeValue() string {
	v, _ := cs.permissionMode.Load().(string)
	return v
}

// transcriptPath returns the path to the Claude Code JSONL transcript
// for the current session, or "" if it cannot be determined.
func (cs *claudeSession) transcriptPath() string {
	sessionID := cs.CurrentSessionID()
	if sessionID == "" || cs.workDir == "" {
		return ""
	}
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	absWorkDir, err := filepath.Abs(cs.workDir)
	if err != nil {
		return ""
	}
	projectDir := findProjectDir(homeDir, absWorkDir)
	if projectDir == "" {
		return ""
	}
	return filepath.Join(projectDir, sessionID+".jsonl")
}

// GetModel returns the model id reported by the CLI's init event (e.g.
// "claude-opus-4-7[1m]"). Returns "" until the init event has been seen.
func (cs *claudeSession) GetModel() string {
	if v, ok := cs.activeModel.Load().(string); ok {
		return v
	}
	return ""
}

// GetWorkDir returns the working directory this session was started in.
func (cs *claudeSession) GetWorkDir() string {
	return cs.workDir
}

// GetContextUsage returns a snapshot of the most recent per-turn context
// usage, or nil if no result event has been observed yet.
func (cs *claudeSession) GetContextUsage() *core.ContextUsage {
	cs.usageMu.Lock()
	defer cs.usageMu.Unlock()
	if cs.lastUsage == nil {
		return nil
	}
	clone := *cs.lastUsage
	return &clone
}

// ReportedContextWindow is the window the CLI reported in its last result event
// (core.ContextWindowReporter); 0 before one is seen.
func (cs *claudeSession) ReportedContextWindow() int {
	cs.usageMu.Lock()
	defer cs.usageMu.Unlock()
	return cs.reportedWindow
}

func (cs *claudeSession) Alive() bool {
	return cs.alive.Load()
}

func (cs *claudeSession) Close() error {
	// Isolated Next steps have neither a resume file nor a stop hook to
	// flush. Waiting on EOF lets a superseded author keep spending and writing.
	return cs.stop(cs.workerTools == nil)
}

var _ core.AgentSessionRestartCloser = (*claudeSession)(nil)

// CloseForRestart implements core.AgentSessionRestartCloser (maomao fork
// #1773). While a background task runs the CLI does not exit on stdin close,
// it waits for the task: Close would spend the whole graceful timeout and end
// in SIGTERM anyway, so the wait is skipped. Without one it is Close.
func (cs *claudeSession) CloseForRestart() error {
	return cs.stop(cs.bgTasks.Load() == 0)
}

// stop ends the process: stdin close, then (waitForExit) the graceful wait for
// it to leave on its own, then SIGTERM, then SIGKILL.
func (cs *claudeSession) stop(waitForExit bool) error {
	// Best-effort cleanup of the --append-system-prompt-file temp file on
	// every exit path. The file is small (~9KB) and OS temp cleanup also
	// eventually claims it, but explicit removal keeps workdirs tidy.
	defer func() {
		if cs.promptFilePath != "" {
			_ = os.Remove(cs.promptFilePath)
		}
	}()

	// Phase 1: Close stdin to signal EOF. Claude Code exits cleanly on
	// stdin close, running Stop hooks (e.g. claude-mem session summary).
	cs.stdinMu.Lock()
	if err := cs.stdin.Close(); err != nil {
		slog.Warn("claudeSession: close stdin", "error", err)
	}
	cs.stdinMu.Unlock()

	if waitForExit {
		graceful := cs.gracefulStopTimeout
		if graceful <= 0 {
			graceful = 8 * time.Second // legacy fallback
		}

		select {
		case <-cs.done:
			slog.Info("claudeSession: exited cleanly after stdin close")
			return nil
		case <-time.After(graceful):
			slog.Warn("claudeSession: graceful stop timed out, sending SIGTERM",
				"timeout", graceful)
		}
	} else {
		slog.Info("claudeSession: background tasks still running, it does not exit on stdin close; sending SIGTERM")
	}

	// Phase 2: SIGTERM the whole process group — gives the process and its
	// descendants (e.g. MCP server bridges) a second chance to run cleanup
	// handlers that respond to signals but not stdin EOF.
	if err := signalProcessGroup(cs.cmd, syscall.SIGTERM); err != nil {
		slog.Warn("claudeSession: signal SIGTERM", "error", err)
	}

	select {
	case <-cs.done:
		slog.Info("claudeSession: exited after SIGTERM")
		return nil
	case <-time.After(5 * time.Second):
		slog.Warn("claudeSession: SIGTERM timed out, sending SIGKILL")
	}

	// Phase 3: SIGKILL the whole process group — last resort. Using a
	// group-wide kill ensures grandchildren (Claude Code's MCP servers
	// such as the Telegram bridge) are reaped along with the direct child;
	// otherwise they can survive as orphans and spin at 100% CPU.
	cs.cancel()
	if err := forceKillCmd(cs.cmd); err != nil {
		slog.Warn("claudeSession: force kill", "error", err)
	}
	<-cs.done
	return nil
}

var _ core.AgentSessionForceKiller = (*claudeSession)(nil)

// ForceKill SIGKILLs the session's whole process group right away (maomao
// fork #618 K3). Engine.Stop calls it when Close runs past the shutdown
// budget, so claude and its MCP children never outlive the bridge.
func (cs *claudeSession) ForceKill() error {
	cs.cancel()
	return forceKillCmd(cs.cmd)
}

// shellJoinArgs joins args into a single string, quoting any arg that
// contains whitespace so that a shell-style splitter (like my_cli's
// splitCommandLine) preserves each arg as one token.
//
// Uses single quotes because some splitters (e.g. my_cli) don't support
// backslash escapes inside double quotes. For values containing single
// quotes, we close the single-quoted segment, add an escaped single
// quote, and reopen: 'it'\”s' → it's
func shellJoinArgs(args []string) string {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		if !strings.ContainsAny(a, " \t\n\r'\"\\") {
			b.WriteString(a)
			continue
		}
		b.WriteByte('\'')
		for _, c := range a {
			if c == '\'' {
				b.WriteString("'\\''")
			} else {
				b.WriteRune(c)
			}
		}
		b.WriteByte('\'')
	}
	return b.String()
}

// claudeContextWindow returns the context window size (tokens) that best
// matches the given Claude model id. Used as a fallback when the stream-json
// result event does not carry a modelUsage map. The "[1m]" suffix
// (case-insensitive) signals the 1M-context variants; everything else
// defaults to the standard 200k window.
func claudeContextWindow(model string) int {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return 200_000
	}
	if strings.Contains(lower, "[1m]") {
		return 1_000_000
	}
	return 200_000
}

// resultContextWindow reads the largest modelUsage[*].contextWindow of a result event: the
// window the CLI compacts against. The model name does not tell it (claude-opus-5-5 reports
// 1000000 without "[1m]"; an unrecognised model reports the 200000 the CLI assumes).
func resultContextWindow(raw map[string]any) int {
	mu, _ := raw["modelUsage"].(map[string]any)
	best := 0
	for _, v := range mu {
		m, _ := v.(map[string]any)
		if f, ok := m["contextWindow"].(float64); ok && int(f) > best {
			best = int(f)
		}
	}
	return best
}

// filterEnv returns a copy of env with entries matching the given key removed.
func filterEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return out
}

// ProcessID is the CLI's pid (core.AgentProcessInfo, #618 K1 turn journal).
func (cs *claudeSession) ProcessID() int {
	if cs.cmd == nil || cs.cmd.Process == nil {
		return 0
	}
	return cs.cmd.Process.Pid
}

// ProcessGroupID is the CLI's process group id (0 when unknown).
func (cs *claudeSession) ProcessGroupID() int { return processGroupOf(cs.ProcessID()) }

// APIRetryAttempt implements core.APIRetryReporter (#2042): which retry of the
// current API request the CLI is on, 0 when it is not retrying.
func (cs *claudeSession) APIRetryAttempt() int { return int(cs.apiRetry.Load()) }
