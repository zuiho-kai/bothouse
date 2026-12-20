package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// /tap: every call of a bridge tool (the MCP server `bothouse mcp-tap`, package scope) comes
// through here. The bridge records which project, session and channel used which tool, asks the
// user when the tool says the call needs approval, then runs the tool's handler.
//
// A tool is one RegisterTapTool call in its own file (api_tap_<line>.go). Approval is the
// engine's existing permission flow (onTurnPermissionRequest, handlePendingPermission); this file
// only carries a /tap call into the running turn and its answer back.

// TapProbeTool is the bridge's own probe: who is calling and which folders the bridge holds.
const TapProbeTool = "bothouse_whoami"

// TapRequest is one bridge tool call, as `bothouse mcp-tap` sends it.
type TapRequest struct {
	Project    string          `json:"project"`
	SessionKey string          `json:"session_key"`
	Tool       string          `json:"tool"`
	Args       json.RawMessage `json:"args,omitempty"` // the tool's arguments, a JSON object, unchanged
}

// TapContent is one MCP content block returned by a bridge tool call.
type TapContent = MCPContent

// TapResponse is the answer to one tool call: the tool's text/content blocks, or its error text with IsError.
type TapResponse struct {
	Text    string       `json:"text"`
	Content []TapContent `json:"content,omitempty"`
	IsError bool         `json:"is_error,omitempty"`
}

// TapResult is who called and the folder rules the bridge holds for that session.
type TapResult struct {
	Project    string   `json:"project"`
	SessionKey string   `json:"session_key"`
	Platform   string   `json:"platform,omitempty"`
	Channel    string   `json:"channel,omitempty"`
	WorkDir    string   `json:"work_dir,omitempty"`
	AddDirs    []string `json:"add_dirs,omitempty"`
	Mode       string   `json:"mode,omitempty"`
}

// TapCall is one tool call as its handler gets it.
type TapCall struct {
	Caller  TapResult       // the calling session, resolved by the bridge
	Tool    string          // the tool's name
	Args    json.RawMessage // the arguments as the CLI sent them; nil when it sent none
	Engine  *Engine         // engine handling this call (nil in standalone unit tests)
	DataDir string          // bridge data directory for per-instance state
}

// TapTool is one bridge tool: what the CLIs list, and what the bridge does when it is called.
type TapTool struct {
	Name        string
	Description string
	InputSchema map[string]any // JSON Schema of the arguments; nil means no arguments
	// Probe marks a tool that only reports bridge state. A session mounts the bridge's MCP
	// server outside a channel folder only when a tool that is not a probe exists.
	Probe bool
	// DesktopOnly restricts this tool to desktop-app runs (IsDesktop()).
	DesktopOnly bool
	// ExcludeCLIs lists CLI adapter names (e.g. "codex") that must not see this tool because they
	// provide native support.
	ExcludeCLIs []string
	// Enabled, when non-nil and returning false, hides this tool (e.g. computer use before the
	// user installed its driver, #2989).
	Enabled func() bool
	// Approval says whether this call needs the user's approval, and what it is about to do
	// (one line, shown on the permission prompt). Nil means the tool never asks.
	Approval func(args json.RawMessage) (what string, ask bool)
	// AlwaysAsk, when non-nil and returning true, forces the prompt even if session-wide
	// auto-approval is active.
	AlwaysAsk func(args json.RawMessage) bool
	// Handle runs the call and returns its text result.
	Handle func(ctx context.Context, call TapCall) (string, error)
	// HandleContent is an optional rich-content variant of Handle (e.g. returning images + text).
	HandleContent func(ctx context.Context, call TapCall) ([]TapContent, error)
}

var (
	tapToolsMu sync.RWMutex
	tapTools   = map[string]TapTool{}
)

// RegisterTapTool adds a bridge tool. Call it from an init function in the tool's own file. It
// panics on a tool without a name or handler and on a name registered twice, so a clash between
// two lines shows at startup.
func RegisterTapTool(t TapTool) {
	if t.Name == "" || (t.Handle == nil && t.HandleContent == nil) {
		panic("core: RegisterTapTool needs a name and a handler")
	}
	tapToolsMu.Lock()
	defer tapToolsMu.Unlock()
	if _, dup := tapTools[t.Name]; dup {
		panic("core: bridge tool registered twice: " + t.Name)
	}
	tapTools[t.Name] = t
}

