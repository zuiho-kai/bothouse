package core

import (
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// maomao fork: automatic model tiers. The gate tags each message "chat" or "task"; before an
// idle turn starts, the agent switches to the matching model the same way /model does (keep the
// agent session ID, drop the running process, the next turn resumes it with the new model).
// Small talk stays on a fast model and real work gets the stronger one. A task keeps the session
// on the task model for a sticky window, so a back-and-forth about the same work doesn't restart
// the agent on every message.

const (
	tierChat = "chat"
	tierTask = "task"

	defaultTierSticky = 10 * time.Minute
	// manualTierHold: after a chat command picks a model by hand, automatic tiers leave it alone.
	manualTierHold = time.Hour
)

type modelTiers struct {
	chatModel, taskModel   string
	chatEffort, taskEffort string // optional; only applied to agents that support reasoning effort
	sticky                 time.Duration

	mu          sync.Mutex
	lastTask    map[string]time.Time // interactiveKey → last task-tagged message
	manualUntil map[string]time.Time // interactiveKey → hand-picked model wins until then
}

func (t *modelTiers) setManual(key string, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.manualUntil[key] = time.Now().Add(d)
}

func (t *modelTiers) clearManual(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.manualUntil, key)
	delete(t.lastTask, key)
}

func (t *modelTiers) manual(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	until, ok := t.manualUntil[key]
	return ok && now.Before(until)
}

// SetModelTiers enables automatic model selection. Both models are required; otherwise the
// feature stays off. stickyMins <= 0 keeps the default 10 minutes.
func (e *Engine) SetModelTiers(chatModel, taskModel, chatEffort, taskEffort string, stickyMins int) {
	if chatModel == "" || taskModel == "" {
		e.tiers = nil
		return
	}
	sticky := defaultTierSticky
	if stickyMins > 0 {
		sticky = time.Duration(stickyMins) * time.Minute
	}
	e.tiers = &modelTiers{
		chatModel: chatModel, taskModel: taskModel,
		chatEffort: chatEffort, taskEffort: taskEffort,
		sticky: sticky, lastTask: map[string]time.Time{}, manualUntil: map[string]time.Time{},
	}
	slog.Info("model tiers enabled", "chat", chatModel, "task", taskModel,
		"chat_effort", chatEffort, "task_effort", taskEffort, "sticky", sticky)
}

// pick returns the tier this message should run on, or "" to leave the model alone
// (the gate gave no tag).
func (t *modelTiers) pick(key, tag string, now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch tag {
	case tierTask:
		t.lastTask[key] = now
		return tierTask
	case tierChat:
		if last, ok := t.lastTask[key]; ok && now.Sub(last) < t.sticky {
			return tierTask
		}
		return tierChat
	}
	return ""
}

func (t *modelTiers) target(tier string) (model, effort string) {
	if tier == tierTask {
		return t.taskModel, t.taskEffort
	}
	return t.chatModel, t.chatEffort
}

// applyModelTier switches the agent for msg's session to the tier the gate asked for. It must
// only be called when the session is idle: switching drops the running agent process.
func (e *Engine) applyModelTier(p Platform, msg *Message, tag string) {
	t := e.tiers
	if t == nil || tag == "" {
		return
	}
	agent, sessions, interactiveKey, err := e.commandContext(p, msg)
	if err != nil {
		slog.Warn("model tier: no session context", "session", msg.SessionKey, "error", err)
		return
	}
	_, ok := agent.(ModelSwitcher)
	if !ok {
		return
	}
	if t.manual(interactiveKey, time.Now()) {
		return // the user picked a model by hand (see model_command.go)
	}
	tier := t.pick(interactiveKey, tag, time.Now())
	if tier == "" {
		return
	}
	model, effort := t.target(tier)
	if from, ok := switchSessionModel(e, msg.SessionKey, interactiveKey, agent, sessions, model, effort, tier); ok {
		slog.Info("model tier switch", "session", msg.SessionKey, "tag", tag, "tier", tier,
			"from", from, "to", model, "effort", effort)
	}
}

