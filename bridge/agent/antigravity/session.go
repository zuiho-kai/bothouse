package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/core"
)

// antigravitySession manages multi-turn conversations with the Antigravity CLI (agy).
type antigravitySession struct {
	cmd              string
	extraArgs        []string // extra args from cmd, prepended before agy args
	workDir          string
	model            string
	mode             string
	timeout          time.Duration
	extraEnv         []string
	events           chan core.Event
	closeOnce        sync.Once
	chatID           atomic.Value // stores string
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	alive            atomic.Bool
	permissionBridge *agyPermissionBridge
	cachedUsage      func() *core.UsageReport // account quota view from the Agent (maomao fork)
	inbox            *antigravityhook.Inbox   // mid-turn input (#1317, midturn.go); nil = off

	undeliveredMu      sync.Mutex
	undeliveredMidTurn []string

	// maomao fork: the agy process of the running turn, so CancelTurn can stop
	// just that turn (one process per turn) and keep the conversation.
	runMu sync.Mutex
	run   *agyRun
}

// agyRun is one launched agy process of a turn.
type agyRun struct {
	cancel    context.CancelFunc
	cancelled atomic.Bool // CancelTurn stopped it
}

var _ core.AgentSessionCanceller = (*antigravitySession)(nil)

// CancelTurn stops the running turn's agy process and keeps the session: the
// conversation id stays, so the next Send resumes it with --conversation. The
// cancelled turn ends with one EventError (logged by core, not sent: the engine
// marks the turn cancelled first). No-op when no turn is running.
func (as *antigravitySession) CancelTurn() error {
	as.runMu.Lock()
	r := as.run
	as.runMu.Unlock()
	if r == nil {
		return nil
	}
	r.cancelled.Store(true)
	r.cancel()
	slog.Info("antigravitySession: turn cancelled, conversation kept", "session_id", as.CurrentSessionID())
	return nil
}

func newAntigravitySession(ctx context.Context, cmd string, extraArgs []string, workDir, model, mode, resumeID string, extraEnv []string, timeout time.Duration) (*antigravitySession, error) {
	sessionCtx, cancel := context.WithCancel(ctx)

	as := &antigravitySession{
		cmd:       cmd,
		extraArgs: extraArgs,
		workDir:   workDir,
		model:     model,
		mode:      mode,
		timeout:   timeout,
		extraEnv:  extraEnv,
		events:    make(chan core.Event, 64),
		ctx:       sessionCtx,
		cancel:    cancel,
	}
	as.alive.Store(true)

	if mode == "default" {
		bridge, err := newAgyPermissionBridge(sessionCtx, as.events)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("antigravity: initialize permission bridge: %w", err)
		}
		as.permissionBridge = bridge
	}

	if resumeID != "" && resumeID != core.ContinueSession {
		as.chatID.Store(resumeID)
	}

	return as, nil
}

func (as *antigravitySession) Send(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	if !as.alive.Load() {
		return fmt.Errorf("session is closed")
	}

	fullPrompt, saved, tempFiles := as.attachRefs(prompt, images, files)
	core.ArchiveAttachments(append([]string(nil), saved...)) // maomao fork: NAS media library
	return as.launch(agyTurn{fullPrompt: fullPrompt, tempFiles: tempFiles})
}

// agyTurn is one user turn, kept so the turn can be launched a second time.
type agyTurn struct {
	fullPrompt string   // prompt with attachment references, as first sent
	tempFiles  []string // fallback os.TempDir() attachments; removed when the turn is over, not per process
	retried    bool     // this launch is the one auth retry
	// continueConv: the failed launch got agy's "init", so the conversation
	// holds this turn's message and the retry asks agy to go on with it.
	continueConv bool
}

// agyAuthRetryPrompt continues a turn that agy dropped because its login
// token expired mid-turn (agy 1.4.0 does not refresh it in a running process,
// google-antigravity/antigravity-cli#1091; a new process does).
const agyAuthRetryPrompt = "上一步因为登录令牌过期被中断了（不是你的问题），请接着把刚才没做完的事做完。"

// isAgyAuthExpired reports whether agy's stderr names an expired login token:
// a line `AGY_ERROR: {..., "status":"UNAUTHENTICATED", "error_code":401, ...}`
// (cc-connect.log 2026-10-18 16:00).
func isAgyAuthExpired(stderr string) bool {
	for _, line := range strings.Split(stderr, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "AGY_ERROR:")
		if !ok {
			continue
		}
		var e struct {
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(rest)), &e) == nil && e.Status == "UNAUTHENTICATED" {
			return true
		}
	}
	return false
}

