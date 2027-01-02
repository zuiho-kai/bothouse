package core

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"
)

// PlatformStatus represents the readiness of a platform connected to an engine.
type PlatformStatus struct {
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	// Notice: something the user must fix on this platform (PlatformNoticer), e.g. a missing
	// Discord intent; empty when all is well.
	Notice string `json:"notice,omitempty"`
}

// RoleQuotaWindow represents a measured quota window (e.g. 5-hour limit, weekly limit).
type RoleQuotaWindow struct {
	Name              string `json:"name"`
	Label             string `json:"label,omitempty"`
	UsedPercent       int    `json:"used_percent"`
	RemainingPercent  int    `json:"remaining_percent"`
	WindowSeconds     int    `json:"window_seconds,omitempty"`
	ResetAfterSeconds int    `json:"reset_after_seconds,omitempty"`
}

// RoleQuota holds measured subscription windows or an API account balance.
type RoleQuota struct {
	Windows []RoleQuotaWindow `json:"windows,omitempty"`
	Kind    string            `json:"kind,omitempty"`
	Balance *AccountBalance   `json:"balance,omitempty"`
}

// RoleInfo represents the status of a role/engine in bothouse.
type RoleInfo struct {
	Name          string           `json:"name"`
	DisplayName   string           `json:"display_name"` // Engine.DisplayName: team_name, else the project name
	AgentType     string           `json:"agent_type"`
	Model         string           `json:"model"`
	Online        bool             `json:"online"`
	Login         string           `json:"login,omitempty"`
	Busy          bool             `json:"busy"`
	CurrentTask   string           `json:"current_task"`
	Paused        bool             `json:"paused"`
	Platforms     []PlatformStatus `json:"platforms"`
	SessionsCount int              `json:"sessions_count"`
	// Source is "dsh" for a member DSH runs itself (read-only on the page); empty for bridge roles.
	Source string     `json:"source,omitempty"`
	Quota  *RoleQuota `json:"quota,omitempty"`

	Vendor             string   `json:"vendor,omitempty"`
	CoolingUntil       string   `json:"cooling_until,omitempty"`
	QuotaWarning       bool     `json:"quota_warning,omitempty"`
	LoginCommand       string   `json:"login_command,omitempty"`
	AccountHome        string   `json:"account_home,omitempty"`
	BackupAccountHomes []string `json:"backup_account_homes,omitempty"`

	ConversationModel string  `json:"conversation_model,omitempty"`
	PermissionMode    *string `json:"permission_mode,omitempty"`
}

// roleQuotaFromReport formats the cached UsageReport into RoleQuota without doing I/O.
// Returns nil when report has no usable windows.
func roleQuotaFromReport(report *UsageReport) *RoleQuota {
	if report == nil {
		return nil
	}
	primary, secondary := selectUsageWindows(report)
	var windows []RoleQuotaWindow
	for _, w := range []*UsageWindow{primary, secondary} {
		if w == nil {
			continue
		}
		seconds := w.WindowSeconds
		if seconds <= 0 && w.Name != "" {
			switch strings.ToLower(strings.TrimSpace(w.Name)) {
			case "5h":
				// 沿用 engine.go selectUsageWindows 标准 5 小时窗口秒数
				seconds = 18000
			case "weekly", "week":
				// 沿用 engine.go selectUsageWindows 标准 7 天周窗口秒数
				seconds = 604800
			}
		}

		label := usageWindowShortLabel(LangChinese, seconds)
		name := usageWindowLabel(LangChinese, seconds)
		if label == "" {
			if w.Name != "" {
				label = w.Name
			} else if seconds > 0 {
				label = fmt.Sprintf("%ds", seconds)
			} else {
				label = "额度"
			}
		}
		if name == "" || name == "额度窗口" {
			if w.Name != "" {
				name = w.Name
			} else {
				name = label
			}
		}

		used := w.UsedPercent
		if used < 0 {
			used = 0
		}
		if used > 100 {
			used = 100
		}
		remaining := 100 - used
		if remaining < 0 {
			remaining = 0
		}
		if remaining > 100 {
			remaining = 100
		}

		windows = append(windows, RoleQuotaWindow{
			Name:              name,
			Label:             label,
			UsedPercent:       used,
			RemainingPercent:  remaining,
			WindowSeconds:     seconds,
			ResetAfterSeconds: w.ResetAfterSeconds,
		})
	}
	if len(windows) == 0 {
		return nil
	}
	return &RoleQuota{Windows: windows}
}

// ── Roles API ──────────────────────────────────────────────────

