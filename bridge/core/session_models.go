package core

import (
	"log/slog"
	"os"
	"strings"
)

// ---- Per-session model overrides ----
//
// [projects.session_models] maps a session key to a model, so one channel can
// run on a cheaper model while the rest of the project keeps the agent default.
// The shared agent keeps its defaults; startup context carries the channel model
// and effort. SessionModelInjector remains compatible with legacy consumers.

// SetSessionModels replaces the session key → model map. Blank keys and
// values are dropped.
func (e *Engine) SetSessionModels(m map[string]string) {
	clean := make(map[string]string, len(m))
	for k, v := range m {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && v != "" {
			clean[k] = v
		}
	}
	e.sessionModelsMu.Lock()
	e.sessionModels = clean
	e.sessionModelsMu.Unlock()
}

// sessionModelFor returns the model mapped to sessionKey, or "" for the default.
func (e *Engine) sessionModelFor(sessionKey string) string {
	sel := e.sessionSelection(sessionKey)
	if model, _, ok := tierSelection(e.tiers, sel); ok {
		return model
	}
	if sel.Model != "" {
		return sel.Model
	}
	e.sessionModelsMu.RLock()
	defer e.sessionModelsMu.RUnlock()
	return e.sessionModels[sessionKey]
}

// scheduledTierModel is the model a cron/timer/heartbeat turn in chat key starts on when
// the chat's saved selection was made by the model tiers: the tier's model in the current
// config ("" leaves the start alone). The gate never tags these turns, so nothing else
// refreshes the model stored with the selection; a chat kept starting them on Gemini after
// the role moved to Claude (#2819). Left alone: user turns, team workspaces and chats pinned
// in [projects.session_models].
func scheduledTierModel(e *Engine, msg *Message, key string) string {
	switch turnTriggerOf(msg) {
	case TurnTriggerCron, TurnTriggerTimer, TurnTriggerHeartbeat:
	default:
		return ""
	}
	e.sessionModelsMu.RLock()
	pinned := e.sessionModels[key] != ""
	e.sessionModelsMu.RUnlock()
	if pinned || e.isTeamWorkspaceChat(key) {
		return ""
	}
	model, _, _ := tierSelection(e.tiers, e.sessionSelection(key))
	return model
}

// applySessionModel tells the agent which model the next StartSession uses.
// It always sets a value ("" included) so an override never leaks into the
// next session the shared agent starts.
func (e *Engine) applySessionModel(agent Agent, sessionKey string) {
	if inj, ok := agent.(SessionModelInjector); ok {
		inj.SetSessionModel(e.sessionModelFor(sessionKey))
	}
}

// setTurnModel makes the side turn under interactive key iKey start on model ("" clears it).
// Only scheduled side sessions use it (a task review on a tier model, TimerJob.Model): the key
// is unique to that run, so the channel session's model is untouched.
func (e *Engine) setTurnModel(iKey, model string) {
	e.sessionModelsMu.Lock()
	defer e.sessionModelsMu.Unlock()
	if model == "" {
		delete(e.turnModels, iKey)
		return
	}
	if e.turnModels == nil {
		e.turnModels = map[string]string{}
	}
	e.turnModels[iKey] = model
}

func (e *Engine) turnModelFor(iKey string) string {
	e.sessionModelsMu.RLock()
	defer e.sessionModelsMu.RUnlock()
	return e.turnModels[iKey]
}

// ---- Per-session base instructions ----
//
// [projects.session_instructions] maps a session key to a file that replaces
// the agent's built-in base instructions, so a chat-only channel can drop the
// coding-agent prompt while work channels keep it. Same per-start injection as
// the session model. The text is read here, at config load, so a file that
// disappears later cannot fail a session start. Shares sessionModelsMu.

type sessionInstructions struct{ path, text string }

// SetSessionInstructions replaces the session key → instructions file map,
// reading each file now. Blank entries are dropped; config validation already
// rejects unreadable files, so a read error here is only logged.
func (e *Engine) SetSessionInstructions(m map[string]string) {
	clean := make(map[string]sessionInstructions, len(m))
	for k, v := range m {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		b, err := os.ReadFile(v)
		if err != nil {
			slog.Error("session_instructions: read failed, session keeps built-in prompt", "session_key", k, "file", v, "error", err)
			continue
		}
		clean[k] = sessionInstructions{path: v, text: strings.TrimSpace(string(b))}
	}
	e.sessionModelsMu.Lock()
	e.sessionInstructions = clean
	e.sessionModelsMu.Unlock()
}

// applySessionInstructions tells the agent which instructions the next
// StartSession uses (empty = built-in), so an override never leaks across sessions.
func (e *Engine) applySessionInstructions(agent Agent, sessionKey string) {
	inj, ok := agent.(SessionInstructionsInjector)
	if !ok {
		return
	}
	e.sessionModelsMu.RLock()
	si := e.sessionInstructions[sessionKey]
	e.sessionModelsMu.RUnlock()
	inj.SetSessionInstructions(si.path, si.text)
}

// sessionSettingsFor returns sessionKey's per-session overrides without
// touching the shared agent (native compaction passes them as arguments).
func (e *Engine) sessionSettingsFor(sessionKey string) SessionSettings {
	selection := e.sessionSelection(sessionKey)
	e.sessionModelsMu.RLock()
	si := e.sessionInstructions[sessionKey]
	model := e.sessionModels[sessionKey]
	ws := e.workspaceRouting
	e.sessionModelsMu.RUnlock()
	// #2819: a chat pinned in [projects.session_models] and a team workspace keep their
	// stored model; only tier-made selections follow the current tier config (native
	// compaction passes these settings explicitly instead of the shared agent).
	if model == "" && !e.isTeamWorkspaceChat(sessionKey) {
		if tierModel, tierEffort, ok := tierSelection(e.tiers, selection); ok {
			selection.Model = tierModel
			selection.Effort = tierEffort
		}
	}
	settings := SessionSettings{ReasoningEffort: selection.Effort, InstructionsPath: si.path, InstructionsText: si.text}
	switch {
	case selection.Model != "":
		settings.Model = selection.Model // picked by hand (model set / tiers) wins
	case model != "":
		settings.Model = model
	case len(ws.Lanes) > 0 && e.isTeamWorkspaceChat(sessionKey):
		r := e.workspaceRouteFor(sessionKey)
		if r.cheap && r.provider != "" {
			settings.Provider, settings.Model = r.provider, r.model
		}
	}
	settings.Mode = channelAccessMode(e, e.agent, sessionKey)
	return settings
}

// SetWorkspaceRouting configures named split execution lanes for team workspaces.
// When cfg.Lanes is empty, workspaces always run directly on the primary model.
func (e *Engine) SetWorkspaceRouting(cfg WorkspaceRoutingConfig) {
	norm := NormalizeWorkspaceRouting(cfg)
	e.sessionModelsMu.Lock()
	norm.gen = e.workspaceRouting.gen + 1
	e.workspaceRouting = norm
	e.sessionModelsMu.Unlock()
	if len(norm.Lanes) > 0 {
		names := make([]string, 0, len(norm.Lanes))
		for _, l := range norm.Lanes {
			names = append(names, l.Name)
		}
		slog.Info("workspace routing: configured split lanes", "lanes", names)
	}
}
