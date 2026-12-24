package core

// Per-channel permission level. A gateway that lets a channel choose how freely its members work
// (dsh/collab) states the member's level on every chat message (Message.Access: "full" | "edit" |
// "ask" | "readonly"). The engine keeps it per session key in the project state, so it holds across
// restarts and for turns that state nothing (cron, heartbeat, button clicks). The level maps to a
// permission mode of the member's CLI (accessModes); the session starts with that mode
// (SessionSettings.Mode), so the CLI, the folder fence (package scope) and the engine's
// auto-approval all follow it. A level change recycles the session before its next turn
// (interactiveState.modelSettings differs) and resumes the same conversation.

import (
	"maps"
	"net/http"
	"sort"
	"strings"
)

// Access levels, most free first.
const (
	AccessFull     = "full"
	AccessEdit     = "edit"
	AccessAsk      = "ask"
	AccessReadonly = "readonly"
)

// NormalizeAccess returns the level named by s, "" when s is not one.
func NormalizeAccess(s string) string {
	switch l := strings.ToLower(strings.TrimSpace(s)); l {
	case AccessFull, AccessEdit, AccessAsk, AccessReadonly:
		return l
	}
	return ""
}

// accessModes: bridge agent type -> level -> that CLI's permission mode. A level missing here
// cannot be told apart by that CLI. Types not listed fall back to the modes the agent advertises
// (accessModeFor).
//
//	claudecode: --permission-mode values.
//	codex: readonly maps to suggest: codex's "suggest" runs a read-only sandbox (exec backend) or
//	asks for approval (app-server), and there is no stricter mode. accessModeLevel reports that
//	honestly as "ask".
//	dsh: DSH_PERMISSION_MODE presets (no edit preset).
var accessModes = map[string]map[string]string{
	"claudecode": {AccessFull: "bypassPermissions", AccessEdit: "acceptEdits", AccessAsk: "default", AccessReadonly: "plan"},
	"codex":      {AccessFull: "yolo", AccessEdit: "full-auto", AccessAsk: "suggest", AccessReadonly: "suggest"},
	"dsh":        {AccessFull: "danger-full-access", AccessAsk: "workspace-write", AccessReadonly: "read-only"},
}

// DefaultAgentMode starts a new role with the CLI's approval mode.
func DefaultAgentMode(agentType string) string {
	if mode := accessModes[agentType][AccessAsk]; mode != "" {
		return mode
	}
	return "default"
}

// accessModeLevels is the level of a permission mode string (lower case). The same list as
// dsh/collab/folders.mjs MODE_LEVEL.
var accessModeLevels = map[string]string{
	"bypasspermissions": AccessFull, "yolo": AccessFull, "force": AccessFull, "bypass": AccessFull,
	"dangerously-skip-permissions": AccessFull, "danger-full-access": AccessFull, "full-access": AccessFull,
	"acceptedits": AccessEdit, "auto-edit": AccessEdit, "auto_edit": AccessEdit, "autoedit": AccessEdit,
	"full-auto": AccessEdit, "auto": AccessEdit,
	"plan": AccessReadonly, "read-only": AccessReadonly, "readonly": AccessReadonly,
	"default": AccessAsk, "suggest": AccessAsk, "ask": AccessAsk, "manual": AccessAsk, "workspace-write": AccessAsk,
}

// AccessLevelOfMode is the level a permission mode really is: full, edit, ask, readonly, or
// "unknown".
func AccessLevelOfMode(mode string) string {
	if l, ok := accessModeLevels[strings.ToLower(strings.TrimSpace(mode))]; ok {
		return l
	}
	return "unknown"
}

// AccessModeFor is the permission mode agent uses when a channel picks level; "" when the agent
// cannot take that level.
func AccessModeFor(agent Agent, level string) string {
	if agent == nil || NormalizeAccess(level) == "" {
		return ""
	}
	if table, ok := accessModes[agent.Name()]; ok {
		return table[level]
	}
	// Only the ACP family reads SessionSettings.Mode; other CLIs ignore it, so they are not offered.
	if n := agent.Name(); n != "acp" && n != "dsh" {
		return ""
	}
	if ms, ok := agent.(ModeSwitcher); ok {
		for _, m := range ms.PermissionModes() {
			if AccessLevelOfMode(m.Key) == level {
				return m.Key
			}
		}
	}
	return ""
}

// AccessSupported reports whether agent can switch level per channel (it has at least one level).
func AccessSupported(agent Agent) bool {
	for _, l := range []string{AccessFull, AccessEdit, AccessAsk, AccessReadonly} {
		if AccessModeFor(agent, l) != "" {
			return true
		}
	}
	return false
}

// agentOwnMode is the permission mode configured on agent ("" when it has none).
func agentOwnMode(agent Agent) string {
	if ma, ok := agent.(interface{ GetMode() string }); ok {
		return ma.GetMode()
	}
	return ""
}

// channelAccessMode is the mode the session's channel picked for agent: "" when it picked none, the
// agent cannot take the level, or the level is what the agent already runs.
func channelAccessMode(e *Engine, agent Agent, sessionKey string) string {
	_, mode := effectiveChannelAccess(e, agent, sessionKey, nil)
	if mode == "" || strings.EqualFold(mode, agentOwnMode(agent)) {
		return ""
	}
	return mode
}

