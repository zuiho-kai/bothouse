package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type rpcResponseEnvelope struct {
	ID     any             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

type rpcNotificationEnvelope struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type initResponse struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type threadStartResponse struct {
	Cwd             string  `json:"cwd"`
	Model           string  `json:"model"`
	ReasoningEffort *string `json:"reasoningEffort"`
	Thread          struct {
		ID string `json:"id"`
	} `json:"thread"`
}

type threadResumeResponse struct {
	Cwd             string  `json:"cwd"`
	Model           string  `json:"model"`
	ReasoningEffort *string `json:"reasoningEffort"`
	Thread          struct {
		ID string `json:"id"`
	} `json:"thread"`
}

type turnStartResponse struct {
	Turn struct {
		ID string `json:"id"`
	} `json:"turn"`
}

type turnNotification struct {
	ThreadID string `json:"threadId"`
	Turn     struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"turn"`
}

type itemNotification struct {
	ThreadID string         `json:"threadId"`
	TurnID   string         `json:"turnId"`
	Item     map[string]any `json:"item"`
}

// errorNotification is codex's `error` notification: {error: TurnError, willRetry, ...}.
// The top-level Message is kept for older app-server builds.
type errorNotification struct {
	Error *struct {
		Message           string          `json:"message"`
		AdditionalDetails string          `json:"additionalDetails"`
		CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
	WillRetry bool   `json:"willRetry"`
	Message   string `json:"message"`
}

// classify reads codexErrorInfo: a bare name ("unauthorized") or an object with one key whose
// value may carry the upstream status ({"responseStreamDisconnected":{"httpStatusCode":502}}).
// Names it does not know give ("", 0) and the bridge falls back to the message text.
func (n errorNotification) classify() (core.ErrorKind, int) {
	if n.Error == nil || len(n.Error.CodexErrorInfo) == 0 {
		return "", 0
	}
	name, status := "", 0
	var obj map[string]struct {
		HTTPStatusCode int `json:"httpStatusCode"`
	}
	if json.Unmarshal(n.Error.CodexErrorInfo, &name) != nil && json.Unmarshal(n.Error.CodexErrorInfo, &obj) == nil {
		for k, v := range obj {
			name, status = k, v.HTTPStatusCode
		}
	}
	if status != 0 {
		return "", status // the status decides (429 / 5xx / 4xx)
	}
	switch name {
	case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "internalServerError", "serverOverloaded":
		return core.ErrorKindTransient, 0
	case "unauthorized", "badRequest", "contextWindowExceeded", "sandboxError":
		return core.ErrorKindPermanent, 0
	}
	return "", 0
}

// codexQuotaResetRe captures the reset time in codex's usage-limit message.
// Source: app-server `error` notification seen from codex,
// {"error":{"message":"You've hit your usage limit. Try again at 4:13 AM.",
// "codexErrorInfo":"usageLimitExceeded"},"willRetry":false,...}.
var codexQuotaResetRe = regexp.MustCompile(`(?i)\btry again at\s+(.+?)\.?\s*$`)

// quotaExhausted reports whether the error is codex's usage-limit error
// (codexErrorInfo "usageLimitExceeded"), and the reset time its message gives.
func (n errorNotification) quotaExhausted() (reset string, ok bool) {
	if n.Error == nil {
		return "", false
	}
	var info string
	if json.Unmarshal(n.Error.CodexErrorInfo, &info) != nil || info != "usageLimitExceeded" {
		return "", false
	}
	if m := codexQuotaResetRe.FindStringSubmatch(strings.TrimSpace(n.Error.Message)); m != nil {
		reset = m[1]
	}
	return reset, true
}

func (n errorNotification) text() string {
	if n.Error == nil {
		return strings.TrimSpace(n.Message)
	}
	msg := strings.TrimSpace(n.Error.Message)
	if d := strings.TrimSpace(n.Error.AdditionalDetails); d != "" && !strings.Contains(msg, d) {
		msg = strings.TrimSpace(msg + "\n" + d)
	}
	return msg
}

type appServerRateLimitsResponse struct {
	RateLimits          appServerRateLimitSnapshot            `json:"rateLimits"`
	RateLimitsByLimitID map[string]appServerRateLimitSnapshot `json:"rateLimitsByLimitId"`
}

type appServerRateLimitSnapshot struct {
	LimitID   string                    `json:"limitId"`
	LimitName string                    `json:"limitName"`
	PlanType  string                    `json:"planType"`
	Primary   *appServerRateLimitWindow `json:"primary"`
	Secondary *appServerRateLimitWindow `json:"secondary"`
	Credits   *appServerCreditsSnapshot `json:"credits"`
}

type appServerRateLimitWindow struct {
	UsedPercent        int   `json:"usedPercent"`
	WindowDurationMins int   `json:"windowDurationMins"`
	ResetsAt           int64 `json:"resetsAt"`
}

type appServerCreditsSnapshot struct {
	Balance    *string `json:"balance"`
	HasCredits bool    `json:"hasCredits"`
	Unlimited  bool    `json:"unlimited"`
}

type appServerRequestUserInputParams struct {
	ThreadID  string                              `json:"threadId"`
	TurnID    string                              `json:"turnId"`
	ItemID    string                              `json:"itemId"`
	Questions []appServerRequestUserInputQuestion `json:"questions"`
}

type appServerRequestUserInputQuestion struct {
	ID       string                            `json:"id"`
	Header   string                            `json:"header"`
	Question string                            `json:"question"`
	IsOther  bool                              `json:"isOther"`
	IsSecret bool                              `json:"isSecret"`
	Options  []appServerRequestUserInputOption `json:"options"`
}

type appServerRequestUserInputOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type appServerRequestUserInputResponse struct {
	Answers map[string]appServerRequestUserInputAnswer `json:"answers"`
}

type appServerRequestUserInputAnswer struct {
	Answers []string `json:"answers"`
}

type appServerSession struct {
	subTaskTracker
	forkedFrom    string       // set only by a successful thread/fork at startup
	configArgs    []string     // extra `-c` overrides for app-server, e.g. bridge tools (scope.go)
	emitSeq       atomic.Int64 // bumped on every emitted event; the model-retry notice checks it went quiet
	billingMu     sync.Mutex
	billingTotal  *codexTokenUsage
	billingTurn   codexTokenUsage
	billingKnown  bool
	url           string
	workDir       string
	model         string
	effort        string
	mode          string
	baseURL       string
	modelProvider string
	extraEnv      []string
	codexHome     string
	// permissionProfile, when set, is sent as config.default_permissions on
	// thread/start and thread/resume instead of the mode's sandbox, because an
	// explicit sandbox overrides the profile (2026-10-18 test: with
	// sandbox=workspace-write the jingyu profile's denied secrets.env was readable).
	permissionProfile string
	promptPreamble    string
	// baseInstructions replaces codex's built-in base instructions on
	// thread/start and thread/resume; "" keeps the built-in prompt.
	baseInstructions string
	// bin is the codex CLI to start (the adapter's resolved cmd); "" = "codex".
	bin string
	// spawnOpts: run_as_user isolation (#1367).
	spawnOpts core.SpawnOptions

	events chan core.Event

	ctx    context.Context
	cancel context.CancelFunc

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	procMu  sync.Mutex
	writeMu sync.Mutex

	nextID atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan rpcResponseEnvelope

	approvalsMu      sync.Mutex
	pendingApprovals map[string]chan core.PermissionResult

	threadID   atomic.Value
	alive      atomic.Bool
	voiceFresh atomic.Bool // fresh voice thread may not have a rollout until its first turn

	closeOnce sync.Once
	wg        sync.WaitGroup

	stateMu      sync.Mutex
	pendingMsgs  []string
	currentTurn  string
	preambleSent bool
	strict       *appServerStrictTurn // local input turn; never steered into
	// maomao fork: CancelTurn interrupted the running turn; it then ends with an
	// EventError (core logs it), not an empty or partial reply.
	interrupting bool
	// maomao fork: command line of each running commandExecution item, so a
	// write_stdin (terminalInteraction) can say which process it talks to.
	execCommands map[string]string

	runtimeMu sync.RWMutex
	usage     *core.UsageReport
	context   *core.ContextUsage
}

const (
	appServerRequestTimeout      = 120 * time.Second
	appServerUsageRefreshTimeout = 1500 * time.Millisecond
)

// newAppServerSessionAs is newAppServerSession with run_as_user isolation (#1367).
func newAppServerSessionAs(ctx context.Context, spawnOpts core.SpawnOptions, bin, url, workDir, model, effort, mode, resumeID, baseURL, modelProvider string, extraEnv []string, codexHome string, permissionProfile string, systemPrompt string, appendPrompt string, baseInstructions string, configArgs ...string) (*appServerSession, error) {
	sessionCtx, cancel := context.WithCancel(ctx)
	s := &appServerSession{
		spawnOpts:         spawnOpts,
		url:               url,
		bin:               bin,
		workDir:           workDir,
		model:             model,
		effort:            effort,
		mode:              mode,
		baseURL:           baseURL,
		modelProvider:     modelProvider,
		extraEnv:          append([]string(nil), extraEnv...),
		codexHome:         strings.TrimSpace(codexHome),
		permissionProfile: strings.TrimSpace(permissionProfile),
		promptPreamble:    buildCodexPromptPreamble(systemPrompt, appendPrompt),
		baseInstructions:  baseInstructions,
		configArgs:        append([]string(nil), configArgs...),
		events:            make(chan core.Event, 128),
		ctx:               sessionCtx,
		cancel:            cancel,
		pending:           make(map[int64]chan rpcResponseEnvelope),
		pendingApprovals:  make(map[string]chan core.PermissionResult),
		preambleSent:      resumeID != "" && resumeID != core.ContinueSession,
	}
	s.alive.Store(true)

	if err := s.connect(); err != nil {
		cancel()
		return nil, err
	}

	if err := s.initialize(); err != nil {
		_ = s.Close()
		return nil, err
	}

	// The bothouse hooks (bash-guard, fix-claim-guard) only run once Codex has their trusted_hash. A session
	// that cannot register trust would run unguarded, so it must not start at all.
	if err := s.trustBothouseHooks(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("codex app-server: register bothouse hook trust: %w", err)
	}

	if err := s.ensureThread(resumeID); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.refreshUsage(context.Background()); err != nil {
		slog.Debug("codex app-server: initial rate limit fetch failed", "error", core.RedactDiagnosticSecrets(err.Error()))
	}

	return s, nil
}

func (s *appServerSession) connect() error {
	args := []string{"app-server"}
	if strings.TrimSpace(s.url) != "" {
		args = append(args, "--listen", strings.TrimSpace(s.url))
	}
	if model := strings.TrimSpace(s.model); model != "" {
		args = append(args, "-c", fmt.Sprintf("model=%q", model))
	}
	if effort := strings.TrimSpace(s.effort); effort != "" {
		args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
	}
	if provider := strings.TrimSpace(s.modelProvider); provider != "" {
		args = append(args, "-c", fmt.Sprintf("model_provider=%q", provider))
	}
	if baseURL := strings.TrimSpace(s.baseURL); baseURL != "" {
		args = append(args, "-c", fmt.Sprintf("openai_base_url=%q", baseURL))
	}
	args = append(args, s.configArgs...)
	bin := s.bin
	if bin == "" {
		bin = "codex"
	}
	env := append([]string(nil), s.extraEnv...)
	if s.codexHome != "" {
		env = append(env, "CODEX_HOME="+s.codexHome)
	}
	cmd, err := codexCommand(s.ctx, s.spawnOpts, bin, s.workDir, env, args...)
	if err != nil {
		return fmt.Errorf("codex app-server: %w", err)
	}
	prepareCmdForKill(cmd)
	cmd.Cancel = func() error { return forceKillCmd(cmd) }

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("codex app-server stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("codex app-server stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("codex app-server stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("codex app-server start: %w", err)
	}

	s.procMu.Lock()
	s.cmd = cmd
	s.stdin = stdin
	s.procMu.Unlock()

	slog.Info("codex app-server session started", "transport", "stdio", "pid", cmd.Process.Pid, "work_dir", s.workDir)

	s.wg.Add(3)
	go s.readLoop(stdout)
	go s.stderrLoop(stderr)
	go s.waitLoop()
	return nil
}

func (s *appServerSession) initialize() error {
	params := map[string]any{
		"clientInfo": map[string]any{
			"name":    "bothouse-codex-agent",
			"title":   "bothouse Codex Agent",
			"version": "0.1.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
			"optOutNotificationMethods": []string{
				"command/exec/outputDelta",
				"item/agentMessage/delta",
				"item/plan/delta",
				"item/fileChange/outputDelta",
				"item/reasoning/summaryTextDelta",
				"item/reasoning/textDelta",
			},
		},
	}

	var resp initResponse
	if err := s.request("initialize", params, &resp); err != nil {
		return fmt.Errorf("codex app-server initialize: %w", err)
	}
	if err := s.notify("initialized", nil); err != nil {
		return fmt.Errorf("codex app-server initialized notify: %w", err)
	}
	return nil
}

func (s *appServerSession) ForkedFrom() string { return s.forkedFrom }

func (s *appServerSession) ensureThread(resumeID string) error {
	if resumeID != "" && resumeID != core.ContinueSession {
		params := s.threadRequestParams()
		params["threadId"] = resumeID
		params["persistExtendedHistory"] = true
		// Metadata only: a long thread's turns make the response one line of
		// hundreds of MB (G哥 2026-10-20: 273MB rollout overflowed the reader).
		params["excludeTurns"] = true

		var resp threadResumeResponse
		if err := s.request("thread/resume", params, &resp); err != nil {
			settings, _ := core.SessionSettingsFromContext(s.ctx)
			if !settings.RetryWriterConflict || !core.IsActiveWriterConflict(err) {
				return err
			}
			// Leave the desktop writer untouched. Fork the saved history in
			// this same app-server with the same model and permission settings.
			delete(params, "persistExtendedHistory")
			delete(params, "experimentalRawEvents")
			params["cwd"] = s.workDir
			params["deferGoalContinuation"] = true
			if err := s.request("thread/fork", params, &resp); err != nil {
				return fmt.Errorf("codex app-server fork after writer conflict: %w", err)
			}
			if resp.Thread.ID == "" || resp.Thread.ID == resumeID {
				return fmt.Errorf("codex app-server fork returned no new thread id")
			}
			s.forkedFrom = resumeID
		}
		if resp.Thread.ID == "" {
			return fmt.Errorf("codex app-server resume returned empty thread id")
		}
		s.applyThreadRuntimeState(resp.Cwd, resp.Model, resp.ReasoningEffort)
		s.threadID.Store(resp.Thread.ID)
		if s.forkedFrom != "" {
			slog.Info("codex app-server continued on a fork after writer conflict", "source", resumeID, "thread_id", resp.Thread.ID)
		} else {
			slog.Info("codex app-server thread resumed", "thread_id", resp.Thread.ID)
		}
		return nil
	}

	var resp threadStartResponse
	if err := s.request("thread/start", s.threadRequestParams(), &resp); err != nil {
		return err
	}
	if resp.Thread.ID == "" {
		return fmt.Errorf("codex app-server start returned empty thread id")
	}
	s.applyThreadRuntimeState(resp.Cwd, resp.Model, resp.ReasoningEffort)
	s.threadID.Store(resp.Thread.ID)
	slog.Info("codex app-server thread started", "thread_id", resp.Thread.ID)
	return nil
}

func (s *appServerSession) threadRequestParams() map[string]any {
	params := map[string]any{
		"experimentalRawEvents":  false,
		"persistExtendedHistory": false,
	}
	if model := s.GetModel(); model != "" {
		params["model"] = model
	}
	if s.baseInstructions != "" {
		params["baseInstructions"] = s.baseInstructions
	}
	if approval, sandbox := appServerModeSettings(s.mode); approval != "" {
		params["approvalPolicy"] = approval
		if sandbox != "" && s.permissionProfile == "" {
			params["sandbox"] = sandbox
		}
	}
	if s.permissionProfile != "" {
		params["config"] = map[string]any{"default_permissions": s.permissionProfile}
	}
	return params
}

func appServerModeSettings(mode string) (approval string, sandbox string) {
	switch normalizeMode(mode) {
	case "auto-edit", "full-auto":
		return "never", "workspace-write"
	case "yolo":
		return "never", "danger-full-access"
	default:
		return "on-request", "read-only"
	}
}

func (s *appServerSession) applyThreadRuntimeState(workDir, model string, effort *string) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if dir := strings.TrimSpace(workDir); dir != "" {
		s.workDir = dir
	}
	if m := strings.TrimSpace(model); m != "" {
		s.model = m
	}
	s.effort = normalizeRuntimeReasoningEffort(stringValue(effort))
}

func (s *appServerSession) refreshUsage(ctx context.Context) error {
	timeout := appServerUsageRefreshTimeout
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if until := time.Until(deadline); until > 0 && until < timeout {
				timeout = until
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if timeout <= 0 {
		return context.DeadlineExceeded
	}

	var resp appServerRateLimitsResponse
	if err := s.requestWithTimeout("account/rateLimits/read", map[string]any{}, &resp, timeout); err != nil {
		return err
	}
	s.storeUsage(mapAppServerRateLimits(resp))
	return nil
}

func (s *appServerSession) cachedUsage() *core.UsageReport {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return cloneUsageReport(s.usage)
}

func (s *appServerSession) cachedContextUsage() *core.ContextUsage {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return cloneContextUsage(s.context)
}

func (s *appServerSession) storeUsage(report *core.UsageReport) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	s.usage = cloneUsageReport(report)
}

func (s *appServerSession) storeContextUsage(usage *core.ContextUsage) {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	s.context = cloneContextUsage(usage)
}

func (s *appServerSession) Send(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	// A strict local-input turn is never joined; the gate then queues instead.
	s.stateMu.Lock()
	strictBusy := s.strict != nil
	s.stateMu.Unlock()
	if strictBusy {
		return fmt.Errorf("codex app-server: local input turn in progress")
	}
	input, err := s.buildTurnInput(prompt, messageID, images, files)
	if err != nil {
		return err
	}
	threadID := s.CurrentSessionID()

	// maomao fork: a turn is in flight → fold the input into it (turn/steer) instead of
	// starting a second turn, like typing while Codex works. Falls back to turn/start when
	// the turn ended in between.
	s.stateMu.Lock()
	running := s.currentTurn
	s.stateMu.Unlock()
	if running != "" {
		steer := map[string]any{"threadId": threadID, "input": input, "expectedTurnId": running}
		var steerResp map[string]any
		if err := s.request("turn/steer", steer, &steerResp); err == nil {
			return nil
		} else {
			slog.Info("codex app-server turn/steer failed, starting a new turn", "error", err)
		}
	}

	var resp turnStartResponse
	if err := s.request("turn/start", s.turnStartParams(threadID, input), &resp); err != nil {
		return fmt.Errorf("codex app-server turn/start: %w", err)
	}
	if resp.Turn.ID == "" {
		return fmt.Errorf("codex app-server turn/start returned empty turn id")
	}

	s.stateMu.Lock()
	if s.currentTurn != resp.Turn.ID {
		// maomao fork: turn/started may already have been read for this turn and
		// its first messages buffered; clearing them again dropped the reply.
		s.currentTurn = resp.Turn.ID
		s.pendingMsgs = s.pendingMsgs[:0]
	}
	s.interrupting = false
	s.stateMu.Unlock()

	return nil
}

// buildTurnInput stages attachments and prepends the one-time preamble.
var _ core.AgentSessionCanceller = (*appServerSession)(nil)

// CancelTurn (maomao fork, user 10-23「取消后不报错」) interrupts the running turn
// with turn/interrupt and keeps the app-server process and thread, so the next
// Send starts a new turn in the same thread. The interrupted turn ends with one
// EventError, which core only logs. No-op when no turn is running; a strict
// local-input turn is not interrupted (core falls back to Close).
func (s *appServerSession) CancelTurn() error {
	s.stateMu.Lock()
	turn := s.currentTurn
	strict := s.strict != nil
	if turn != "" && !strict {
		s.interrupting = true
	}
	s.stateMu.Unlock()
	if strict {
		return fmt.Errorf("codex app-server: local input turn cannot be interrupted")
	}
	if turn == "" {
		return nil
	}
	var resp map[string]any
	err := s.request("turn/interrupt", map[string]any{"threadId": s.CurrentSessionID(), "turnId": turn}, &resp)
	if err != nil {
		s.stateMu.Lock()
		ended := s.currentTurn != turn
		if !ended {
			s.interrupting = false
		}
		s.stateMu.Unlock()
		if ended {
			return nil // the turn ended meanwhile; nothing left to cancel
		}
		return fmt.Errorf("codex app-server turn/interrupt: %w", err)
	}
	slog.Info("codex app-server: turn interrupted", "thread_id", s.CurrentSessionID(), "turn_id", turn)
	return nil
}

func (s *appServerSession) buildTurnInput(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) ([]map[string]any, error) {
	if !s.alive.Load() {
		return nil, fmt.Errorf("session is closed")
	}

	if len(files) > 0 {
		filePaths := core.SaveFilesToDisk(s.workDir, messageID, files)
		prompt = core.AppendFileRefs(prompt, filePaths)
	}

	prompt, imagePaths, err := s.stageImages(prompt, images)
	if err != nil {
		return nil, err
	}

	if s.CurrentSessionID() == "" {
		return nil, fmt.Errorf("codex app-server thread id is empty")
	}

	s.stateMu.Lock()
	if !s.preambleSent {
		prompt = prependCodexPromptPreamble(prompt, s.promptPreamble)
		s.preambleSent = true
	}
	s.stateMu.Unlock()

	input := make([]map[string]any, 0, 1+len(imagePaths))
	input = append(input, map[string]any{
		"type":          "text",
		"text":          prompt,
		"text_elements": []any{},
	})
	for _, path := range imagePaths {
		input = append(input, map[string]any{
			"type": "localImage",
			"path": path,
		})
	}
	return input, nil
}

func (s *appServerSession) turnStartParams(threadID string, input []map[string]any) map[string]any {
	params := map[string]any{
		"threadId": threadID,
		"input":    input,
	}
	if model := s.GetModel(); model != "" {
		params["model"] = model
	}
	if effort := s.GetReasoningEffort(); effort != "" {
		params["effort"] = effort
	}
	if approval, _ := appServerModeSettings(s.mode); approval != "" {
		params["approvalPolicy"] = approval
	}
	return params
}

func (s *appServerSession) stageImages(prompt string, images []core.ImageAttachment) (string, []string, error) {
	if len(images) == 0 {
		return prompt, nil, nil
	}

	imgDir := filepath.Join(s.workDir, ".cc-connect", "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		return "", nil, fmt.Errorf("codex app-server: create image dir: %w", err)
	}

	imagePaths := make([]string, 0, len(images))
	for i, img := range images {
		ext := codexImageExt(img.MimeType)
		fname := fmt.Sprintf("img_%d_%d%s", time.Now().UnixMilli(), i, ext)
		fpath := filepath.Join(imgDir, fname)
		if err := os.WriteFile(fpath, img.Data, 0o644); err != nil {
			return "", nil, fmt.Errorf("codex app-server: save image: %w", err)
		}
		imagePaths = append(imagePaths, fpath)
	}
	core.ArchiveAttachments(imagePaths) // maomao fork: straight to the NAS media library

	if strings.TrimSpace(prompt) == "" {
		prompt = "Please analyze the attached image(s)."
	}

	return prompt, imagePaths, nil
}

func (s *appServerSession) RespondPermission(requestID string, result core.PermissionResult) error {
	s.approvalsMu.Lock()
	ch := s.pendingApprovals[requestID]
	s.approvalsMu.Unlock()
	if ch == nil {
		return fmt.Errorf("codex app-server: no pending approval for request %s", requestID)
	}
	select {
	case ch <- result:
	default:
	}
	return nil
}

func (s *appServerSession) handleServerRequest(probe map[string]json.RawMessage) {
	rawID := probe["id"]
	var method string
	if err := json.Unmarshal(probe["method"], &method); err != nil {
		return
	}
	params := probe["params"]

	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		s.handleApprovalRequest(rawID, method, params)
	case "item/permissions/requestApproval":
		s.handlePermissionsApproval(rawID, params)
	case "item/tool/requestUserInput":
		s.handleRequestUserInput(rawID, params)
	case "item/tool/call":
		s.handleDynamicToolCall(rawID, params)
	default:
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0", "id": rawID,
			"error": map[string]any{"code": -32601, "message": "method not found"},
		})
	}
}

func (s *appServerSession) handleApprovalRequest(rawID json.RawMessage, method string, paramsRaw json.RawMessage) {
	requestID := string(rawID)
	var params map[string]any
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		return
	}

	toolName, toolInput := method, appServerJSON(params)
	switch method {
	case "item/commandExecution/requestApproval":
		toolName = "Bash"
		if cmd, _ := params["command"].(string); cmd != "" {
			toolInput = cmd
			if cwd, _ := params["cwd"].(string); cwd != "" {
				toolInput += "\n(in " + cwd + ")"
			}
		}
	case "item/fileChange/requestApproval":
		toolName = "Patch"
		if reason, _ := params["reason"].(string); reason != "" {
			toolInput = reason
		}
	}

	ch := make(chan core.PermissionResult, 1)
	s.approvalsMu.Lock()
	s.pendingApprovals[requestID] = ch
	s.approvalsMu.Unlock()

	s.flushPendingAsThinking()
	s.emit(core.Event{
		Type:         core.EventPermissionRequest,
		RequestID:    requestID,
		ToolName:     toolName,
		ToolInput:    toolInput,
		ToolInputRaw: params,
	})

	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		var result core.PermissionResult
		select {
		case result = <-ch:
		case <-s.ctx.Done():
			result = core.PermissionResult{Behavior: "deny"}
		case <-timer.C:
			result = core.PermissionResult{Behavior: "deny"}
		}
		s.approvalsMu.Lock()
		delete(s.pendingApprovals, requestID)
		s.approvalsMu.Unlock()

		decision := "decline"
		if strings.EqualFold(result.Behavior, "allow") {
			decision = "accept"
		}
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0", "id": rawID,
			"result": map[string]any{"decision": decision},
		})
	}()
}

func (s *appServerSession) handlePermissionsApproval(rawID json.RawMessage, paramsRaw json.RawMessage) {
	requestID := string(rawID)
	var params map[string]any
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		return
	}

	ch := make(chan core.PermissionResult, 1)
	s.approvalsMu.Lock()
	s.pendingApprovals[requestID] = ch
	s.approvalsMu.Unlock()

	s.flushPendingAsThinking()
	s.emit(core.Event{
		Type:         core.EventPermissionRequest,
		RequestID:    requestID,
		ToolName:     "Permissions",
		ToolInput:    appServerJSON(params),
		ToolInputRaw: params,
	})

	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		var result core.PermissionResult
		select {
		case result = <-ch:
		case <-s.ctx.Done():
			result = core.PermissionResult{Behavior: "deny"}
		case <-timer.C:
			result = core.PermissionResult{Behavior: "deny"}
		}
		s.approvalsMu.Lock()
		delete(s.pendingApprovals, requestID)
		s.approvalsMu.Unlock()

		if strings.EqualFold(result.Behavior, "allow") {
			perms := params["permissions"]
			if perms == nil {
				perms = map[string]any{}
			}
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0", "id": rawID,
				"result": map[string]any{"permissions": perms, "scope": "turn"},
			})
		} else {
			_ = s.writeJSON(map[string]any{
				"jsonrpc": "2.0", "id": rawID,
				"result": map[string]any{"permissions": map[string]any{}},
			})
		}
	}()
}

func (s *appServerSession) handleRequestUserInput(rawID json.RawMessage, paramsRaw json.RawMessage) {
	requestID := string(rawID)
	var params appServerRequestUserInputParams
	if err := json.Unmarshal(paramsRaw, &params); err != nil {
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0", "id": rawID,
			"error": map[string]any{"code": -32602, "message": "invalid params"},
		})
		return
	}

	questions := appServerRequestUserInputQuestions(params.Questions)
	if len(questions) == 0 {
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0", "id": rawID,
			"result": appServerRequestUserInputResponse{Answers: map[string]appServerRequestUserInputAnswer{}},
		})
		return
	}

	rawInput := appServerRequestUserInputRawInput(params)
	ch := make(chan core.PermissionResult, 1)
	s.approvalsMu.Lock()
	s.pendingApprovals[requestID] = ch
	s.approvalsMu.Unlock()

	s.flushPendingAsThinking()
	s.emit(core.Event{
		Type:         core.EventPermissionRequest,
		RequestID:    requestID,
		ToolName:     "AskUserQuestion",
		ToolInput:    appServerJSON(rawInput),
		ToolInputRaw: rawInput,
		Questions:    questions,
	})

	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		var result core.PermissionResult
		select {
		case result = <-ch:
		case <-s.ctx.Done():
			result = core.PermissionResult{Behavior: "deny"}
		case <-timer.C:
			result = core.PermissionResult{Behavior: "deny"}
		}
		s.approvalsMu.Lock()
		delete(s.pendingApprovals, requestID)
		s.approvalsMu.Unlock()

		response := appServerRequestUserInputResponseFromResult(params.Questions, result)
		_ = s.writeJSON(map[string]any{
			"jsonrpc": "2.0", "id": rawID,
			"result": response,
		})
	}()
}

func (s *appServerSession) handleDynamicToolCall(rawID json.RawMessage, paramsRaw json.RawMessage) {
	_ = s.writeJSON(map[string]any{
		"jsonrpc": "2.0", "id": rawID,
		"result": map[string]any{
			"success":      false,
			"contentItems": []map[string]any{{"type": "inputText", "text": "tool not available on this client"}},
		},
	})
}

func appServerRequestUserInputQuestions(input []appServerRequestUserInputQuestion) []core.UserQuestion {
	questions := make([]core.UserQuestion, 0, len(input))
	for _, in := range input {
		questionText := strings.TrimSpace(in.Question)
		if questionText == "" {
			continue
		}
		q := core.UserQuestion{
			Question: questionText,
			Header:   strings.TrimSpace(in.Header),
		}
		for _, opt := range in.Options {
			q.Options = append(q.Options, core.UserQuestionOption{
				Label:       strings.TrimSpace(opt.Label),
				Description: strings.TrimSpace(opt.Description),
			})
		}
		questions = append(questions, q)
	}
	return questions
}

func appServerRequestUserInputRawInput(params appServerRequestUserInputParams) map[string]any {
	questions := make([]any, 0, len(params.Questions))
	for _, in := range params.Questions {
		q := map[string]any{
			"id":       in.ID,
			"header":   in.Header,
			"question": in.Question,
			"isOther":  in.IsOther,
			"isSecret": in.IsSecret,
			"options":  appServerRequestUserInputRawOptions(in.Options),
		}
		questions = append(questions, q)
	}
	return map[string]any{
		"threadId":  params.ThreadID,
		"turnId":    params.TurnID,
		"itemId":    params.ItemID,
		"questions": questions,
	}
}

func appServerRequestUserInputRawOptions(options []appServerRequestUserInputOption) []any {
	out := make([]any, 0, len(options))
	for _, opt := range options {
		out = append(out, map[string]any{
			"label":       opt.Label,
			"description": opt.Description,
		})
	}
	return out
}

func appServerRequestUserInputResponseFromResult(questions []appServerRequestUserInputQuestion, result core.PermissionResult) appServerRequestUserInputResponse {
	response := appServerRequestUserInputResponse{Answers: map[string]appServerRequestUserInputAnswer{}}
	if !strings.EqualFold(result.Behavior, "allow") {
		return response
	}

	answersRaw, _ := result.UpdatedInput["answers"].(map[string]any)
	if len(answersRaw) == 0 {
		return response
	}

	for _, q := range questions {
		id := strings.TrimSpace(q.ID)
		text := strings.TrimSpace(q.Question)
		if id == "" || text == "" {
			continue
		}
		values := appServerRequestUserInputAnswerValues(answersRaw[text])
		if len(values) == 0 {
			continue
		}
		response.Answers[id] = appServerRequestUserInputAnswer{Answers: values}
	}
	return response
}

func appServerRequestUserInputAnswerValues(raw any) []string {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{v}
	case []string:
		values := make([]string, 0, len(v))
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				values = append(values, s)
			}
		}
		return values
	case []any:
		values := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				values = append(values, s)
			}
		}
		return values
	case map[string]any:
		return appServerRequestUserInputAnswerValues(v["answers"])
	case appServerRequestUserInputAnswer:
		return appServerRequestUserInputAnswerValues(v.Answers)
	default:
		return nil
	}
}

func (s *appServerSession) rejectPendingApprovals(err error) {
	s.approvalsMu.Lock()
	defer s.approvalsMu.Unlock()
	for id, ch := range s.pendingApprovals {
		delete(s.pendingApprovals, id)
		select {
		case ch <- core.PermissionResult{Behavior: "deny"}:
		default:
		}
	}
}

func (s *appServerSession) Events() <-chan core.Event {
	return s.events
}

func (s *appServerSession) CurrentSessionID() string {
	v, _ := s.threadID.Load().(string)
	return v
}

func (s *appServerSession) GetWorkDir() string {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return s.workDir
}

func (s *appServerSession) GetModel() string {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return strings.TrimSpace(s.model)
}

func (s *appServerSession) GetReasoningEffort() string {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	return strings.TrimSpace(s.effort)
}

func (s *appServerSession) GetUsage(ctx context.Context) (*core.UsageReport, error) {
	if err := s.refreshUsage(ctx); err != nil {
		if cached := s.cachedUsage(); cached != nil {
			return cached, nil
		}
		return nil, err
	}
	if cached := s.cachedUsage(); cached != nil {
		return cached, nil
	}
	return nil, fmt.Errorf("codex app-server usage unavailable")
}

func (s *appServerSession) GetContextUsage() *core.ContextUsage {
	return s.cachedContextUsage()
}

// ReportedContextWindow is the context window Codex reported with its last token
// usage (core.ContextWindowReporter); 0 before it has reported one. Codex cannot
// turn its own auto compaction off (it fires at 90% of the window whatever
// model_auto_compact_token_limit says), so the bridge must know the window to
// start a fresh context first, at 70%.
func (s *appServerSession) ReportedContextWindow() int {
	if u := s.cachedContextUsage(); u != nil {
		return u.ContextWindow
	}
	return 0
}

func (s *appServerSession) Alive() bool {
	return s.alive.Load()
}

func (session *appServerSession) CloseIdle() error {
	session.alive.Store(false)
	session.procMu.Lock()
	input := session.stdin
	session.stdin = nil
	session.procMu.Unlock()
	if input != nil {
		if err := input.Close(); err != nil {
			slog.Warn("codex app-server: closing idle input failed", "error", err)
		}
	}
	session.wg.Wait()
	session.cancel()
	session.closeOnce.Do(func() { close(session.events) })
	return nil
}

func (s *appServerSession) Close() error {
	s.CloseSubTasks()
	s.alive.Store(false)
	s.cancel()

	s.procMu.Lock()
	if s.cmd != nil && s.cmd.Process != nil {
		if err := forceKillCmd(s.cmd); err != nil {
			slog.Warn("codex app-server: close process tree failed", "error", err)
		}
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	s.procMu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}

	s.closeOnce.Do(func() {
		close(s.events)
	})
	return nil
}

func (s *appServerSession) readLoop(r io.Reader) {
	defer s.CloseSubTasks()
	defer s.wg.Done()
	scanner := bufio.NewScanner(r)
	scanBuf := make([]byte, 0, 64*1024)
	const maxLineSize = 10 * 1024 * 1024 // 10MB
	scanner.Buffer(scanBuf, maxLineSize)

	for scanner.Scan() {
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		data := scanner.Bytes()

		var probe map[string]json.RawMessage
		if err := json.Unmarshal(data, &probe); err != nil {
			slog.Debug("codex app-server: invalid JSON", "error", err)
			continue
		}

		_, hasID := probe["id"]
		_, hasMethod := probe["method"]

		switch {
		case hasID && !hasMethod:
			// Response to one of our requests.
			var resp rpcResponseEnvelope
			if err := json.Unmarshal(data, &resp); err != nil {
				slog.Debug("codex app-server: bad response envelope", "error", err)
				continue
			}
			s.handleResponse(resp)

		case hasID && hasMethod:
			// Server-initiated request that requires a response (e.g. approval).
			s.handleServerRequest(probe)

		default:
			// Notification (no id).
			var notif rpcNotificationEnvelope
			if err := json.Unmarshal(data, &notif); err != nil {
				slog.Debug("codex app-server: bad notification envelope", "error", err)
				continue
			}
			s.handleNotification(notif.Method, notif.Params)
		}
	}

	err := scanner.Err()
	if err != nil {
		if s.ctx.Err() == nil && !errors.Is(err, io.EOF) {
			slog.Warn("codex app-server read failed", "error", err)
			if errors.Is(err, bufio.ErrTooLong) {
				s.emitError(fmt.Errorf("codex app-server line exceeds max size (%d bytes): %w", maxLineSize, err))
			} else {
				s.emitError(fmt.Errorf("codex app-server connection closed: %w", err))
			}
		}
		s.alive.Store(false)
		s.rejectPending(err)
		s.rejectPendingApprovals(err)
		return
	}

	s.alive.Store(false)
	s.rejectPending(io.EOF)
	s.rejectPendingApprovals(io.EOF)
}

func (s *appServerSession) stderrLoop(r io.Reader) {
	defer s.wg.Done()
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		slog.Debug("codex app-server stderr", "line", core.RedactDiagnosticSecrets(line))
	}
	if err := scanner.Err(); err != nil && s.ctx.Err() == nil {
		slog.Debug("codex app-server stderr read failed", "error", err)
	}
}

func (s *appServerSession) waitLoop() {
	defer s.wg.Done()

	s.procMu.Lock()
	cmd := s.cmd
	s.procMu.Unlock()
	if cmd == nil {
		return
	}

	err := cmd.Wait()
	// Dead before the error goes out: the engine reads Alive() when it handles the error,
	// to tell a dead process from a failed turn (#2897).
	s.alive.Store(false)
	if s.ctx.Err() == nil && err != nil {
		slog.Warn("codex app-server exited unexpectedly", "error", err)
		s.emitError(fmt.Errorf("codex app-server exited: %w", err))
	} else if s.ctx.Err() == nil {
		// maomao fork: a clean exit mid-turn sends no turn/completed; without an
		// event the engine waits forever (2026-10-13, 龙娘 stuck ~1h).
		s.failRunningTurn("codex app-server exited mid-turn")
	}
	if err == nil {
		err = io.EOF
	}
	s.rejectPending(err)
}

func (s *appServerSession) handleResponse(resp rpcResponseEnvelope) {
	id, ok := rpcIDToInt64(resp.ID)
	if !ok {
		return
	}

	s.pendingMu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.pendingMu.Unlock()

	if ch == nil {
		return
	}

	select {
	case ch <- resp:
	default:
	}
}

func (s *appServerSession) handleNotification(method string, paramsRaw json.RawMessage) {
	if s.handleChildNotification(method, paramsRaw) {
		return
	}
	// maomao fork: one app-server process can run more than our thread — codex's memory
	// consolidation runs as its own thread in the same process. Its items used to be relayed
	// as this bot's reply, and its idle status ended our turn early (2026-10-16 龙娘 posted
	// her memory summary in 后宅 after an empty reply).
	var scope struct {
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(paramsRaw, &scope) == nil && scope.ThreadID != "" {
		s.stateMu.Lock()
		strict := s.strict != nil
		s.stateMu.Unlock()
		// A strict local-input turn stays fail-closed on a foreign thread
		// (strictNotification); only ordinary turns drop it.
		if own := s.CurrentSessionID(); !strict && own != "" && scope.ThreadID != own {
			slog.Debug("codex app-server: ignoring another thread's notification", "method", method, "thread_id", scope.ThreadID)
			return
		}
	}
	switch method {
	case "turn/started":
		var notif turnNotification
		if err := json.Unmarshal(paramsRaw, &notif); err == nil {
			if s.strictNotification(method, notif) {
				return
			}
			s.stateMu.Lock()
			s.currentTurn = notif.Turn.ID
			s.pendingMsgs = s.pendingMsgs[:0]
			s.stateMu.Unlock()
			s.storeContextUsage(nil)
			s.resetBillingTurn()
		}

	case "item/started":
		var notif itemNotification
		if err := json.Unmarshal(paramsRaw, &notif); err == nil && !s.strictItemMismatch(notif) {
			s.handleItemStarted(notif.Item)
		}

	case "item/completed":
		var notif itemNotification
		if err := json.Unmarshal(paramsRaw, &notif); err == nil && !s.strictItemMismatch(notif) {
			s.handleItemCompleted(notif.Item)
		}

	case "item/commandExecution/terminalInteraction":
		// maomao fork: write_stdin (incl. an empty poll) into a running process
		// sends only this, no item/started. Without an event here a long
		// interactive session (python -i, a browser REPL) looked idle to the
		// engine's watchdog and got killed (2026-10-19 外出 15:49/16:08/16:43).
		var notif struct {
			ItemID    string `json:"itemId"`
			ProcessID string `json:"processId"`
			Stdin     string `json:"stdin"`
		}
		if err := json.Unmarshal(paramsRaw, &notif); err == nil {
			s.handleTerminalInteraction(notif.ItemID, notif.ProcessID, notif.Stdin)
		}

	case "turn/completed":
		var notif turnNotification
		if err := json.Unmarshal(paramsRaw, &notif); err == nil {
			if s.strictNotification(method, notif) {
				return
			}
			// maomao fork: a failed turn (e.g. usage_limit_exceeded) used to end
			// as an empty reply; surface its error instead.
			if notif.Turn.Status == "failed" && notif.Turn.Error != nil && strings.TrimSpace(notif.Turn.Error.Message) != "" {
				s.failRunningTurn(strings.TrimSpace(notif.Turn.Error.Message))
				return
			}
			s.completeTurn()
		}

	case "thread/status/changed":
		var notif struct {
			ThreadID string `json:"threadId"`
			Status   struct {
				Type string `json:"type"`
			} `json:"status"`
		}
		if err := json.Unmarshal(paramsRaw, &notif); err == nil && notif.Status.Type == "idle" {
			// In codex 0.125+, thread going idle signals turn completion.
			s.completeTurn()
		}

	case "account/rateLimits/updated":
		var notif appServerRateLimitsResponse
		if err := json.Unmarshal(paramsRaw, &notif); err == nil {
			s.mergeUsage(mapAppServerRateLimits(notif))
		}

	case "thread/tokenUsage/updated":
		var notif appServerThreadTokenUsageNotification
		if err := json.Unmarshal(paramsRaw, &notif); err == nil {
			s.storeContextUsage(mapAppServerTokenUsage(notif))
			s.updateBilling(notif)
		}

	case "error":
		var notif errorNotification
		if err := json.Unmarshal(paramsRaw, &notif); err != nil {
			return
		}
		msg := notif.text()
		if msg == "" {
			return
		}
		if notif.WillRetry && core.IsModelNotFoundError(msg) {
			// The upstream has no such model (12-12 /model astra): codex's own 5 re-sends would
			// only delay the answer. Stop the turn now; core tells the user the name is wrong.
			s.stateMu.Lock()
			turn := s.currentTurn
			s.stateMu.Unlock()
			s.failRunningTurnAs(msg, nil, "", 0)
			if turn != "" {
				go func() {
					var resp map[string]any
					_ = s.request("turn/interrupt", map[string]any{"threadId": s.CurrentSessionID(), "turnId": turn}, &resp)
				}()
			}
			return
		}
		if notif.WillRetry {
			slog.Warn("codex app-server: transient error, codex will retry", "error", msg)
			s.noticeModelRetryIfQuiet(msg)
			return
		}
		// Ends the turn so the turn/completed that follows is a no-op.
		if reset, ok := notif.quotaExhausted(); ok {
			s.failRunningTurnWith(msg, core.WithQuotaExhausted(nil, reset))
			return
		}
		kind, status := notif.classify()
		s.failRunningTurnAs(msg, nil, kind, status)
	}
}

func (s *appServerSession) handleItemStarted(item map[string]any) {
	itemType, _ := item["type"].(string)
	if itemType == "" {
		return
	}

	switch itemType {
	case "reasoning":
		s.emit(core.Event{Type: core.EventActivity})
		return
	case "agentMessage", "userMessage", "plan", "hookPrompt", "contextCompaction":
		return
	}

	s.flushPendingAsThinking()

	switch itemType {
	case "commandExecution":
		command, _ := item["command"].(string)
		if id, _ := item["id"].(string); id != "" {
			s.stateMu.Lock()
			if s.execCommands == nil {
				s.execCommands = make(map[string]string)
			}
			s.execCommands[id] = command
			s.stateMu.Unlock()
		}
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "Bash", ToolInput: command})

	case "mcpToolCall":
		server, _ := item["server"].(string)
		tool, _ := item["tool"].(string)
		name := strings.Trim(strings.Join([]string{server, tool}, ":"), ":")
		s.emit(core.Event{
			Type:      core.EventToolUse,
			ToolName:  "MCP",
			ToolInput: name + "\n" + appServerJSON(item["arguments"]),
			Metadata:  map[string]any{core.MetaToolIdentifier: tool},
		})

	case "webSearch":
		query, _ := item["query"].(string)
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "WebSearch", ToolInput: query})

	case "dynamicToolCall":
		tool, _ := item["tool"].(string)
		s.emit(core.Event{Type: core.EventToolUse, ToolName: tool, ToolInput: appServerJSON(item["arguments"])})

	case "fileChange":
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "Patch", ToolInput: appServerJSON(item["changes"])})

	// maomao fork: tool items that used to be dropped silently; each is
	// activity the engine's idle watchdog must see.
	case "imageView":
		path, _ := item["path"].(string)
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "ViewImage", ToolInput: path})

	case "imageGeneration":
		prompt, _ := item["revisedPrompt"].(string)
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "ImageGen", ToolInput: prompt})

	case "sleep":
		ms, _ := toInt(item["durationMs"])
		s.emit(core.Event{Type: core.EventToolUse, ToolName: "Sleep", ToolInput: (time.Duration(ms) * time.Millisecond).String()})

	case "collabAgentToolCall":
		updateCollaborationSubTasks(&s.subTaskTracker, item)
		tool, _ := item["tool"].(string)
		s.emit(core.Event{Type: core.EventToolUse, ToolName: strings.TrimSuffix("Agent:"+tool, ":")})
	}
}

// handleTerminalInteraction reports a write_stdin into a running command. An
// empty stdin is a poll for more output.
func (s *appServerSession) handleTerminalInteraction(itemID, processID, stdin string) {
	s.flushPendingAsThinking()
	s.stateMu.Lock()
	command := s.execCommands[itemID]
	s.stateMu.Unlock()
	if command == "" {
		command = "process " + processID
	}
	input := strings.TrimRight(stdin, "\r\n")
	if input == "" {
		input = "(poll) " + command
	} else {
		input += "\n# -> " + command
	}
	s.emit(core.Event{Type: core.EventToolUse, ToolName: "WriteStdin", ToolInput: input})
}

func (s *appServerSession) handleItemCompleted(item map[string]any) {
	itemType, _ := item["type"].(string)
	if itemType == "" {
		return
	}

	switch itemType {
	case "contextCompaction":
		// maomao fork: tell the engine the context was compacted.
		s.emit(core.Event{Type: core.EventText, Metadata: map[string]any{core.MetaContextCompacted: true}})

	case "reasoning":
		text := appServerReasoningText(item)
		if text != "" {
			s.emit(core.Event{Type: core.EventThinking, Content: text})
		}

	case "agentMessage":
		text, _ := item["text"].(string)
		if strings.TrimSpace(text) != "" {
			s.stateMu.Lock()
			phase, _ := item["phase"].(string)
			publicReply := phase == "commentary" && s.strict == nil
			if publicReply {
				s.stateMu.Unlock()
				// This is explicitly public mid-turn text, not reasoning. Deliver
				// it like Claude's text blocks instead of waiting for the next
				// tool to guess its meaning. Strict voice keeps its old boundary.
				s.flushPendingAsThinking()
				s.emit(core.Event{Type: core.EventText, Content: text})
				return
			}
			s.pendingMsgs = append(s.pendingMsgs, text)
			s.stateMu.Unlock()
		}

	case "commandExecution":
		command, _ := item["command"].(string)
		if id, _ := item["id"].(string); id != "" {
			s.stateMu.Lock()
			delete(s.execCommands, id)
			s.stateMu.Unlock()
		}
		status, _ := item["status"].(string)
		output, _ := item["aggregatedOutput"].(string)
		exitCode, hasExitCode := toInt(item["exitCode"])
		var exitCodePtr *int
		if hasExitCode {
			exitCodePtr = &exitCode
		}
		success := appServerToolSuccess(status, exitCodePtr)
		s.emit(core.Event{
			Type:         core.EventToolResult,
			ToolName:     "Bash",
			ToolInput:    command,
			ToolResult:   strings.TrimSpace(output),
			ToolStatus:   strings.TrimSpace(status),
			ToolExitCode: exitCodePtr,
			ToolSuccess:  &success,
		})

	case "mcpToolCall":
		tool, _ := item["tool"].(string)
		status, _ := item["status"].(string)
		result := appServerJSON(item["result"])
		if errText := appServerJSON(item["error"]); strings.TrimSpace(errText) != "" && result == "" {
			result = errText
		}
		success := appServerToolSuccess(status, nil)
		s.emit(core.Event{
			Type:        core.EventToolResult,
			ToolName:    tool,
			ToolResult:  strings.TrimSpace(result),
			ToolStatus:  strings.TrimSpace(status),
			ToolSuccess: &success,
		})

	case "webSearch":
		query, _ := item["query"].(string)
		s.emit(core.Event{
			Type:       core.EventToolResult,
			ToolName:   "WebSearch",
			ToolResult: strings.TrimSpace(query),
		})

	case "dynamicToolCall":
		tool, _ := item["tool"].(string)
		status, _ := item["status"].(string)
		result := appServerDynamicToolText(item["contentItems"])
		success := appServerToolSuccess(status, nil)
		s.emit(core.Event{
			Type:        core.EventToolResult,
			ToolName:    tool,
			ToolResult:  strings.TrimSpace(result),
			ToolStatus:  strings.TrimSpace(status),
			ToolSuccess: &success,
		})

	case "imageView":
		path, _ := item["path"].(string)
		success := true
		s.emit(core.Event{Type: core.EventToolResult, ToolName: "ViewImage", ToolResult: path, ToolSuccess: &success})

	case "imageGeneration":
		status, _ := item["status"].(string)
		result, _ := item["savedPath"].(string)
		if failure := appServerJSON(item["failure"]); result == "" && strings.TrimSpace(failure) != "" {
			result = failure
		}
		success := appServerToolSuccess(status, nil)
		s.emit(core.Event{Type: core.EventToolResult, ToolName: "ImageGen", ToolResult: strings.TrimSpace(result), ToolStatus: strings.TrimSpace(status), ToolSuccess: &success})

	case "collabAgentToolCall":
		updateCollaborationSubTasks(&s.subTaskTracker, item)
		tool, _ := item["tool"].(string)
		status, _ := item["status"].(string)
		success := appServerToolSuccess(status, nil)
		s.emit(core.Event{Type: core.EventToolResult, ToolName: strings.TrimSuffix("Agent:"+tool, ":"), ToolStatus: strings.TrimSpace(status), ToolSuccess: &success})
	}
}

func appServerReasoningText(item map[string]any) string {
	var parts []string
	if summary, ok := item["summary"].([]any); ok {
		for _, entry := range summary {
			if text, ok := entry.(string); ok && strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
	}
	if len(parts) == 0 {
		if content, ok := item["content"].([]any); ok {
			for _, entry := range content {
				if text, ok := entry.(string); ok && strings.TrimSpace(text) != "" {
					parts = append(parts, text)
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

func appServerDynamicToolText(raw any) string {
	items, ok := raw.([]any)
	if !ok {
		return appServerJSON(raw)
	}
	var parts []string
	for _, entry := range items {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if text, _ := m["text"].(string); strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return appServerJSON(raw)
	}
	return strings.Join(parts, "\n")
}

func appServerToolSuccess(status string, exitCode *int) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	if exitCode != nil {
		return *exitCode == 0
	}
	return s == "completed" || s == "success" || s == "succeeded" || s == "ok"
}

func mapAppServerRateLimits(payload appServerRateLimitsResponse) *core.UsageReport {
	report := &core.UsageReport{Provider: "codex", ObservedAt: time.Now()}

	var snapshots []appServerRateLimitSnapshot
	if len(payload.RateLimitsByLimitID) > 0 {
		keys := make([]string, 0, len(payload.RateLimitsByLimitID))
		for key := range payload.RateLimitsByLimitID {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			snapshot := payload.RateLimitsByLimitID[key]
			if strings.TrimSpace(snapshot.LimitID) == "" {
				snapshot.LimitID = key
			}
			snapshots = append(snapshots, snapshot)
		}
	} else if payload.RateLimits.LimitID != "" || payload.RateLimits.Primary != nil || payload.RateLimits.Secondary != nil || payload.RateLimits.Credits != nil {
		snapshots = append(snapshots, payload.RateLimits)
	}

	for _, snapshot := range snapshots {
		if report.Plan == "" && strings.TrimSpace(snapshot.PlanType) != "" {
			report.Plan = strings.TrimSpace(snapshot.PlanType)
		}
		if report.Credits == nil && snapshot.Credits != nil {
			report.Credits = &core.UsageCredits{
				HasCredits: snapshot.Credits.HasCredits,
				Unlimited:  snapshot.Credits.Unlimited,
			}
			if snapshot.Credits.Balance != nil {
				report.Credits.Balance = strings.TrimSpace(*snapshot.Credits.Balance)
			}
		}

		windows := appServerUsageWindows(snapshot)
		for i := range windows {
			windows[i].ObservedAt = report.ObservedAt
		}
		if len(windows) == 0 {
			continue
		}
		limitReached := false
		for _, window := range windows {
			if window.UsedPercent >= 100 {
				limitReached = true
				break
			}
		}

		report.Buckets = append(report.Buckets, core.UsageBucket{
			ID:           strings.TrimSpace(snapshot.LimitID),
			Name:         appServerBucketName(snapshot),
			Allowed:      !limitReached,
			LimitReached: limitReached,
			Windows:      windows,
		})
	}

	return report
}

func appServerBucketName(snapshot appServerRateLimitSnapshot) string {
	if name := strings.TrimSpace(snapshot.LimitName); name != "" {
		return name
	}
	if id := strings.TrimSpace(snapshot.LimitID); id != "" {
		return id
	}
	return "Rate limit"
}

func appServerUsageWindows(snapshot appServerRateLimitSnapshot) []core.UsageWindow {
	var windows []core.UsageWindow
	if snapshot.Primary != nil {
		windows = append(windows, appServerUsageWindow("Primary", snapshot.Primary))
	}
	if snapshot.Secondary != nil {
		windows = append(windows, appServerUsageWindow("Secondary", snapshot.Secondary))
	}
	return windows
}

func appServerUsageWindow(name string, window *appServerRateLimitWindow) core.UsageWindow {
	resetAfter := 0
	if window != nil && window.ResetsAt > 0 {
		resetAfter = int(time.Until(time.Unix(window.ResetsAt, 0)).Seconds())
		if resetAfter < 0 {
			resetAfter = 0
		}
	}
	return core.UsageWindow{
		Name:              name,
		UsedPercent:       window.UsedPercent,
		WindowSeconds:     window.WindowDurationMins * 60,
		ResetAfterSeconds: resetAfter,
		ResetAtUnix:       window.ResetsAt,
	}
}

func cloneUsageReport(report *core.UsageReport) *core.UsageReport {
	if report == nil {
		return nil
	}
	cloned := *report
	if len(report.Buckets) > 0 {
		cloned.Buckets = make([]core.UsageBucket, len(report.Buckets))
		for i, bucket := range report.Buckets {
			cloned.Buckets[i] = bucket
			if len(bucket.Windows) > 0 {
				cloned.Buckets[i].Windows = append([]core.UsageWindow(nil), bucket.Windows...)
			}
		}
	}
	if report.Credits != nil {
		credits := *report.Credits
		cloned.Credits = &credits
	}
	return &cloned
}

func normalizeRuntimeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "med":
		return "medium"
	case "x-high", "very-high":
		return "xhigh"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func appServerJSON(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if s == "null" || s == "{}" || s == "[]" || s == `""` {
		return ""
	}
	return s
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func rpcIDToInt64(v any) (int64, bool) {
	switch id := v.(type) {
	case float64:
		return int64(id), true
	case int64:
		return id, true
	case int:
		return int64(id), true
	case json.Number:
		i, err := id.Int64()
		return i, err == nil
	}
	return 0, false
}

func (s *appServerSession) completeTurn() {
	s.stateMu.Lock()
	// A strict turn ends only on its own turn/completed, never on thread idle.
	if s.currentTurn == "" || s.strict != nil {
		s.stateMu.Unlock()
		return
	}
	if s.interrupting {
		// CancelTurn: drop the partial reply, end the turn on an error core only logs.
		s.interrupting = false
		s.pendingMsgs = s.pendingMsgs[:0]
		s.stateMu.Unlock()
		s.failRunningTurn("codex app-server: turn interrupted")
		return
	}
	s.currentTurn = ""
	s.stateMu.Unlock()
	last := s.flushPendingAsText()
	evt := s.billingResult()
	// An empty final reply distinguishes commentary-only turns from adapters
	// that leave the caller to assemble a reply from every text event.
	evt.Metadata = map[string]any{core.MetaLastReply: last}
	s.emit(evt)
}

func (s *appServerSession) flushPendingAsThinking() {
	s.stateMu.Lock()
	msgs := append([]string(nil), s.pendingMsgs...)
	s.pendingMsgs = s.pendingMsgs[:0]
	s.stateMu.Unlock()

	for _, text := range msgs {
		if strings.TrimSpace(text) != "" {
			s.emit(core.Event{Type: core.EventThinking, Content: text})
		}
	}
}

// flushPendingAsText emits the buffered agent messages and returns the last non-blank one.
func (s *appServerSession) flushPendingAsText() (last string) {
	s.stateMu.Lock()
	msgs := append([]string(nil), s.pendingMsgs...)
	s.pendingMsgs = s.pendingMsgs[:0]
	s.stateMu.Unlock()

	for _, text := range msgs {
		if strings.TrimSpace(text) != "" {
			s.emit(core.Event{Type: core.EventText, Content: text})
			last = text
		}
	}
	return last
}

// modelRetryQuiet: how long codex may sit in its own retry before the chat is told why nothing moves.
// #1536 新手实走：模型满载时 codex 自己退避 5 分多钟，频道里只有「正在输入」，新手以为装坏了。
var modelRetryQuiet = 30 * time.Second

// noticeModelRetryIfQuiet: codex said it will retry (its `error` notification with willRetry, text
// "Reconnecting... 1/5" plus the cause). The notification carries no wait time, so if nothing else
// arrives within modelRetryQuiet, emit one event marked MetaModelRetry; the engine puts the line on
// the progress card.
func (s *appServerSession) noticeModelRetryIfQuiet(msg string) {
	seq := s.emitSeq.Load()
	time.AfterFunc(modelRetryQuiet, func() {
		if s.emitSeq.Load() != seq {
			return // the turn moved on (or ended) meanwhile
		}
		s.emit(core.Event{Type: core.EventThinking, Metadata: map[string]any{core.MetaModelRetry: msg}})
	})
}

func (s *appServerSession) emit(event core.Event) {
	s.emitSeq.Add(1)
	select {
	case s.events <- event:
	default:
		slog.Warn("codex appserver: event channel full, dropping event", "type", event.Type)
	}
}

// failRunningTurn ends an in-flight turn with an error event; no-op when idle,
// so a turn that reports its error twice (error + failed turn/completed) emits once.
func (s *appServerSession) failRunningTurn(reason string) {
	s.failRunningTurnWith(reason, nil)
}

// failRunningTurnWith is failRunningTurn with event metadata (e.g. the
// quota-exhausted mark) on the error event.
func (s *appServerSession) failRunningTurnWith(reason string, meta map[string]any) {
	s.failRunningTurnAs(reason, meta, "", 0)
}

// failRunningTurnAs is failRunningTurnWith plus what codex itself said the error is
// (errorNotification.classify), so the bridge does not have to read it out of the text.
func (s *appServerSession) failRunningTurnAs(reason string, meta map[string]any, kind core.ErrorKind, status int) {
	s.stateMu.Lock()
	if st := s.strict; st != nil {
		s.stateMu.Unlock()
		s.failStrict(st, reason)
		return
	}
	running := s.currentTurn != ""
	s.currentTurn = ""
	s.interrupting = false
	s.stateMu.Unlock()
	if !running {
		return
	}
	slog.Warn("codex app-server: turn failed", "reason", reason)
	s.emit(core.Event{Type: core.EventError, Error: errors.New(reason), Metadata: meta, ErrorKind: kind, ErrorStatus: status})
}

func (s *appServerSession) emitError(err error) {
	if err == nil {
		return
	}
	s.emit(core.Event{Type: core.EventError, Error: err})
}

func (s *appServerSession) rejectPending(err error) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for id, ch := range s.pending {
		delete(s.pending, id)
		select {
		case ch <- rpcResponseEnvelope{ID: id, Error: &rpcError{Message: err.Error()}}:
		default:
		}
	}
}

func (s *appServerSession) request(method string, params any, out any) error {
	return s.requestWithTimeout(method, params, out, appServerRequestTimeout)
}

func (s *appServerSession) requestWithTimeout(method string, params any, out any, timeout time.Duration) error {
	id := s.nextID.Add(1)
	ch := make(chan rpcResponseEnvelope, 1)

	s.pendingMu.Lock()
	if s.pending == nil {
		s.pending = make(map[int64]chan rpcResponseEnvelope)
	}
	s.pending[id] = ch
	s.pendingMu.Unlock()

	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}

	deadline := time.Now().Add(timeout)
	if err := s.writeJSONWithTimeout(method, payload, timeout); err != nil {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return err
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return fmt.Errorf("%s timed out", method)
	}

	timer := time.NewTimer(remaining)
	defer timer.Stop()
	ctxDone := s.contextDone()
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("%s", strings.TrimSpace(resp.Error.Message))
		}
		if out != nil {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		return nil
	case <-ctxDone:
		return s.contextErr()
	case <-timer.C:
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return fmt.Errorf("%s timed out", method)
	}
}

func (s *appServerSession) writeJSONWithTimeout(method string, v any, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() {
		done <- s.writeJSON(v)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	ctxDone := s.contextDone()
	select {
	case err := <-done:
		return err
	case <-ctxDone:
		return s.contextErr()
	case <-timer.C:
		err := fmt.Errorf("%s write timed out", method)
		slog.Warn("codex app-server write timed out, closing session", "method", method, "timeout", timeout)
		s.abortTransport()
		return err
	}
}

func (s *appServerSession) contextDone() <-chan struct{} {
	if s.ctx == nil {
		return nil
	}
	return s.ctx.Done()
}

func (s *appServerSession) contextErr() error {
	if s.ctx == nil {
		return context.Canceled
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

func (s *appServerSession) abortTransport() {
	s.alive.Store(false)
	if s.cancel != nil {
		s.cancel()
	}

	s.procMu.Lock()
	if s.cmd != nil && s.cmd.Process != nil {
		if err := forceKillCmd(s.cmd); err != nil {
			slog.Warn("codex app-server: abort process tree failed", "error", err)
		}
	}
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	s.procMu.Unlock()
}

func (s *appServerSession) notify(method string, params any) error {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		payload["params"] = params
	}
	return s.writeJSON(payload)
}

func (s *appServerSession) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("codex app-server encode: %w", err)
	}

	s.procMu.Lock()
	stdin := s.stdin
	s.procMu.Unlock()
	if stdin == nil {
		return fmt.Errorf("codex app-server connection is closed")
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := stdin.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("codex app-server write: %w", err)
	}
	return nil
}