func (m *ManagementServer) handleRoles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}

	roles := m.bridgeRoles(r.Context())
	// DSH members are fetched outside m.mu: it is an HTTP call to the running `dsh web`.
	dshRoles, status := m.dshRoles(r.Context())
	// A connected platform is a transport, not proof that the member's CLI is signed in.
	for i := range roles {
		for _, member := range dshRoles {
			if member.Name == "dsh:"+roles[i].Name && member.Login != "" {
				roles[i].Login = member.Login
				roles[i].Online = false
				roles[i].Busy = false
				roles[i].CurrentTask = ""
				break
			}
		}
	}
	roles = append(roles, dshRoles...)
	mgmtJSON(w, http.StatusOK, map[string]any{"roles": roles, "dsh": status})
}

// bridgeRoles lists the panel's engines (bridge roles).
func (m *ManagementServer) bridgeRoles(ctx context.Context) []RoleInfo {
	m.mu.RLock()
	engines := maps.Clone(m.engines)
	m.mu.RUnlock()

	roles := make([]RoleInfo, 0, len(engines))
	for name, e := range engines {
		// 1. Online status and per-platform readiness
		online := false
		var platforms []PlatformStatus
		e.platformLifecycleMu.Lock()
		for _, p := range e.platforms {
			ready := e.platformReady[p]
			if ready {
				online = true
			}
			st := PlatformStatus{Name: p.Name(), Ready: ready}
			if n, ok := p.(PlatformNoticer); ok {
				st.Notice = n.PlatformNotice()
			}
			platforms = append(platforms, st)
		}
		e.platformLifecycleMu.Unlock()
		if platforms == nil {
			platforms = []PlatformStatus{}
		}

		// 2. The role default is used when there is no conversation model.
		model := replyFooterModel(nil, e.agent)
		if model == "" {
			if defaults, ok := e.agent.(interface{ DefaultModel(context.Context) string }); ok {
				model = displayModelName(defaults.DefaultModel(ctx))
			}
		}

		// 3. Busy status & current task from Session.Busy()
		busy := false
		currentTask := ""
		if online {
			currentTask = "空闲"
		}

		if e.team != nil {
			e.team.mu.Lock()
			for _, ts := range e.team.seen {
				if ts.relay != nil {
					ts.relay.mu.Lock()
					relayBusy := ts.relay.entry.Busy
					relayTask := ts.relay.entry.Task
					ts.relay.mu.Unlock()
					if relayBusy {
						busy = true
						if relayTask != "" {
							currentTask = relayTask
						} else {
							currentTask = "忙碌中"
						}
						break
					}
					continue
				}

				if ts.session != nil && ts.session.Busy() {
					busy = true
					if ts.task != "" {
						currentTask = ts.task
					} else {
						currentTask = "处理会话消息中"
					}
					break
				}
			}
			e.team.mu.Unlock()
		}

		if !busy {
			for _, sess := range e.sessions.AllSessions() {
				if sess.Busy() {
					busy = true
					currentTask = "处理会话消息中"
					break
				}
			}
		}

		paused := e.IsPaused()

		// The live session can select a cached quota snapshot without changing the role label.
		var activeSession AgentSession
		e.interactiveMu.Lock()
		for _, state := range e.interactiveStates {
			if state == nil {
				continue
			}
			state.mu.Lock()
			activeSession = state.agentSession
			state.mu.Unlock()
			if activeSession != nil {
				break
			}
		}
		e.interactiveMu.Unlock()
		// The footer caches quota under the model of the session that replied. Channel (DSH) replies run in
		// workspace sessions, not interactiveStates, so with no live session here fall back to the model the
		// role last talked with (#2279: the profile card showed no quota while the reply footer had one).
		conversationModel := e.roleConversationModel()
		var quota *RoleQuota
		for _, quotaModel := range []string{replyFooterModel(activeSession, e.agent), conversationModel, model} {
			if quotaModel == "" {
				continue
			}
			if report := e.CachedQuotaReport(activeSession, quotaModel); report != nil {
				quota = roleQuotaFromReport(report)
				break
			}
		}
		if quota == nil && apiBalanceProvider(e.agent) != nil {
			quota = &RoleQuota{Kind: "api"}
		}

		var permissionMode *string
		if switcher, ok := e.agent.(ModeSwitcher); ok {
			mode := switcher.GetMode()
			permissionMode = &mode
		}
		vendor := inferAgentVendor(e.agent.Name(), model)
		currentHome := strings.TrimSpace(accountHomeOf(e.agent))
		coolingUntil := ""
		if until := e.quotaCooling(); until.After(time.Now()) {
			coolingUntil = until.Format(time.RFC3339)
		}
		roles = append(roles, RoleInfo{
			Name:               name,
			DisplayName:        e.DisplayName(),
			AgentType:          e.agent.Name(),
			Model:              model,
			Online:             online,
			Busy:               busy,
			CurrentTask:        currentTask,
			Paused:             paused,
			Platforms:          platforms,
			SessionsCount:      len(e.sessions.AllSessions()),
			Quota:              quota,
			Vendor:             vendor,
			CoolingUntil:       coolingUntil,
			QuotaWarning:       hasQuotaWarning(quota),
			LoginCommand:       loginCommandForAgent(e.agent.Name()),
			AccountHome:        currentHome,
			BackupAccountHomes: collectBackupAccountHomes(engines, name, vendor, currentHome),

			ConversationModel: conversationModel,
			PermissionMode:    permissionMode,
		})
	}
	return roles
}