// agyStatusError is readLoop's message for a result with a non-SUCCESS status.
func agyStatusError(status string) string {
	return "agy turn ended with status " + status
}

// launch starts one agy process for the turn and hands it to readLoop, which
// finishes the turn (or launches the retry). On error nothing was started.
func (as *antigravitySession) launch(t agyTurn) error {
	chatID := as.CurrentSessionID()
	isResume := chatID != ""
	prompt := t.fullPrompt
	if t.retried && t.continueConv && isResume {
		// The conversation already holds the user's message and whatever
		// agy did before the 401, so ask it to go on instead of sending the
		// message a second time. If the failed process never reported
		// "init", agy did not take the turn in, so the original prompt is
		// resent (its attachments are still on disk), into the same
		// conversation when there is one.
		prompt = agyAuthRetryPrompt
	}

	agyConfigDir := ""
	if as.permissionBridge != nil {
		agyConfigDir = as.permissionBridge.AgyConfigDir()
	}
	args := as.buildAntigravityArgs(chatID, isResume, as.mode, agyConfigDir, prompt)

	var ctx context.Context
	var cancel context.CancelFunc
	if as.timeout > 0 {
		ctx, cancel = context.WithTimeout(as.ctx, as.timeout)
	} else {
		ctx, cancel = context.WithCancel(as.ctx)
	}

	started := false
	defer func() {
		if !started {
			cancel()
		}
	}()

	as.openInbox()
	slog.Debug("antigravitySession: launching", "resume", isResume, "retry", t.retried, "args", core.RedactArgs(args))
	cmd := exec.CommandContext(ctx, as.cmd, args...)
	cmd.WaitDelay = 1 * time.Second
	cmd.Dir = as.workDir
	env := os.Environ()
	if len(as.extraEnv) > 0 {
		env = core.MergeEnv(env, as.extraEnv)
	}
	if as.permissionBridge != nil {
		env = core.MergeEnv(env, as.permissionBridge.Env())
	}
	cmd.Env = env

	// Keep stdin disconnected: agy --print consumes piped stdin to EOF before
	// processing the prompt, so an open pipe would deadlock the turn.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("antigravitySession: stdout pipe: %w", err)
	}

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("antigravitySession: start: %w", err)
	}

	started = true
	run := &agyRun{cancel: cancel}
	as.runMu.Lock()
	as.run = run
	as.runMu.Unlock()
	as.wg.Add(1)
	go func() {
		defer cancel()
		as.readLoop(ctx, cmd, stdout, &stderrBuf, t, run)
	}()

	return nil
}

func (as *antigravitySession) buildAntigravityArgs(chatID string, isResume bool, mode, agyConfigDir, fullPrompt string) []string {
	// Prepend extra args from cmd so wrappers like "timeout 3600 agy" work.
	// Keep "-p <prompt>" at the very end because agy consumes the immediate next arg.
	args := append([]string{}, as.extraArgs...)
	if agyConfigDir != "" {
		// Antigravity currently names this compatibility flag --gemini_dir.
		args = append(args, "--gemini_dir="+agyConfigDir, "--print-timeout=24h")
	}
	if isResume {
		args = append(args, "--conversation", chatID)
	}
	// stream-json carries the conversation id agy assigned to this very
	// process, so a new session learns its id without scanning shared state.
	args = append(args, "--output-format", "stream-json")
	switch mode {
	case "yolo":
		args = append(args, "--dangerously-skip-permissions")
	case "plan":
		args = append(args, "--sandbox")
	}
	// agy now accepts --model (e.g. gemini-4-argon-medium); without it the
	// configured model, /model and model tiers were silently ignored. A cmd
	// that already carries --model (e.g. "agy --model x") keeps its own.
	if m := strings.TrimSpace(as.model); m != "" && !hasModelFlag(as.extraArgs) {
		args = append(args, "--model", m)
	}
	args = append(args, "-p", fullPrompt)
	return args
}

// hasModelFlag reports whether the cmd's extra args already pick a model.
// It accepts the same forms as modelFromArgs.
func hasModelFlag(args []string) bool {
	for _, a := range args {
		if a == "--model" || a == "-m" || strings.HasPrefix(a, "--model=") || strings.HasPrefix(a, "-m=") {
			return true
		}
	}
	return false
}