// TapTools returns the registered bridge tools, sorted by name.
func TapTools() []TapTool {
	tapToolsMu.RLock()
	defer tapToolsMu.RUnlock()
	out := make([]TapTool, 0, len(tapTools))
	for _, t := range tapTools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// CheckTapToolAvailable is the single gating check shared by mount, MCP listing/dispatch,
// and /tap execution.
func CheckTapToolAvailable(t TapTool, cli string, desktop bool) error {
	if t.DesktopOnly && !desktop {
		return ErrDesktopRequired
	}
	if t.Enabled != nil && !t.Enabled() {
		return fmt.Errorf("bridge tool %s is not enabled", t.Name)
	}
	if cli != "" && slices.Contains(t.ExcludeCLIs, cli) {
		return fmt.Errorf("bridge tool %s is disabled for %s (use native capability)", t.Name, cli)
	}
	return nil
}

// TapToolAvailable reports whether t should be offered to cli under desktop mode.
func TapToolAvailable(t TapTool, cli string, desktop bool) bool {
	return CheckTapToolAvailable(t, cli, desktop) == nil
}

// TapToolsFor returns registered bridge tools available to cli under desktop mode.
func TapToolsFor(cli string, desktop bool) []TapTool {
	all := TapTools()
	out := make([]TapTool, 0, len(all))
	for _, t := range all {
		if TapToolAvailable(t, cli, desktop) {
			out = append(out, t)
		}
	}
	return out
}

// HasTapToolsFor reports whether any non-probe bridge tool is available to cli under desktop mode.
func HasTapToolsFor(cli string, desktop bool) bool {
	for _, t := range TapToolsFor(cli, desktop) {
		if !t.Probe {
			return true
		}
	}
	return false
}

func tapTool(name string) (TapTool, bool) {
	tapToolsMu.RLock()
	defer tapToolsMu.RUnlock()
	t, ok := tapTools[name]
	return t, ok
}

func init() {
	RegisterTapTool(TapTool{
		Name:        TapProbeTool,
		Description: "Show which bothouse project, session and channel this session belongs to, and the folders the bridge has set for it.",
		Probe:       true,
		Handle: func(_ context.Context, call TapCall) (string, error) {
			out, err := json.MarshalIndent(call.Caller, "", "  ")
			return string(out), err
		},
	})
}

func (s *APIServer) handleTap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req TapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.SessionKey = strings.TrimSpace(req.SessionKey)
	if req.SessionKey == "" {
		http.Error(w, "session_key is required", http.StatusBadRequest)
		return
	}
	e, err := s.engineFor(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tool, ok := tapTool(req.Tool)
	if !ok {
		http.Error(w, "unknown tool: "+req.Tool, http.StatusBadRequest)
		return
	}
	call := TapCall{Caller: tapCaller(e, req.SessionKey), Tool: req.Tool, Args: req.Args, Engine: e, DataDir: s.dataDir}
	argsForLog := string(req.Args)
	if req.Tool == "propose_work" || req.Tool == "follow_work" {
		argsForLog = "[private proposal]"
	}
	slog.Info("bridge tool call", "project", call.Caller.Project, "session", call.Caller.SessionKey,
		"platform", call.Caller.Platform, "channel", call.Caller.Channel, "tool", req.Tool, "args", argsForLog)
	resp, err := runTapToolContent(r.Context(), e, tool, call)
	if err != nil {
		slog.Info("bridge tool call failed", "session", call.Caller.SessionKey, "tool", req.Tool, "error", err)
		apiJSON(w, http.StatusOK, TapResponse{Text: err.Error(), IsError: true})
		return
	}
	apiJSON(w, http.StatusOK, resp)
}

// runTapTool asks for the user's approval when the tool wants it, then runs the handler.
func runTapTool(ctx context.Context, e *Engine, tool TapTool, call TapCall) (string, error) {
	resp, err := runTapToolContent(ctx, e, tool, call)
	if err != nil {
		return "", err
	}
	return resp.Text, nil
}

func runTapToolContent(ctx context.Context, e *Engine, tool TapTool, call TapCall) (TapResponse, error) {
	if call.Engine == nil && e != nil {
		call.Engine = e
	}
	cli := ""
	if e != nil && e.agent != nil {
		cli = e.agent.Name()
	}
	if err := CheckTapToolAvailable(tool, cli, IsDesktop()); err != nil {
		return TapResponse{}, err
	}
	if tool.Approval != nil {
		if what, ask := tool.Approval(call.Args); ask {
			alwaysAsk := tool.AlwaysAsk != nil && tool.AlwaysAsk(call.Args)
			if err := askTapApproval(ctx, e, call, what, alwaysAsk); err != nil {
				return TapResponse{}, err
			}
		}
	}
	if tool.HandleContent != nil {
		blocks, err := tool.HandleContent(ctx, call)
		if err != nil {
			return TapResponse{}, err
		}
		var texts []string
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		}
		return TapResponse{Text: strings.Join(texts, "\n"), Content: blocks}, nil
	}
	text, err := tool.Handle(ctx, call)
	if err != nil {
		return TapResponse{}, err
	}
	return TapResponse{Text: text}, nil
}

