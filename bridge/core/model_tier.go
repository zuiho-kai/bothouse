package core

import (
	"log/slog"
	"strings"
	"sync"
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

// acceptModel is the model a role's chat session accepts a workspace handback on (#2371): the chat
// tier is the light model the user talks to, and it waved bad work through (#2346, user 12-05
// 「hy去转发我的话，给工作区干活，结果干的一坨屎出来」). The review turn runs on a strong model
// that is not the one that did the work: the [team_review] model of the item's tier when this
// role's backend offers it, else the task tier. "" when e has no model tiers (one model, no
// light front) — then nothing changes. agent is the role's backend.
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
func applyAcceptModel(e *Engine, job *TimerJob, sessionKey, interactiveKey string, agent Agent, sessions *SessionManager) {
	t := e.tiers
	if t == nil || job.ReportID == "" || job.Model == "" {
		return
	}
	if _, ok := agent.(ModelSwitcher); !ok || t.manual(interactiveKey, time.Now()) {
		return // a model the user picked by hand wins (model_command.go)
	}
	effort := ""
	if job.Model == t.taskModel {
		effort = t.taskEffort
	}
	t.pick(interactiveKey, tierTask, time.Now())
	from, ok := switchSessionModel(e, sessionKey, interactiveKey, agent, sessions, job.Model, effort, tierTask)
	slog.Info("report accept: review turn model", "job", job.ID, "board", job.ReplyBoard, "session", sessionKey,
		"from", from, "model", job.Model, "switched", ok)
}

// acceptNeedsSwitch: an acceptance wake that must first move its chat session off the light model.
func acceptNeedsSwitch(e *Engine, job *TimerJob, sessionKey string, agent Agent) bool {
	return e.tiers != nil && job.ReportID != "" && job.Model != "" && !e.tiers.manual(sessionKey, time.Now()) &&
		e.currentSessionModel(sessionKey, agent) != job.Model
}
