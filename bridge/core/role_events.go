package core

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// RoleSessionState keeps session identity separate from the role's aggregate state.
type RoleSessionState struct {
	SessionKey string       `json:"session_key"`
	Status     string       `json:"status"`
	Busy       bool         `json:"busy"`
	Activity   RoleActivity `json:"activity,omitempty"`
}

// RoleActivity is a display hint derived from structured events. It carries no tool arguments.
type RoleActivity string

const (
	RoleActivityResearch RoleActivity = "research"
	RoleActivityEdit     RoleActivity = "edit"
	RoleActivityCommand  RoleActivity = "command"
	RoleActivityWaiting  RoleActivity = "waiting"
)

type RoleState struct {
	RoleKey     string             `json:"role_key"`
	Source      string             `json:"source"`
	Name        string             `json:"name"`
	DisplayName string             `json:"display_name"`
	Online      bool               `json:"online"`
	Status      string             `json:"status"`
	Activity    RoleActivity       `json:"activity,omitempty"`
	BusyCount   int                `json:"busy_count"`
	Sessions    []RoleSessionState `json:"sessions"`

	// WaitingOnTaskBoard survives the workspace turn and does not count as a busy session.
	WaitingOnTaskBoard bool `json:"waiting_on_task_board,omitempty"`

	// Lead marks the team's primary role (主角色, isTeamLead): the one that answers when nobody
	// is named. The plugin page defaults the desktop pet's member to it.
	Lead bool `json:"lead,omitempty"`
}

type RoleEvent struct {
	Type         string       `json:"type"`
	RoleKey      string       `json:"role_key"`
	SessionKey   string       `json:"session_key"`
	Status       string       `json:"status"`
	Activity     RoleActivity `json:"activity,omitempty"`
	Text         string       `json:"text,omitempty"`
	ReplyDetails string       `json:"reply_details,omitempty"`
	ReplyTo      string       `json:"reply_to,omitempty"`
	// DSH message identity (#1355): one upstream message keeps its id for life, and
	// revision moves on every in-place edit or draft commit. It is a float timestamp in
	// seconds with millisecond precision (upstream writes Date.now()/1000), not a
	// millisecond epoch: compare it, never read it as one. update marks a frame that
	// revises a message already sent on this stream; draft marks a reply still streaming.
	MessageID int64   `json:"message_id,omitempty"`
	Revision  float64 `json:"revision,omitempty"`
	Draft     bool    `json:"draft,omitempty"`
	Update    bool    `json:"update,omitempty"`
	// Category names the frame's kind without a top-level `kind`: card frames are
	// progress cards or cards, drafts are text not yet settled. A top-level `kind`
	// would collide with the task board's event shape in dsh/collab/desk.mjs.
	Category string    `json:"category,omitempty"`
	Time     time.Time `json:"time"`
	Role     RoleState `json:"role"`
}

// roleMessageFrame is what this connection last sent for one message id. revision is
// the upstream changed_at, a float timestamp in seconds with millisecond precision
// (dsh/collab/store.mjs:734 writes Date.now()/1000), not a millisecond epoch.
type roleMessageFrame struct {
	revision float64
	text     string
	draft    bool
	category string
}

// roleMessageLog remembers what this connection already sent for each message id.
// A frame repeating the same revision, text and settle state (draft/category) is a
// duplicate; any difference for a known id is an update, never a new bubble.
// Revision and text alone cannot decide: a commit can land in the same millisecond
// as the last streamed edit and keep the same text, changing only draft:true/
// category:draft to draft:false/category:reply. That commit frame carries the settle
// meaning no snapshot or reconnect can recover, so it must be forwarded.
type roleMessageLog map[int64]roleMessageFrame

func (l roleMessageLog) accept(ev *RoleEvent) bool {
	if ev.Type != "speech" || ev.MessageID == 0 {
		return true
	}
	prev, seen := l[ev.MessageID]
	if seen {
		if prev.revision == ev.Revision && prev.text == ev.Text && prev.draft == ev.Draft && prev.category == ev.Category {
			return false
		}
		ev.Update = true
	}
	l[ev.MessageID] = roleMessageFrame{revision: ev.Revision, text: ev.Text, draft: ev.Draft, category: ev.Category}
	return true
}

type rolePhase struct {
	status   string
	activity RoleActivity
}

// The broker remembers the active phase. Busy truth stays in Session/team state.
// Subscribers own reading; the broker alone closes channels. A slow consumer reconnects
// for a fresh snapshot instead of blocking an agent or silently losing an event.
type roleEventBroker struct {
	mu          sync.Mutex
	phases      map[string]map[string]rolePhase
	subscribers map[chan RoleEvent]struct{}
}

func newRoleEventBroker() *roleEventBroker {
	return &roleEventBroker{phases: map[string]map[string]rolePhase{}, subscribers: map[chan RoleEvent]struct{}{}}
}