// tapCaller resolves a session key to its project, channel and channel folder.
func tapCaller(e *Engine, sessionKey string) TapResult {
	res := TapResult{Project: e.name, SessionKey: sessionKey, Channel: extractChannelID(sessionKey)}
	if p, _, ok := strings.Cut(sessionKey, ":"); ok {
		res.Platform = p
	}
	e.sendWorkDirMu.RLock()
	poolKey := e.sendWorkDirs[sessionKey]
	e.sendWorkDirMu.RUnlock()
	if folder, ok := channelFolderSpec(poolKey); ok {
		res.WorkDir, res.AddDirs = folder.primary, folder.adds
	}
	if ma, ok := e.agent.(interface{ GetMode() string }); ok {
		res.Mode = ma.GetMode()
	}
	return res
}

// ── Approval: a /tap call joins the running turn's permission flow ──────────────────────────
//
// The CLI is inside a tool call, so its turn is running and reading agent events. The call is
// handed to that turn as one more EventPermissionRequest (tapAskLine); the turn shows the usual
// prompt, or answers at once in an approve-all mode. The answer comes back through
// respondTurnPermission like any other, and tapPermissionSession routes it to the waiting call.

// tapAskLine carries bridge tool approval requests into one running turn.
type tapAskLine struct {
	ch   chan Event    // read by the turn's event loop
	done chan struct{} // closed when the turn ends
}

// openTapAsks makes this state's line for the turn that starts now; the turn closes it when it ends.
func (s *interactiveState) openTapAsks() *tapAskLine {
	line := &tapAskLine{ch: make(chan Event), done: make(chan struct{})}
	s.mu.Lock()
	s.tapAsks = line
	s.mu.Unlock()
	return line
}

func (s *interactiveState) closeTapAsks(line *tapAskLine) {
	s.mu.Lock()
	if s.tapAsks == line {
		s.tapAsks = nil
	}
	s.mu.Unlock()
	close(line.done)
}

const tapRequestPrefix = "tap-perm-"

var (
	tapRequestSeq atomic.Int64
	tapWaiters    sync.Map // request id → chan PermissionResult (buffered 1)
)

var errTapDenied = errors.New("the user denied this tool call")

func tapAskLineForSession(e *Engine, sessionKey string) *tapAskLine {
	if e == nil {
		return nil
	}
	e.interactiveMu.Lock()
	state := e.interactiveStates[e.interactiveKeyForSessionKeyLocked(sessionKey)]
	e.interactiveMu.Unlock()
	if state == nil {
		return nil
	}
	state.mu.Lock()
	line := state.tapAsks
	state.mu.Unlock()
	return line
}

// tapTurnInRetiringPeer: the chat's turn runs in a retiring bridge process (#2481 handover). That
// process gave api.sock to the new one, so the turn's /tap calls arrive here while its permission
// flow (tap ask line, pending prompt, the platform's answer) stays there (#3061).
func tapTurnInRetiringPeer(e *Engine, sessionKey string) bool {
	if e == nil || sessionKey == "" {
		return false
	}
	return peerBusyOn(e, sessionKey) || peerBusyOn(e, e.interactiveKeyForSessionKey(sessionKey))
}