// effectiveChannelAccess returns the channel access level and mapped CLI mode governing
// sessionKey for agent when the channel enforces a level that agent supports. Unlike
// channelAccessMode, it still reports a match when the mapped mode equals agentOwnMode(agent).
func effectiveChannelAccess(e *Engine, agent Agent, sessionKey string, msgAccess *string) (level, mode string) {
	if msgAccess != nil {
		level = NormalizeAccess(*msgAccess)
	} else if e.projectState != nil {
		level = e.projectState.ChannelAccess(sessionKey)
	}
	if level == "" {
		return "", ""
	}
	mode = AccessModeFor(agent, level)
	if mode == "" {
		return "", ""
	}
	return level, mode
}

// routeChannelAccess keeps the level msg states for its session. A message that says nothing
// changes nothing.
func routeChannelAccess(e *Engine, msg *Message) {
	if msg.Access == nil || e.projectState == nil {
		return
	}
	if e.projectState.SetChannelAccess(msg.SessionKey, NormalizeAccess(*msg.Access)) {
		e.projectState.Save()
	}
}

// SetChannelAccess records the level of a session's channel ("" = none picked) and reports whether
// that changed what was recorded.
func (ps *ProjectStateStore) SetChannelAccess(sessionKey, level string) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	old, had := ps.state.ChannelAccess[sessionKey]
	if level == "" {
		delete(ps.state.ChannelAccess, sessionKey)
		return had
	}
	if had && old == level {
		return false
	}
	if ps.state.ChannelAccess == nil {
		ps.state.ChannelAccess = make(map[string]string)
	}
	ps.state.ChannelAccess[sessionKey] = level
	return true
}

// ChannelAccess returns the level recorded for a session ("" = none).
func (ps *ProjectStateStore) ChannelAccess(sessionKey string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.state.ChannelAccess[sessionKey]
}

// stateAutoApproves reports whether the mode the session runs in is full access, so every
// permission request is approved. The mode is the channel's (SessionSettings.Mode) when it picked
// one, else the agent's own. state.approveAll ("allow all" said in the session) is separate.
func stateAutoApproves(state *interactiveState) bool {
	if m := state.modelSettings.Mode; m != "" {
		return isYoloModeStr(m)
	}
	return isYoloMode(state.agent)
}

// startApproveAll is the approveAll a session starts with: full access, by the channel's mode when
// it picked one, else by the agent's. A level change starts a new state, so an earlier "allow all"
// does not outlive it.
func startApproveAll(agent Agent, settings SessionSettings) bool {
	return stateAutoApproves(&interactiveState{agent: agent, modelSettings: settings})
}

func effectiveApproveAllMode(agent Agent, settingsMode string) string {
	return firstNonEmpty(settingsMode, agentOwnMode(agent))
}

// AccessFenceLevel reports the folder-fence level (off | remind | half | full) that holds for a CLI
// whose role directory is roleDir, running in mode, in a channel folder. Package scope sets it
// (core cannot import scope).
var AccessFenceLevel func(cli, roleDir, mode string) string

// AccessMode is one level's mode, as the management API reports it.
type AccessMode struct {
	Mode  string `json:"mode"`
	Level string `json:"level"`
	Fence string `json:"fence"`
}

// AccessProject is one project's entry of GET /api/v1/access.
type AccessProject struct {
	Project string                `json:"project"`
	Type    string                `json:"type"`
	Own     AccessMode            `json:"own"`
	Levels  map[string]AccessMode `json:"levels,omitempty"`
}

func accessMode(agent Agent, mode string) AccessMode {
	fence := "off"
	if AccessFenceLevel != nil {
		fence = AccessFenceLevel(agent.Name(), roleWorkDir(agent), mode)
	}
	return AccessMode{Mode: mode, Level: AccessLevelOfMode(mode), Fence: fence}
}

// accessProject describes what a channel's level does to this engine's role.
func accessProject(e *Engine) AccessProject {
	p := AccessProject{Project: e.name, Type: e.agent.Name(), Own: accessMode(e.agent, agentOwnMode(e.agent))}
	for _, l := range []string{AccessFull, AccessEdit, AccessAsk, AccessReadonly} {
		if mode := AccessModeFor(e.agent, l); mode != "" {
			if p.Levels == nil {
				p.Levels = map[string]AccessMode{}
			}
			p.Levels[l] = accessMode(e.agent, mode)
		}
	}
	return p
}

// handleAccess serves GET /api/v1/access: for each project, its own level and what each channel
// level would do to it (mode, the level that mode really is, and the folder-fence level).
func (m *ManagementServer) handleAccess(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	m.mu.RLock()
	engines := maps.Clone(m.engines)
	m.mu.RUnlock()
	projects := make([]AccessProject, 0, len(engines))
	for _, e := range engines {
		if e.agent != nil {
			projects = append(projects, accessProject(e))
		}
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Project < projects[j].Project })
	mgmtJSON(w, http.StatusOK, map[string]any{"projects": projects})
}