func (b *roleEventBroker) subscribe() (<-chan RoleEvent, func()) {
	// 来源：沿用 agent/qoder/session.go 的事件通道容量。
	ch := make(chan RoleEvent, 64)
	b.mu.Lock()
	b.subscribers[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subscribers[ch]; ok {
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

func (b *roleEventBroker) publish(ev RoleEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ev.Status == "thinking" || ev.Activity != "" {
		if b.phases[ev.RoleKey] == nil {
			b.phases[ev.RoleKey] = map[string]rolePhase{}
		}
		b.phases[ev.RoleKey][ev.SessionKey] = rolePhase{ev.Status, ev.Activity}
	} else if ev.Category != "delivery" {
		delete(b.phases[ev.RoleKey], ev.SessionKey)
		if len(b.phases[ev.RoleKey]) == 0 {
			delete(b.phases, ev.RoleKey)
		}
	}
	for ch := range b.subscribers {
		select {
		case ch <- ev:
		default:
			delete(b.subscribers, ch)
			close(ch)
		}
	}
}

func (b *roleEventBroker) phase(role, session string) rolePhase {
	b.mu.Lock()
	defer b.mu.Unlock()
	if phase, ok := b.phases[role][session]; ok {
		return phase
	}
	return rolePhase{status: "working"}
}

func (e *Engine) publishRoleEvent(session, status, text string) {
	publishRoleActivity(e, session, status, text, "")
}

// publishRoleActivity is a package function so the Engine method count stays under its ratchet.
func publishRoleActivity(e *Engine, session, status, text string, activity RoleActivity) {
	if session == desktopChatKey {
		text = ""
	}
	if b := e.roleEvents.Load(); b != nil {
		b.publish(RoleEvent{Type: status, RoleKey: "bridge:" + e.name, SessionKey: session, Status: status, Activity: activity, Text: text, Time: time.Now().UTC()})
	}
}

func (e *Engine) observeRoleAgentEvent(session string, ev Event, textParts []string) {
	if e.roleEvents.Load() == nil {
		return
	}
	switch ev.Type {
	case EventThinking:
		e.publishRoleEvent(session, "thinking", "") // reasoning text is private, never forwarded
	case EventActivity, EventToolUse:
		if ev.Type == EventActivity && ev.ToolName == "" {
			e.publishRoleEvent(session, "thinking", "")
			return
		}
		name, _ := ev.Metadata[MetaToolIdentifier].(string)
		if name == "" {
			name = ev.ToolName
		}
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "mcp__") {
			name = name[strings.LastIndex(name, "__")+2:]
		}
		switch name {
		case "websearch", "webfetch", "web_search", "web_fetch", "web_run", "web__run", "web.run",
			"google_web_search", "googlewebsearch":
			publishRoleActivity(e, session, "working", "", RoleActivityResearch)
		case "patch", "apply_patch", "edit", "multiedit", "write":
			publishRoleActivity(e, session, "working", "", RoleActivityEdit)
		case "bash", "shell", "exec_command":
			publishRoleActivity(e, session, "working", "", RoleActivityCommand)
		default:
			e.publishRoleEvent(session, "working", "")
		}
	case EventPermissionRequest:
		e.publishRoleEvent(session, "working", "")
	case EventError:
		e.publishRoleEvent(session, "error", "")
	case EventResult:
		if !ev.Done {
			return
		}
		_, quota := QuotaExhaustedReset(ev)
		if ev.Error != nil || quota {
			e.publishRoleEvent(session, "error", "")
			return
		}
		// #551：适配器报了这一回合失败（Claude result 的 is_error，鉴权 401/403 也走
		// 这条）时，回合虽然「正常结束」，但它不是交活，不能发成 celebrate——那会让
		// 用户在出错那一刻看到桌宠庆祝。失败标记在，就按 error 走，不往下猜 celebrate：
		// 猜错成庆祝比不切更伤人。没有失败标记又没有 Error 的 result 才当成交活。
		if failed, _ := ev.Metadata[MetaResultIsError].(bool); failed {
			e.publishRoleEvent(session, "error", "")
			return
		}
		text := ev.Content
		if text == "" {
			text = strings.Join(textParts, "")
		}
		if isSilentReply(text) {
			text = ""
		} else {
			text = stripSilentReply(text)
		}
		e.publishRoleEvent(session, "celebrate", text)
	}
}

func mergeRoleState(role *RoleState) {
	// 来源：#421 交接规定 error > working > thinking > celebrate > idle。
	priority := map[string]int{"idle": 0, "celebrate": 1, "thinking": 2, "working": 3, "error": 4}
	role.Status, role.Activity, role.BusyCount = "idle", "", 0
	sort.Slice(role.Sessions, func(i, j int) bool { return role.Sessions[i].SessionKey < role.Sessions[j].SessionKey })
	for _, s := range role.Sessions {
		if s.Busy {
			role.BusyCount++
		}
		if priority[s.Status] > priority[role.Status] {
			role.Status, role.Activity = s.Status, s.Activity
		} else if s.Status == role.Status && (s.Activity == RoleActivityWaiting || role.Activity == "") {
			role.Activity = s.Activity
		}
	}
}

func (m *ManagementServer) bridgeRoleStates() []RoleState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	roles := make([]RoleState, 0, len(m.engines))
	for name, e := range m.engines {
		role := RoleState{RoleKey: "bridge:" + name, Source: "bridge", Name: name, DisplayName: e.DisplayName(), Sessions: []RoleSessionState{}, Lead: e.isTeamLead()}
		e.platformLifecycleMu.Lock()
		for _, ready := range e.platformReady {
			role.Online = role.Online || ready
		}
		e.platformLifecycleMu.Unlock()
		byKey := map[string]RoleSessionState{}
		keys, _ := e.sessions.SessionKeyMap()
		for _, session := range e.sessions.AllSessions() {
			key := keys[session.ID]
			if key == "" {
				key = session.ID
			}
			s := RoleSessionState{SessionKey: key, Status: "idle", Busy: session.Busy()}
			if s.Busy {
				phase := m.roleEvents.phase(role.RoleKey, key)
				s.Status, s.Activity = phase.status, phase.activity
			}
			prev, exists := byKey[key]
			if !exists || !prev.Busy {
				byKey[key] = s
			}
		}
		// Workspaces and relay sessions can use another SessionManager. Reuse the same
		// team.seen source as GET /roles, deduping against the primary manager by key.
		if e.team != nil {
			e.team.mu.Lock()
			for key, ts := range e.team.seen {
				busy := ts.session != nil && ts.session.Busy()
				if ts.relay != nil {
					ts.relay.mu.Lock()
					busy = ts.relay.entry.Busy
					ts.relay.mu.Unlock()
				}
				if busy {
					phase := m.roleEvents.phase(role.RoleKey, key)
					byKey[key] = RoleSessionState{SessionKey: key, Status: phase.status, Activity: phase.activity, Busy: true}
				}
			}
			e.team.mu.Unlock()
		}
		for _, s := range byKey {
			role.Sessions = append(role.Sessions, s)
		}
		mergeRoleState(&role)
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].RoleKey < roles[j].RoleKey })
	return roles
}