func (as *antigravitySession) readLoop(ctx context.Context, cmd *exec.Cmd, stdout io.ReadCloser, stderrBuf *bytes.Buffer, t agyTurn, run *agyRun) {
	// Runs last, so a retry launched below is counted before this one is done.
	defer as.wg.Done()
	resultErr := ""
	sawInit := false            // this process reported "init"
	replied := false            // the turn already streamed reply text
	readFailed := false         // a read error was already reported to core
	last, lastDone := "", false // the reply text after the turn's last tool step (#1270, MetaLastReply)
	defer func() {
		err := cmd.Wait()
		failed := false // the turn ended with EventError
		as.runMu.Lock()
		if as.run == run {
			as.run = nil
		}
		as.runMu.Unlock()

		if run.cancelled.Load() {
			// CancelTurn killed this process: end the turn with one EventError and no
			// "⚠️ signal: killed" under a partial reply, no retry (user 10-23「取消后不报错」).
			slog.Info("antigravitySession: cancelled turn ended", "error", err, "session_id", as.CurrentSessionID())
			for _, f := range t.tempFiles {
				_ = os.Remove(f)
			}
			select {
			case as.events <- core.Event{Type: core.EventError, Error: fmt.Errorf("antigravity: turn cancelled")}:
			case <-as.ctx.Done():
			}
			return
		}

		if err != nil || resultErr != "" {
			// A failed result names the status; stderr says why.
			stderr := strings.TrimSpace(stderrBuf.String())
			msg := stderr
			if resultErr != "" && msg != "" {
				msg = resultErr + ": " + msg
			} else if resultErr != "" {
				msg = resultErr
			}
			if msg == "" && err != nil {
				// A failed process must reach core as an error even when
				// agy wrote nothing to stderr (exit status alone).
				msg = fmt.Sprintf("antigravity process: %v", err)
			}
			switch {
			case msg == "":
			case resultErr == agyStatusError("ERROR") && replied && err == nil && stderr == "":
				// agy keeps the last failed step of a conversation and
				// reports status ERROR (exit 0, nothing on stderr) on every
				// later turn of it, though the turn itself succeeded:
				// cc-connect.log 2026-10-17 17:30-19:09, result lines carry
				// the earlier 401 with a cumulative duration_seconds, and
				// the agy cli log shows only "step 211 ... CANCELED" again.
				slog.Warn("antigravitySession: ignoring stale failed status after a reply", "status", resultErr)
			case !replied && !t.retried && !readFailed && ctx.Err() == nil && as.ctx.Err() == nil && isAgyAuthExpired(stderr):
				// The login token expired mid-turn; a new agy process
				// refreshes it. Retry once in place of the error and leave
				// the attachments and the turn's EventResult to the retry.
				slog.Warn("antigravitySession: login token expired mid-turn, retrying once", "error", err, "stderr", msg, "session_id", as.CurrentSessionID())
				next := t
				next.retried = true
				next.continueConv = sawInit
				lerr := as.launch(next)
				if lerr == nil {
					return
				}
				msg += "\n(retry failed to start: " + lerr.Error() + ")"
				fallthrough
			default:
				slog.Error("antigravitySession: process failed", "error", err, "stderr", msg, "retried", t.retried)
				// core drops a turn's text on EventError, so once agy has
				// written the reply, deliver it and put the error under it.
				ev := core.Event{Type: core.EventError, Error: fmt.Errorf("%s", msg)}
				if replied {
					ev = core.Event{Type: core.EventText, Content: "\n\n⚠️ " + msg}
				}
				select {
				case as.events <- ev:
				case <-as.ctx.Done():
				}
				failed = ev.Type == core.EventError
			}
		}

		for _, f := range t.tempFiles {
			_ = os.Remove(f)
		}
		if failed {
			// A failed turn ends on its EventError; a success result after it
			// could complete the next turn (conest #14, GO_TEST_BASELINE.md).
			return
		}

		// Finalize turn.
		sid := as.CurrentSessionID()
		select {
		case as.events <- agyResult(sid, last):
		case <-as.ctx.Done():
		}
	}()

	go func() {
		<-ctx.Done()
		_ = stdout.Close()
	}()

	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if !sawInit {
				// parseStreamLine passes "init" on only for a new id, so
				// look at the event name here; "init" is the first line.
				var head struct {
					Event string `json:"event"`
				}
				sawInit = json.Unmarshal(bytes.TrimSpace(line), &head) == nil && head.Event == "init"
			}
			ev, ok := as.parseStreamLine(line)
			if ok && ev.Type == core.EventError {
				resultErr = ev.Error.Error()
				slog.Warn("antigravitySession: failed result", "line", string(bytes.TrimSpace(line)))
			} else if ok {
				if ev.Content != "" {
					replied = true
				}
				switch {
				case ev.Type == core.EventToolUse:
					lastDone = true
				case ev.Type == core.EventText && ev.Content != "":
					if lastDone {
						last, lastDone = "", false
					}
					last += ev.Content
				}
				select {
				case as.events <- ev:
				case <-as.ctx.Done():
					return
				}
			}
		}
		if err != nil {
			if err != io.EOF && !strings.Contains(err.Error(), "file already closed") {
				slog.Error("antigravitySession: read error", "error", err)
				readFailed = true
				select {
				case as.events <- core.Event{Type: core.EventError, Error: fmt.Errorf("read stdout: %w", err)}:
				case <-as.ctx.Done():
				}
			}
			return
		}
	}
}