func (e *Engine) roleConversationModel() string {
	key, session, at := e.sessions.latestActiveSession()
	e.interactiveMu.Lock()
	pool := e.workspacePool
	e.interactiveMu.Unlock()
	if pool != nil {
		for _, ws := range pool.All() {
			ws.mu.Lock()
			sessions := ws.sessions
			ws.mu.Unlock()
			if sessions == nil {
				continue
			}
			if wsKey, wsSession, wsAt := sessions.latestActiveSession(); wsAt.After(at) {
				key, session, at = wsKey, wsSession, wsAt
			}
		}
	}

	var changedKey string
	consider := func(candidate string, changedAt time.Time) {
		if !changedAt.IsZero() && (changedAt.After(at) || changedAt.Equal(at) && (changedKey == "" || candidate < changedKey)) {
			changedKey, at = candidate, changedAt
		}
	}
	e.modelSwitchMu.Lock()
	for candidate, pending := range e.pendingSwitch {
		consider(candidate, pending.QueuedAt)
	}
	e.modelSwitchMu.Unlock()
	if ps := e.projectState; ps != nil {
		ps.mu.RLock()
		for candidate, selection := range ps.state.SessionModelOverrides {
			consider(candidate, selection.ChangedAt)
		}
		ps.mu.RUnlock()
	} else {
		e.sessionModelsMu.RLock()
		for candidate, selection := range e.sessionSelections {
			consider(candidate, selection.ChangedAt)
		}
		e.sessionModelsMu.RUnlock()
	}
	if changedKey != "" {
		_, sessions := e.sessionContextForKey(changedKey)
		key, session = changedKey, sessions.FindByID(sessions.ActiveSessionID(changedKey))
	}
	if key == "" {
		return ""
	}
	return displayModelName(e.conversationModel(key, session, true))
}

func (m *ManagementServer) handleRoleRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/roles/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 {
		mgmtError(w, http.StatusNotFound, "not found")
		return
	}

	roleName := parts[0]
	action := parts[1]

	m.mu.RLock()
	e, ok := m.engines[roleName]
	m.mu.RUnlock()

	if !ok {
		mgmtError(w, http.StatusNotFound, fmt.Sprintf("role %q not found", roleName))
		return
	}

	switch action {
	case "balance":
		if r.Method != http.MethodGet {
			mgmtError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"quota": accountBalance(r.Context(), e)})
	case "restart":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}

		// Clean up interactive states safely via cleanupInteractiveState without holding interactiveMu during teardown
		e.interactiveMu.Lock()
		keys := make([]string, 0, len(e.interactiveStates))
		for k := range e.interactiveStates {
			keys = append(keys, k)
		}
		e.interactiveMu.Unlock()

		for _, k := range keys {
			e.cleanupInteractiveState(k)
		}

		mgmtJSON(w, http.StatusOK, map[string]any{
			"role":    roleName,
			"status":  "restarted",
			"message": fmt.Sprintf("role %s restarted", e.DisplayName()),
		})

	case "pause":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}

		var req struct {
			Paused bool `json:"paused"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid request body: expected JSON with paused boolean")
			return
		}

		e.SetPaused(req.Paused)

		mgmtJSON(w, http.StatusOK, map[string]any{
			"role":    roleName,
			"paused":  req.Paused,
			"message": fmt.Sprintf("role %s pause state set to %v", e.DisplayName(), req.Paused),
		})

	case "reset-stuck":
		m.handleRoleResetStuck(w, r, roleName, e)

	default:
		mgmtError(w, http.StatusNotFound, "unknown role action")
	}
}

// ── Devices API (Adapter listing from bridge server) ────────────

func (m *ManagementServer) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}

	adapters := m.listBridgeAdapters()
	if adapters == nil {
		adapters = []map[string]any{}
	}

	mgmtJSON(w, http.StatusOK, map[string]any{"devices": adapters})
}
