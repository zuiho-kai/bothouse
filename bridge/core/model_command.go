package core

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"strings"
	"time"
)

// maomao fork: agents switch their own model / reasoning effort. When the user asks ("换成
// opus5.5", "推理强度调到 high"), the agent itself runs `cc-connect model list` / `model set …`
// (see AgentSystemPrompt and cmd/cc-connect/model.go). The agent is mid-turn when it calls, so the
// switch is queued and applied right before the session's next turn starts.
// Model IDs must come from the backend catalog; the agent handles natural language.

var effortWords = map[string]string{
	"超高": "xhigh", "极高": "max", "最高": "max", "最强": "max", "最低": "low",
	"中等": "medium", "中档": "medium", "中": "medium", "高档": "high", "高": "high", "调高": "high",
	"低档": "low", "低": "low", "调低": "low",
}

func normEffort(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if v, ok := effortWords[s]; ok {
		return v
	}
	return s
}

func normModelKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// resolveModelQuery picks the model to switch to. An advertised ID (or its alias, any case) is
// used as listed. Any other ID is passed to the backend as typed (#2343): backends name new models
// before each agent's catalog code learns them, and requiring a catalog entry meant every new model
// needed its own adapter fix. Only a display name (with spaces, "Gemini 4 Neon") is refused, with
// the catalog as candidates: the agent's model-switch skill picks the ID, the bridge never guesses.
func resolveModelQuery(query string, options []ModelOption) (string, []ModelOption) {
	query = strings.TrimSpace(query)
	for _, option := range options {
		if query == option.Name {
			return option.Name, nil
		}
	}
	for _, option := range options {
		if strings.EqualFold(query, option.Name) || option.Alias != "" && strings.EqualFold(query, option.Alias) {
			return option.Name, nil
		}
	}
	if query == "" || LooksLikeDisplayName(query) {
		return "", options
	}
	return query, nil
}

// modelListed: model is one of the advertised IDs.
func modelListed(model string, options []ModelOption) bool {
	for _, option := range options {
		if option.Name == model {
			return true
		}
	}
	return false
}

// effortVariant finds the model whose name is current with its effort level swapped, for agents
// that encode effort in the model id (Gemini "-medium", Cursor "effort=high").
func effortVariant(current, effort string, options []ModelOption) string {
	re := regexp.MustCompile(`(?i)(xhigh|low|medium|high|max)`)
	if !re.MatchString(current) {
		return ""
	}
	want := normModelKey(re.ReplaceAllString(current, effort))
	for _, o := range options {
		if normModelKey(o.Name) == want {
			return o.Name
		}
	}
	return ""
}

