package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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

// TapResponse is the answer to one tool call: the tool's text, or its error text with IsError.
type TapResponse struct {
	Text    string `json:"text"`
	IsError bool   `json:"is_error,omitempty"`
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
	Caller TapResult       // the calling session, resolved by the bridge
	Tool   string          // the tool's name
	Args   json.RawMessage // the arguments as the CLI sent them; nil when it sent none
	Server *APIServer      // hosting bridge API server (nil in unit tests without a server)
}

// TapTool is one bridge tool: what the CLIs list, and what the bridge does when it is called.
type TapTool struct {
	Name        string
	Description string
	InputSchema map[string]any // JSON Schema of the arguments; nil means no arguments
	// Probe marks a tool that only reports bridge state. A session mounts the bridge's MCP
	// server outside a channel folder only when a tool that is not a probe exists.
	Probe bool
	// Enabled, when non-nil, gates whether the tool is currently active and listed by MCP.
	Enabled func() bool
	// Approval says whether this call needs the user's approval, and what it is about to do
	// (one line, shown on the permission prompt). Nil means the tool never asks.
	Approval func(args json.RawMessage) (what string, ask bool)
	// Ask, when set, is used instead of Approval. It also sees the caller, and can insist on a
	// card in a session that would otherwise approve at once (TapInsist).
	Ask func(call TapCall) (what string, ask bool, insist TapInsist)
	// NativeIn lists the agents (core Agent.Name) that have this feature built in. The tool is
	// not listed for their sessions and a call from them is refused: they use their own.
	NativeIn []string
	// Handle runs the call and returns its text result.
	Handle func(ctx context.Context, call TapCall) (string, error)
}

// TapInsist says how hard a bridge tool asks for approval.
type TapInsist int

const (
	// TapInsistNone: the usual flow; an approve-all mode or "allow all" answers at once.
	TapInsistNone TapInsist = iota
	// TapInsistOverMode: show the card even in an approve-all permission mode; the user's own
	// "allow all for this session" still answers at once.
	TapInsistOverMode
	// TapInsistAlways: show the card even after "allow all for this session".
	TapInsistAlways
)

// permissionAutoApproves decides whether a permission request is answered without a card: the
// user's "allow all for this session" or an approve-all mode answers it, unless a bridge tool
// insists (TapInsist).
func permissionAutoApproves(sessionAllowed, modeApproves bool, insist TapInsist) bool {
	switch insist {
	case TapInsistOverMode:
		return sessionAllowed
	case TapInsistAlways:
		return false
	}
	return sessionAllowed || modeApproves
}

// tapToolFor reports whether t is offered to a session of the given agent.
func tapToolFor(t TapTool, agent string) bool {
	for _, a := range t.NativeIn {
		if a == agent {
			return false
		}
	}
	return true
}

// TapToolsFor returns the enabled tools offered to a session of the given agent ("" = any).
func TapToolsFor(agent string) []TapTool {
	var out []TapTool
	for _, t := range TapToolsEnabled() {
		if agent == "" || tapToolFor(t, agent) {
			out = append(out, t)
		}
	}
	return out
}

var (
	tapToolsMu sync.RWMutex
	tapTools   = map[string]TapTool{}
)