// agyStreamLine is one line of agy --output-format stream-json (agy 1.3.5,
// checked again on 1.4.0): "init" first, then "step_update" per step, then
// "result". A tool step comes twice with the same step_index: "ACTIVE" with
// its parameters, then "DONE" with its output as well.
type agyStreamLine struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	StepUpdate     *struct {
		StepType  string `json:"step_type"`
		State     string `json:"state"`
		TextDelta string `json:"text_delta"`
		ToolName  string `json:"tool_name"`
		ToolInfo  *struct {
			Parameters json.RawMessage `json:"parameters"`
		} `json:"tool_info"`
	} `json:"step_update"`
	Result *struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
	} `json:"result"`
}

// agyResult ends a turn; last (the reply after its last tool step) goes in MetaLastReply so the
// workspace [report] check does not read the whole turn joined (#1270).
func agyResult(sid, last string) core.Event {
	ev := core.Event{Type: core.EventResult, SessionID: sid, Done: true}
	if strings.TrimSpace(last) != "" {
		ev.Metadata = map[string]any{core.MetaLastReply: last}
	}
	return ev
}

// parseStreamLine turns one stdout line into the event core sees. Reply text
// is what text mode prints: every agent_response delta. Each tool step is
// passed on once, when it starts, as EventToolUse; besides showing progress
// this keeps core's idle timer from killing a turn that runs tools for longer
// than idle_timeout_mins without writing text. A line not starting
// with "{" is passed on as text; a "{" line that does not parse (the last,
// cut-off line of a killed process) is dropped. A failed result comes back
// as EventError for readLoop to report after the process exits.
func (as *antigravitySession) parseStreamLine(line []byte) (core.Event, bool) {
	trimmed := bytes.TrimSpace(line)
	if !bytes.HasPrefix(trimmed, []byte("{")) {
		return core.Event{Type: core.EventText, Content: string(line)}, true
	}
	var l agyStreamLine
	if err := json.Unmarshal(trimmed, &l); err != nil {
		slog.Warn("antigravitySession: dropping unparsable stream-json line", "error", err, "bytes", len(trimmed))
		return core.Event{}, false
	}
	switch l.Event {
	case "init":
		// agy starts a new conversation when --conversation names one it
		// does not have, so always adopt the id it reports.
		if id := l.ConversationID; id != "" && id != as.CurrentSessionID() {
			as.chatID.Store(id)
			slog.Debug("antigravitySession: conversation id", "session_id", id)
			return core.Event{Type: core.EventText, SessionID: id}, true
		}
	case "step_update":
		u := l.StepUpdate
		if u == nil {
			break
		}
		if u.StepType == "agent_response" && u.TextDelta != "" {
			return core.Event{Type: core.EventText, Content: u.TextDelta}, true
		}
		// The DONE line repeats the step; reporting it too would show the
		// tool twice.
		if u.StepType == "tool" && u.State == "ACTIVE" {
			input := ""
			if u.ToolInfo != nil && len(u.ToolInfo.Parameters) > 0 {
				input = string(u.ToolInfo.Parameters)
			}
			return core.Event{Type: core.EventToolUse, ToolName: u.ToolName, ToolInput: input}, true
		}
	case "result":
		if r := l.Result; r != nil && r.Status != "" && r.Status != "SUCCESS" {
			return core.Event{Type: core.EventError, Error: fmt.Errorf("%s", agyStatusError(r.Status))}, true
		}
	}
	return core.Event{}, false
}

func (as *antigravitySession) RespondPermission(requestID string, result core.PermissionResult) error {
	if !as.alive.Load() {
		return fmt.Errorf("session is closed")
	}
	if as.permissionBridge == nil {
		return fmt.Errorf("antigravity: permission responses are only available in default mode")
	}
	return as.permissionBridge.RespondPermission(requestID, result)
}