func dshRoleStates(st *dshState) []RoleState {
	roles := []RoleState{}
	for _, mb := range st.Members {
		if mb.ID == "" || mb.Kind == "human" {
			continue
		}
		role := RoleState{RoleKey: "dsh:" + mb.ID, Source: "dsh", Name: mb.ID, DisplayName: mb.Name, Online: mb.Online, Sessions: []RoleSessionState{}}
		if role.DisplayName == "" {
			role.DisplayName = mb.ID
		}
		for room, members := range st.Thinking {
			for _, id := range members {
				if mb.Online && id == mb.ID {
					role.Sessions = append(role.Sessions, RoleSessionState{SessionKey: room, Status: "thinking", Busy: true})
					break
				}
			}
		}
		// Presence exposes only one busy_chat label, not a stable room ID. Do not
		// count it as an extra session when thinking already identifies active rooms.
		if mb.Online && mb.Busy && len(role.Sessions) == 0 {
			key := ""
			if mb.BusyChat != nil {
				key = *mb.BusyChat
			}
			role.Sessions = append(role.Sessions, RoleSessionState{SessionKey: key, Status: "working", Busy: true})
		}
		if mb.Error != "" {
			role.Sessions = append(role.Sessions, RoleSessionState{Status: "error"})
		}
		mergeRoleState(&role)
		// Presence confirms work even when room-level thinking identifies the
		// same sessions. It changes the role phase without inventing another room.
		if mb.Online && mb.Busy && role.Status != "error" {
			role.Status = "working"
		}
		roles = append(roles, role)
	}
	sort.Slice(roles, func(i, j int) bool { return roles[i].RoleKey < roles[j].RoleKey })
	return roles
}

func roleWithEvent(role RoleState, ev RoleEvent) RoleState {
	if ev.Category == "delivery" {
		return role
	}
	role.Sessions = append([]RoleSessionState{}, role.Sessions...)
	found := false
	for i := range role.Sessions {
		if role.Sessions[i].SessionKey == ev.SessionKey {
			role.Sessions[i].Status = ev.Status
			role.Sessions[i].Activity = ev.Activity
			role.Sessions[i].Busy = ev.Status == "working" || ev.Status == "thinking"
			found = true
		}
	}
	if !found {
		role.Sessions = append(role.Sessions, RoleSessionState{SessionKey: ev.SessionKey, Status: ev.Status, Activity: ev.Activity, Busy: ev.Status == "working" || ev.Status == "thinking"})
	}
	mergeRoleState(&role)
	return role
}