func sendTapPermissionEvent(ctx context.Context, line *tapAskLine, ev Event) (PermissionResult, error) {
	answer := make(chan PermissionResult, 1)
	tapWaiters.Store(ev.RequestID, answer)
	defer tapWaiters.Delete(ev.RequestID)

	closed := errors.New("the turn ended before the user answered")
	select {
	case line.ch <- ev:
	case <-line.done:
		return PermissionResult{}, closed
	case <-ctx.Done():
		return PermissionResult{}, ctx.Err()
	}
	select {
	case result := <-answer:
		return result, nil
	case <-line.done:
		return PermissionResult{}, closed
	case <-ctx.Done():
		return PermissionResult{}, ctx.Err()
	}
}

// askTapApproval asks the user about one tool call through the session's running turn and waits
// for the answer. It returns nil only on "allow".
func askTapApproval(ctx context.Context, e *Engine, call TapCall, what string, alwaysAsk bool) error {
	line := tapAskLineForSession(e, call.Caller.SessionKey)
	if line == nil {
		if tapTurnInRetiringPeer(e, call.Caller.SessionKey) {
			return fmt.Errorf("%s needs the user's approval, but this chat's turn is still running in the previous bridge process, "+
				"which is finishing its turns after a bridge update; an approval cannot be asked from here into that turn. "+
				"Do not retry it in this turn: finish this turn without the tool (say what is left), and call it again in the chat's next turn, "+
				"which the new bridge process runs and can ask in", call.Tool)
		}
		return fmt.Errorf("%s needs the user's approval, and this session has no running turn to ask in", call.Tool)
	}

	var raw map[string]any
	_ = json.Unmarshal(call.Args, &raw)
	if strings.TrimSpace(what) == "" {
		what = string(call.Args)
	}
	id := fmt.Sprintf("%s%d", tapRequestPrefix, tapRequestSeq.Add(1))
	ev := Event{Type: EventPermissionRequest, RequestID: id, ToolName: call.Tool, ToolInput: what, ToolInputRaw: raw}
	if alwaysAsk {
		ev.Metadata = map[string]any{MetaAlwaysAskPermission: true}
	}
	result, err := sendTapPermissionEvent(ctx, line, ev)
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(result.Behavior), "allow") {
		return nil
	}
	if msg := strings.TrimSpace(result.Message); msg != "" {
		return errors.New(msg)
	}
	return errTapDenied
}

// askTapQuestion asks the user one interactive question card (SendWithButtons / AskUserQuestion)
// through the running turn, forcing AlwaysAsk so approve-all modes still pause for user input.
func askTapQuestion(ctx context.Context, e *Engine, sessionKey string, q UserQuestion) (string, error) {
	line := tapAskLineForSession(e, sessionKey)
	if line == nil {
		return "", errors.New("this session has no running turn to ask in")
	}
	id := fmt.Sprintf("%s%d", tapRequestPrefix, tapRequestSeq.Add(1))
	result, err := sendTapPermissionEvent(ctx, line, Event{
		Type:      EventPermissionRequest,
		RequestID: id,
		ToolName:  "AskUserQuestion",
		Questions: []UserQuestion{q},
		Metadata:  map[string]any{MetaAlwaysAskPermission: true},
	})
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(strings.TrimSpace(result.Behavior), "allow") {
		if msg := strings.TrimSpace(result.Message); msg != "" {
			return "", errors.New(msg)
		}
		return "", errTapDenied
	}
	answers, _ := result.UpdatedInput["answers"].(map[string]any)
	ans, _ := answers[q.Question].(string)
	return ans, nil
}

// tapPermissionSession returns the session a permission answer goes to: for a bridge tool's
// request, the waiting /tap call; otherwise the agent session itself.
func tapPermissionSession(session AgentSession, requestID string) AgentSession {
	if !strings.HasPrefix(requestID, tapRequestPrefix) {
		return session
	}
	return tapAnswerSession{session}
}

type tapAnswerSession struct{ AgentSession }

func (tapAnswerSession) RespondPermission(requestID string, result PermissionResult) error {
	if ch, ok := tapWaiters.Load(requestID); ok {
		select {
		case ch.(chan PermissionResult) <- result:
		default: // answered already
		}
	}
	return nil
}