func (as *antigravitySession) Events() <-chan core.Event {
	return as.events
}

func (as *antigravitySession) CurrentSessionID() string {
	v, _ := as.chatID.Load().(string)
	return v
}

func (as *antigravitySession) Alive() bool {
	return as.alive.Load()
}

func (as *antigravitySession) Close() error {
	as.alive.Store(false)
	as.cancel()
	if as.inbox != nil {
		ids, count, err := as.inbox.CloseAndDrain()
		if err != nil {
			slog.Warn("antigravity: drain mid-turn inbox on close", "error", err)
		}
		if count > 0 {
			slog.Warn("antigravity: session closed with undelivered mid-turn messages", "count", count)
		}
		if len(ids) > 0 {
			as.undeliveredMu.Lock()
			as.undeliveredMidTurn = append(as.undeliveredMidTurn, ids...)
			as.undeliveredMu.Unlock()
		}
	}
	if as.permissionBridge != nil {
		as.permissionBridge.Close()
	}
	done := make(chan struct{})
	go func() {
		as.wg.Wait()
		as.closeOnce.Do(func() {
			close(as.events)
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		slog.Warn("antigravitySession: close timed out")
	}
	return nil
}

// GetModel reports the model this session's agy runs. Without it a channel override was
// taken for the Agent's default model and its exhaustion charged to the wrong quota group (#2819).
func (as *antigravitySession) GetModel() string { return as.model }

// CachedUsage implements core.CachedUsageReporter (maomao fork). It never
// waits on the network: it returns the Agent's last quota snapshot and lets
// the Agent refresh it in the background.
func (s *antigravitySession) CachedUsage() *core.UsageReport {
	if s.cachedUsage == nil {
		return nil
	}
	return s.cachedUsage()
}

// attachRefs saves images and files into the workspace (falling back to os.TempDir() if
// .cc-connect/attachments cannot be created) and appends their paths to prompt. It returns
// the prompt, all saved paths, and only fallback temp paths to clean up when the turn ends.
func (as *antigravitySession) attachRefs(prompt string, images []core.ImageAttachment, files []core.FileAttachment) (string, []string, []string) {
	// Save images and files into the workspace
	attachDir := filepath.Join(as.workDir, ".cc-connect", "attachments")
	isTempFallback := false
	if (len(images) > 0 || len(files) > 0) && os.MkdirAll(attachDir, 0o755) != nil {
		attachDir = os.TempDir()
		isTempFallback = true
	}

	var imageRefs []string
	for i, img := range images {
		ext := ".png"
		switch img.MimeType {
		case "image/jpeg":
			ext = ".jpg"
		case "image/gif":
			ext = ".gif"
		case "image/webp":
			ext = ".webp"
		}
		fname := fmt.Sprintf("img_%d_%d%s", time.Now().UnixMilli(), i, ext)
		fpath := filepath.Join(attachDir, fname)
		if err := os.WriteFile(fpath, img.Data, 0o600); err == nil {
			imageRefs = append(imageRefs, fpath)
		}
	}

	var fileRefs []string
	for i, f := range files {
		fname := filepath.Base(f.FileName)
		if fname == "" || fname == "." || fname == ".." {
			fname = fmt.Sprintf("file_%d_%d", time.Now().UnixMilli(), i)
		}
		fpath := filepath.Join(attachDir, fname)
		if err := os.WriteFile(fpath, f.Data, 0o600); err == nil {
			fileRefs = append(fileRefs, fpath)
		}
	}

	// Attach image and file references to prompt
	fullPrompt := prompt
	if len(imageRefs) > 0 {
		if fullPrompt == "" {
			fullPrompt = "Please analyze the attached image(s)."
		}
		fullPrompt += "\n\n[Attached images saved at: " + strings.Join(imageRefs, ", ") + "]"
	}
	if len(fileRefs) > 0 {
		if fullPrompt == "" {
			fullPrompt = "Please analyze the attached file(s)."
		}
		fullPrompt += "\n\n[Attached files saved at: " + strings.Join(fileRefs, ", ") + "]"
	}
	saved := append(imageRefs, fileRefs...)
	var tempFiles []string
	if isTempFallback {
		tempFiles = saved
	}
	return fullPrompt, saved, tempFiles
}

// Guidance complements native task validation; it is not a permission rule.
const taskLifecycleInstructions = "[Task lifecycle]\nBefore manage_task actions, check the latest task status. Do not kill a task that is DONE or has already exited. A completed command needs no cleanup kill. If a running task finishes between checking and stopping, report the rejected stop separately and do not retry it."