// switchSessionModel puts sessionKey on model the way /model does; the session must be idle.
// ok is false when it already runs on model or the switch failed.
func switchSessionModel(e *Engine, sessionKey, interactiveKey string, agent Agent, sessions *SessionManager, model, effort, tier string) (from string, ok bool) {
	from = e.currentSessionModel(sessionKey, agent)
	if from == model && (effort == "" || e.sessionEffortFor(sessionKey, agent) == effort) {
		return from, false
	}
	// Tier-tagged: the selection follows the tier config (see sessionModelSelection.Tier).
	if _, err := e.updateSessionModelState(sessionKey, sessionModelSelection{Model: model, Effort: effort, Tier: tier}, false, nil); err != nil {
		slog.Warn("model tier: switch failed", "session", sessionKey, "error", err)
		return from, false
	}
	// Same as /model: the next StartSession uses --resume <id> with the new model, so the CLI
	// restores the conversation natively.
	e.cleanupInteractiveState(interactiveKey)
	sessions.Save()
	return from, true
}

// defaultAcceptModels is the order a workspace handback is accepted on when [team_review]
// accept_models is not set (user 12-05「现在验收优先改成claude-mythos-5-2-，没有才fable」).
var defaultAcceptModels = []string{"claude-mythos-5-2", "claude-fable-5-2"}

var acceptModelOrder atomic.Pointer[[]string]

// SetAcceptModels sets the accept order from [team_review] accept_models; empty keeps the default.
func SetAcceptModels(models []string) {
	var out []string
	for _, m := range models {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		acceptModelOrder.Store(nil)
		return
	}
	acceptModelOrder.Store(&out)
}

func acceptModels() []string {
	if p := acceptModelOrder.Load(); p != nil {
		return *p
	}
	return defaultAcceptModels
}

// acceptModelFor is the model a role's chat session accepts a workspace handback on: the first
// model of the accept order this role's backend offers and whose last call did not just fail
// (user 12-05「现在验收优先改成claude-mythos-5-2-，没有才fable」). A backend that offers none of
// them (Codex, DeepSeek...) keeps #2371 (tiers.acceptModel).
func acceptModelFor(e *Engine, item *teamTaskBoardItem, worker string) string {
	ms, ok := e.agent.(ModelSwitcher)
	if !ok {
		if e.tiers == nil {
			return ""
		}
		return e.tiers.acceptModel(e.agent, item, worker)
	}
	firstOffered := ""
	for _, m := range acceptModels() {
		if offered, _ := agentModelOffer(ms, m); !offered {
			continue
		}
		if firstOffered == "" {
			firstOffered = m
		}
		if !acceptModelDown(e, m) {
			return m
		}
	}
	if firstOffered != "" {
		// Every offered accept model recently failed. Try the first again rather than
		// silently dropping to the role's own model: its quota may be back.
		return firstOffered
	}
	if e.tiers == nil {
		return ""
	}
	return e.tiers.acceptModel(e.agent, item, worker)
}

// acceptModelDown reports whether model's last acceptance call failed recently.
func acceptModelDown(e *Engine, model string) bool {
	state := acceptStateFor(e)
	state.mu.Lock()
	defer state.mu.Unlock()
	key := strings.ToLower(model)
	until, ok := state.down[key]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(state.down, key)
		return false
	}
	return true
}

// markAcceptModelDown remembers that model cannot serve a call for a while, so the next
// acceptance wake starts on the next model in the order instead of failing again.
func markAcceptModelDown(e *Engine, model string, d time.Duration) {
	if model == "" {
		return
	}
	if d <= 0 {
		d = 10 * time.Minute
	}
	state := acceptStateFor(e)
	state.mu.Lock()
	if state.down == nil {
		state.down = map[string]time.Time{}
	}
	state.down[strings.ToLower(model)] = time.Now().Add(d)
	state.mu.Unlock()
}

// nextAcceptModel is the next model after job.Model in the accept order that the role's backend
// offers, skipping models this wake already tried and models known to be down right now.
func nextAcceptModel(e *Engine, job *TimerJob) string {
	ms, ok := e.agent.(ModelSwitcher)
	if !ok || job == nil {
		return ""
	}
	order := acceptModels()
	start := -1
	for i, m := range order {
		if strings.EqualFold(m, job.Model) {
			start = i
			break
		}
	}
	tried := map[string]bool{strings.ToLower(job.Model): true}
	for _, m := range job.acceptTried {
		tried[strings.ToLower(m)] = true
	}
	for i := start + 1; i < len(order); i++ {
		m := order[i]
		if tried[strings.ToLower(m)] || acceptModelDown(e, m) {
			continue
		}
		if offered, _ := agentModelOffer(ms, m); offered {
			return m
		}
	}
	return ""
}