func modelOf(agent Agent) string {
	if s, ok := agent.(ModelSwitcher); ok {
		if m := s.GetModel(); m != "" {
			return m
		}
	}
	return "默认模型"
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// --- queued switches requested by the agent itself ---

type pendingModelSwitch struct {
	Model    string    `json:"model,omitempty"`
	Effort   string    `json:"effort,omitempty"`
	Auto     bool      `json:"auto,omitempty"`
	Dropped  bool      `json:"dropped,omitempty"` // auto already deleted a saved pick: recycle on apply
	QueuedAt time.Time `json:"queued_at,omitzero"`
}

// ModelStatus is what `cc-connect model list` shows the agent.
type ModelStatus struct {
	Agent         string        `json:"agent"`
	Model         string        `json:"model"`
	Source        string        `json:"source,omitempty"` // local_session means catalog/switch state is unavailable
	Effort        string        `json:"effort,omitempty"`
	Models        []ModelOption `json:"models"`
	Efforts       []string      `json:"efforts,omitempty"`
	EffortInModel bool          `json:"effort_in_model,omitempty"` // effort is chosen by picking a model variant
	AutoChat      string        `json:"auto_chat,omitempty"`
	AutoTask      string        `json:"auto_task,omitempty"`
	AutoPaused    bool          `json:"auto_paused,omitempty"` // a hand-picked model is holding off auto switching
	// TierLead / TierWork / TierHard: the role's dispatch tiers (SetDispatchTiers). TierHard set
	// means th give must name the task ordinary or hard.
	TierLead string `json:"tier_lead,omitempty"`
	TierWork string `json:"tier_work,omitempty"`
	TierHard string `json:"tier_hard,omitempty"`
	Pending       string        `json:"pending,omitempty"`
}

func (e *Engine) ModelStatus(ctx context.Context, sessionKey string) ModelStatus {
	agent, _ := e.sessionContextForKey(sessionKey)
	st := ModelStatus{Agent: agent.Name(), Model: modelOf(agent)}
	if sw, ok := agent.(ModelSwitcher); ok {
		st.Models = sw.AvailableModels(ctx)
		st.Model = modelOf(agent) // ACP agents learn the current model while listing
	}
	if rs, ok := agent.(ReasoningEffortSwitcher); ok {
		st.Effort = e.sessionEffortFor(sessionKey, agent)
		st.Efforts = rs.AvailableReasoningEfforts()
	}
	if model := e.currentSessionModel(sessionKey, agent); model != "" {
		st.Model = model
	}
	if len(st.Efforts) == 0 && effortVariant(st.Model, "high", st.Models) != "" {
		st.EffortInModel = true
	}
	if t := e.tiers; t != nil {
		st.AutoChat, st.AutoTask = t.chatModel, t.taskModel
		st.AutoPaused = t.manual(e.interactiveKeyForSessionKey(sessionKey), time.Now())
	}
	if d := e.dispatchMode.tiers; d.hard != "" {
		own := modelOf(agent)
		st.TierLead, st.TierWork, st.TierHard = firstNonEmpty(d.lead, own), firstNonEmpty(d.work, own), d.hard
	}
	e.modelSwitchMu.Lock()
	if p, ok := e.pendingSwitch[sessionKey]; ok {
		st.Pending = strings.TrimSpace(fmt.Sprintf("%s %s", p.Model, p.Effort))
		if p.Auto {
			st.Pending = "auto"
		}
	}
	e.modelSwitchMu.Unlock()
	return st
}

// Snapshot the current channel's session before querying runtime metadata;
// agent getters may perform I/O and must not hold engine/state locks.
func (e *Engine) liveModelSession(sessionKey string) AgentSession {
	key := e.interactiveKeyForSessionKey(sessionKey)
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	var session AgentSession
	if state != nil {
		state.mu.Lock()
		session = state.agentSession
		state.mu.Unlock()
	}
	return session
}

func (e *Engine) currentSessionModel(sessionKey string, agent Agent) string {
	session := e.liveModelSession(sessionKey)
	// Keep the catalog ID intact (some agents use JSON-array IDs). Footer
	// display normalization would prevent matching the current catalog option.
	if getter, ok := session.(interface{ GetModel() string }); ok {
		if model := strings.TrimSpace(getter.GetModel()); model != "" {
			return model
		}
	}
	if model := e.sessionModelFor(sessionKey); model != "" {
		return model
	}
	return modelOf(agent)
}

// ModelSwitchResult tells the agent what was queued, or why not.
type ModelSwitchResult struct {
	OK         bool          `json:"ok"`
	Model      string        `json:"model,omitempty"`
	Effort     string        `json:"effort,omitempty"`
	Message    string        `json:"message"`
	Candidates []ModelOption `json:"candidates,omitempty"`
}

// QueueModelSwitch validates the request and queues it for the session's next turn.
func (e *Engine) QueueModelSwitch(ctx context.Context, sessionKey, model, effort string, auto bool) ModelSwitchResult {
	agent, _ := e.sessionContextForKey(sessionKey)
	if auto {
		// auto also drops a hand-picked model saved for this session: without that the
		// pick stays forever, and team workspaces skip the per-task route. Drop it now, not
		// on the next user message: timer-started workspace turns can use the selection
		// before applying the queue. The live process is recycled before its next turn.
		if err := e.queueSwitch(sessionKey, pendingModelSwitch{Auto: true}); err != nil {
			return ModelSwitchResult{Message: err.Error()}
		}
		if e.tiers == nil {
			return ModelSwitchResult{OK: true, Message: "from the next message the hand-picked model is dropped: back to this bot's default model (team workspaces: picked per task)"}
		}
		return ModelSwitchResult{OK: true, Message: fmt.Sprintf("from the next message, models are picked automatically again: chat %s, task %s", e.tiers.chatModel, e.tiers.taskModel)}
	}
	p, res := e.resolveModelSwitch(ctx, sessionKey, agent, model, effort)
	if !res.OK {
		return res
	}
	if err := e.queueSwitch(sessionKey, p); err != nil {
		return ModelSwitchResult{Message: err.Error()}
	}
	note := res.Message
	res.Message = "queued: takes effect from the user's next message (the conversation is kept)"
	if note != "" {
		res.Message += "; " + note
	}
	return res
}

// resolveModelSwitch checks a hand-picked model/effort against the session's agent and returns the
// request to queue (res.OK) or why not. It queues nothing (QueueModelSwitch, QueueHandoffModelSwitch).
func (e *Engine) resolveModelSwitch(ctx context.Context, sessionKey string, agent Agent, model, effort string) (pendingModelSwitch, ModelSwitchResult) {
	sw, canModel := agent.(ModelSwitcher)
	var options []ModelOption
	if canModel {
		options = sw.AvailableModels(ctx)
	}
	current := e.currentSessionModel(sessionKey, agent)
	target := ""
	unlisted := false
	if model = strings.TrimSpace(model); model != "" {
		if aliased, ok := configuredModelAlias(model); ok {
			model = aliased
		}
		if !canModel {
			return pendingModelSwitch{}, ModelSwitchResult{Message: "this agent cannot switch models"}
		}
		var cands []ModelOption
		target, cands = resolveModelQuery(model, options)
		if target == "" {
			if len(cands) == 0 {
				return pendingModelSwitch{}, ModelSwitchResult{Message: fmt.Sprintf("%q looks like a display name, not a model ID (IDs have no spaces); give the backend's model ID", model)}
			}
			return pendingModelSwitch{}, ModelSwitchResult{Message: fmt.Sprintf("%q looks like a display name, not a model ID; pick an exact id from candidates (or ask the user)", model), Candidates: cands}
		}
		unlisted = !modelListed(target, options)
		if unlisted {
			if detail, missing := upstreamLacksModel(ctx, agent, target); missing {
				return pendingModelSwitch{}, ModelSwitchResult{Message: fmt.Sprintf("the upstream has no model %q, not switched (available: %s); upstream said: %s", target, modelOptionNames(options), detail)}
			}
		}
	}
	eff := ""
	if effort = normEffort(effort); effort != "" {
		rs, ok := agent.(ReasoningEffortSwitcher)
		var levels []string
		if ok {
			levels = rs.AvailableReasoningEfforts()
		}
		switch {
		case ok && (containsFold(levels, effort) || len(levels) == 0 && agent.Name() != "acp"):
			eff = effort
		default:
			base := target
			if base == "" {
				base = current
			}
			if v := effortVariant(base, effort, options); v != "" {
				target = v // effort is part of the model id (Gemini "-high", Cursor "effort=high")
			} else if len(levels) > 0 {
				return pendingModelSwitch{}, ModelSwitchResult{Message: "supported reasoning efforts: " + strings.Join(levels, ", ")}
			} else {
				return pendingModelSwitch{}, ModelSwitchResult{Message: "this agent has no separate reasoning effort setting; switch to a model variant that carries the level instead"}
			}
		}
	}
	if target == "" && eff == "" {
		return pendingModelSwitch{}, ModelSwitchResult{Message: "nothing to change: give a model and/or --effort"}
	}
	res := ModelSwitchResult{OK: true, Model: target, Effort: eff}
	if unlisted {
		res.Message = unlistedModelNote
	}
	return pendingModelSwitch{Model: target, Effort: eff}, res
}

// unlistedModelNote tells the agent a custom ID went through unchecked.
const unlistedModelNote = "not in this backend's model list: passed to it as typed; if the backend rejects the ID, the next turn reports its error"

func (e *Engine) queueSwitch(key string, p pendingModelSwitch) error {
	e.modelSwitchMu.Lock()
	defer e.modelSwitchMu.Unlock()
	pending := maps.Clone(e.pendingSwitch)
	if pending == nil {
		pending = make(map[string]pendingModelSwitch)
	}
	p.Dropped = p.Auto && pending[key].Dropped
	p.QueuedAt = time.Now()
	pending[key] = p
	if _, err := e.updateSessionModelState(key, sessionModelSelection{}, p.Auto, pending); err != nil {
		return err
	}
	e.pendingSwitch = pending
	slog.Info("model switch queued", "session", key, "model", p.Model, "effort", p.Effort, "auto", p.Auto)
	return nil
}

// applyPendingSwitch runs before an idle turn starts. keys: the session's interactive key and
// its session key (CC_SESSION_KEY may be either).
func (e *Engine) applyPendingSwitch(interactiveKey string, keys ...string) {
	agent, _ := e.sessionContextForKey(interactiveKey)
	if len(keys) > 0 {
		agent, _ = e.sessionContextForKey(keys[len(keys)-1])
	}
	_ = e.applyPendingSwitchOnAgent(agent, interactiveKey, keys...)
}

func (e *Engine) applyPendingSwitchOnAgent(agent Agent, interactiveKey string, keys ...string) error {
	e.modelSwitchMu.Lock()
	var p pendingModelSwitch
	scopeKey := ""
	var pending map[string]pendingModelSwitch
	for _, k := range append([]string{interactiveKey}, keys...) {
		if v, ok := e.pendingSwitch[k]; ok {
			p, scopeKey = v, k
			if pending == nil {
				pending = maps.Clone(e.pendingSwitch)
			}
			delete(pending, k)
		}
	}
	if scopeKey == "" {
		e.modelSwitchMu.Unlock()
		return nil
	}
	// Startup uses CC_SESSION_KEY. An interactive key can include a directory
	// prefix, so apply requests made with that alias to the execution key.
	selectionKey := scopeKey
	if scopeKey == interactiveKey {
		for _, key := range keys {
			if key != "" {
				selectionKey = key
			}
		}
	}
	cleared, err := e.updateSessionModelState(selectionKey, sessionModelSelection{Model: p.Model, Effort: p.Effort}, p.Auto, pending)
	if err != nil {
		e.modelSwitchMu.Unlock()
		return err
	}
	e.pendingSwitch = pending
	e.modelSwitchMu.Unlock()
	if e.tiers != nil {
		if p.Auto {
			e.tiers.clearManual(interactiveKey)
		} else {
			e.tiers.setManual(interactiveKey, manualTierHold)
		}
	}
	if p.Auto && !cleared && !p.Dropped {
		return nil
	}
	// Only the addressed live process is recycled; its saved native ID and
	// conversation history survive. Shared agent/config defaults are untouched.
	e.cleanupInteractiveState(interactiveKey, nil)
	_, sessions := e.sessionContextForKey(scopeKey)
	sessions.Save()
	e.capacityRecover("model switch applied")
	slog.Info("model switch applied", "session", scopeKey, "model", p.Model, "effort", p.Effort)
	return nil
}