// RegisterTapTool adds a bridge tool. Call it from an init function in the tool's own file. It
// panics on a tool without a name or handler and on a name registered twice, so a clash between
// two lines shows at startup.
func RegisterTapTool(t TapTool) {
	if t.Name == "" || t.Handle == nil {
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

// TapToolsEnabled returns the registered bridge tools whose Enabled check (if any) passes.
func TapToolsEnabled() []TapTool {
	var out []TapTool
	for _, t := range TapTools() {
		if t.Enabled == nil || t.Enabled() {
			out = append(out, t)
		}
	}
	return out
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
	if tool.Enabled != nil && !tool.Enabled() {
		apiJSON(w, http.StatusOK, TapResponse{Text: tool.Name + " is not enabled", IsError: true})
		return
	}
	if e.agent != nil && !tapToolFor(tool, e.agent.Name()) {
		apiJSON(w, http.StatusOK, TapResponse{Text: tool.Name + " is not offered to " + e.agent.Name() + ": it has this feature built in", IsError: true})
		return
	}
	call := TapCall{Caller: tapCaller(e, req.SessionKey), Tool: req.Tool, Args: req.Args, Server: s}
	slog.Info("bridge tool call", "project", call.Caller.Project, "session", call.Caller.SessionKey,
		"platform", call.Caller.Platform, "channel", call.Caller.Channel, "tool", req.Tool, "args", string(req.Args))
	text, err := runTapTool(r.Context(), e, tool, call)
	if err != nil {
		slog.Info("bridge tool call failed", "session", call.Caller.SessionKey, "tool", req.Tool, "error", err)
		apiJSON(w, http.StatusOK, TapResponse{Text: err.Error(), IsError: true})
		return
	}
	apiJSON(w, http.StatusOK, TapResponse{Text: text})
}

// runTapTool asks for the user's approval when the tool wants it, then runs the handler.
func runTapTool(ctx context.Context, e *Engine, tool TapTool, call TapCall) (string, error) {
	what, ask, insist := "", false, TapInsistNone
	switch {
	case tool.Ask != nil:
		what, ask, insist = tool.Ask(call)
	case tool.Approval != nil:
		what, ask = tool.Approval(call.Args)
	}
	if ask {
		if err := askTapApproval(ctx, e, call, what, insist); err != nil {
			return "", err
		}
	}
	return tool.Handle(ctx, call)
}

func (s *APIServer) handleTapTools(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	type mcpTool struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	}
	// The caller's project (mcp-tap sends it) decides the agent: a tool the agent has built in
	// is not listed (TapTool.NativeIn).
	agent := ""
	if project := strings.TrimSpace(r.URL.Query().Get("project")); project != "" {
		if e, err := s.engineFor(project); err == nil && e.agent != nil {
			agent = e.agent.Name()
		}
	}
	tools := TapToolsFor(agent)
	out := make([]mcpTool, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, mcpTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	apiJSON(w, http.StatusOK, map[string]any{"tools": out})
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
	if mode := channelAccessMode(e, e.agent, sessionKey); mode != "" {
		res.Mode = mode
	} else if mode := agentOwnMode(e.agent); mode != "" {
		res.Mode = mode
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

// askTapApproval asks the user about one tool call through the session's running turn and waits
// for the answer. It returns nil only on "allow".
func askTapApproval(ctx context.Context, e *Engine, call TapCall, what string, insist TapInsist) error {
	sessionKey := call.Caller.SessionKey
	e.interactiveMu.Lock()
	state := e.interactiveStates[e.interactiveKeyForSessionKeyLocked(sessionKey)]
	e.interactiveMu.Unlock()
	var line *tapAskLine
	if state != nil {
		state.mu.Lock()
		line = state.tapAsks
		state.mu.Unlock()
	}
	if line == nil {
		return fmt.Errorf("%s needs the user's approval, and this session has no running turn to ask in", call.Tool)
	}

	var raw map[string]any
	_ = json.Unmarshal(call.Args, &raw)
	if strings.TrimSpace(what) == "" {
		what = string(call.Args)
	}
	id := fmt.Sprintf("%s%d", tapRequestPrefix, tapRequestSeq.Add(1))
	answer := make(chan PermissionResult, 1)
	tapWaiters.Store(id, answer)
	defer tapWaiters.Delete(id)

	closed := errors.New("the turn ended before the user answered")
	select {
	case line.ch <- Event{Type: EventPermissionRequest, RequestID: id, ToolName: call.Tool, ToolInput: what, ToolInputRaw: raw, PermissionInsist: insist}:
	case <-line.done:
		return closed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case result := <-answer:
		if strings.EqualFold(strings.TrimSpace(result.Behavior), "allow") {
			return nil
		}
		if msg := strings.TrimSpace(result.Message); msg != "" {
			return errors.New(msg)
		}
		return errTapDenied
	case <-line.done:
		return closed
	case <-ctx.Done():
		return ctx.Err()
	}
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