// acceptModel is the #2371 fallback for a role whose backend offers none of the accept models:
// its chat tier is the light model the user talks to, and it waved bad work through (#2346), so
// the review turn runs on a strong model that is not the one that did the work — the
// [team_review] model of the item's tier when offered, else the task tier; "" when the role has
// no tiers (its one model).
func (t *modelTiers) acceptModel(agent Agent, item *teamTaskBoardItem, worker string) string {
	if t == nil {
		return ""
	}
	var cands []string
	if m := teamReviewModels.Load(); m != nil && item != nil {
		pick := m[0]
		if taskReviewComplex(*item) {
			pick = m[1]
		}
		if pick != "" {
			if ms, ok := agent.(ModelSwitcher); ok {
				if offered, _ := agentModelOffer(ms, pick); offered {
					cands = append(cands, pick)
				}
			}
		}
	}
	cands = append(cands, t.taskModel)
	for _, m := range cands {
		if !strings.EqualFold(m, worker) {
			return m
		}
	}
	return t.taskModel // every strong choice is the worker's model: strong still beats the light one
}

// applyAcceptModel switches the idle chat session of an acceptance wake to job.Model and keeps the
// task tier sticky, so the lead's follow-up with the user stays on it too.
func applyAcceptModel(e *Engine, job *TimerJob, sessionKey, interactiveKey string, agent Agent, sessions *SessionManager) (restore func()) {
	restore = func() {}
	t := e.tiers
	if job.ReportID == "" || job.Model == "" {
		return
	}
	if t == nil {
		return acceptTurnModel(e, job, sessionKey, interactiveKey, agent)
	}
	if _, ok := agent.(ModelSwitcher); !ok || t.manual(interactiveKey, time.Now()) {
		return restore // a model the user picked by hand wins (model_command.go)
	}
	effort := ""
	if job.Model == t.taskModel {
		effort = t.taskEffort
	}
	t.pick(interactiveKey, tierTask, time.Now())
	from, ok := switchSessionModel(e, sessionKey, interactiveKey, agent, sessions, job.Model, effort, tierTask)
	slog.Info("report accept: review turn model", "job", job.ID, "board", job.ReplyBoard, "session", sessionKey,
		"from", from, "model", job.Model, "switched", ok)
	return restore
}

// acceptTurnModel runs one acceptance turn of a role without tiers on job.Model and puts the
// session back on its own model afterwards: the agent process restarts (--resume keeps the
// conversation) before the turn and again after it, the stored model selection is untouched.
func acceptTurnModel(e *Engine, job *TimerJob, sessionKey, interactiveKey string, agent Agent) func() {
	from := e.currentSessionModel(sessionKey, agent)
	if _, ok := agent.(ModelSwitcher); !ok || strings.EqualFold(from, job.Model) {
		slog.Info("report accept: review turn model", "job", job.ID, "board", job.ReplyBoard, "session", sessionKey,
			"from", from, "model", job.Model, "switched", false)
		return func() {}
	}
	e.setTurnModel(interactiveKey, job.Model)
	e.cleanupInteractiveState(interactiveKey)
	slog.Info("report accept: review turn model", "job", job.ID, "board", job.ReplyBoard, "session", sessionKey,
		"from", from, "model", job.Model, "switched", true)
	return func() {
		e.setTurnModel(interactiveKey, "")
		e.cleanupInteractiveState(interactiveKey)
		slog.Info("report accept: review turn done, back on own model", "job", job.ID, "session", sessionKey, "model", from)
	}
}

// acceptNeedsSwitch: an acceptance wake that must first move its chat session off the light model.
func acceptNeedsSwitch(e *Engine, job *TimerJob, sessionKey string, agent Agent) bool {
	return job.ReportID != "" && job.Model != "" && (e.tiers == nil || !e.tiers.manual(sessionKey, time.Now())) &&
		e.currentSessionModel(sessionKey, agent) != job.Model
}
