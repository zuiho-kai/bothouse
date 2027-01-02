package core

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// ContinueSession is a sentinel value for AgentSessionID that tells the agent
// to use --continue (resume most recent session) instead of a specific session ID.
const ContinueSession = "__continue__"

// Session tracks one conversation between a user and the agent.
type Session struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	AgentSessionID      string   `json:"agent_session_id"`
	AgentType           string   `json:"agent_type,omitempty"`
	PastAgentSessionIDs []string `json:"past_agent_session_ids,omitempty"`
	LastModel           string   `json:"last_model,omitempty"` // model reported on the last successful turn
	// ActiveProvider is the agent provider name that was active when this
	// session last took a turn. It is restored before --resume so that a
	// cc-connect process restart does not silently drop a user's
	// `/provider switch` (the agent_session_id survives on disk while the
	// in-memory active provider does not). Empty means "no explicit choice
	// — use whatever the agent's default is".
	ActiveProvider string `json:"active_provider,omitempty"`
	// History is kept in memory in full and stored in the session's own append-only file
	// (session_history.go), not in the store file. The JSON tag only reads store files written by
	// an older bridge, for the one-time migration.
	History []HistoryEntry `json:"history,omitempty"`
	// histSaved is how many History entries are already in the history file; histRewrite is set
	// when History changed other than by appending (clear, merge), so the file is replaced.
	histSaved   int
	histRewrite bool
	// Successful external text sends awaiting delivery to this conversation's model.
	PendingOutbound []ChannelHistoryMessage `json:"pending_outbound,omitempty"`
	CreatedAt       time.Time               `json:"created_at"`
	UpdatedAt       time.Time               `json:"updated_at"`
	// LastUserActivity records when a real user message was last received.
	// Unlike UpdatedAt (bumped by every session.Unlock including heartbeats and
	// unsolicited agent output), this field is only updated when the engine
	// processes an actual incoming user message. It is used by reset_on_idle_mins
	// so that automated activity cannot prevent idle session rotation.
	LastUserActivity time.Time `json:"last_user_activity,omitempty"`
	// LastSeenMsgID is the newest platform message this session has been shown
	// (maomao fork, channel backfill). Persisted so a restart still knows what
	// the agent missed while cc-connect was down.
	LastSeenMsgID string `json:"last_seen_msg_id,omitempty"`
	// Side marks a one-off cron/timer run session (NewSideSession, maomao fork). Its posts are
	// not the channel's main session's own text, so they are not marked agent output platform-wide.
	Side bool `json:"side,omitempty"`
	// TurnCtx records which per-turn context blocks the agent's current context
	// already holds (maomao fork), so each is sent once per context, not every turn.
	TurnCtx *TurnCtxSent `json:"turn_ctx,omitempty"`
	// HandoffFrom is the agent session a fresh context should inherit from on
	// its first turn (maomao fork): set by /new, a cold-cache fresh start or a
	// failed resume, cleared once the handoff is sent.
	HandoffFrom   string `json:"handoff_from,omitempty"`
	HandoffReason string `json:"handoff_reason,omitempty"`
	// ContextWindow is the window the CLI reported for agent session ContextWindowOf; kept so that a
	// bridge restart does not fall back to the 200k guess and swap a 1M context at 140k (#2521).
	ContextWindow   int    `json:"context_window,omitempty"`
	ContextWindowOf string `json:"context_window_of,omitempty"`
	// TaskHandoff is the workspace handoff (teamHandoffID) this conversation works on; see freshForNewTask.
	TaskHandoff string `json:"task_handoff,omitempty"`
	// Interrupted is the request of a turn that ended in an error (interrupted_turn.go, #1514).
	Interrupted *InterruptedTurn `json:"interrupted,omitempty"`

	mu           sync.Mutex    `json:"-"`
	busy         bool          `json:"-"`
	idle         chan struct{} // created only while a Next reservation waits for this session
	handoffTaken [2]string     // taken by a turn not yet sent (maomao fork)
	// maomao fork: the lead handoff block assembled into a turn that has not
	// yet returned a successful result (#274). It becomes part of TurnCtxSent
	// only when the turn succeeds; a failed turn drops it so the next turn
	// gets the complete record again.
	leadHandoffTaken     string
	leadHandoffTakenAt   time.Time
	leadHandoffTakenSnap *LeadHandoffSnapshot
	freshCtx             bool              // maomao fork: agent started without resume; see freshContextImages
	freshTaken           bool              // freshCtx taken by a turn not yet sent
	skipFreshImages      bool              // suppress freshContextImages once after an image-limit rotation
	memCtx               bool              // maomao fork: give the next turn the bot's MEMORY.md (memoryBlock)
	memTaken             bool              // memCtx taken by a turn not yet sent
	onceTaken            map[string]string // TurnCtxSent.Once marks a turn not yet sent replaced (injectBlock)
	noteDue              string            // agent session near its size limit: ask it for a handoff note (handoff_note.go)
	// maomao fork: posts up to freshDoneUpTo already went to an earlier fresh context
	// (freshContextImages); freshDonePending replaces it once the turn is sent.
	freshDoneUpTo, freshDonePending string
	// preTurn holds what people said while this conversation's turn was being prepared, before its
	// first prompt went out (#2711, preturn.go); open is false between turns. Guarded by mu.
	preTurn preTurnHold
	// backfillMu makes reading the channel since last seen and marking it seen one step, so
	// two messages arriving together do not both deliver the same posts and images (maomao fork).
	backfillMu       sync.Mutex
	outboundTaken    int              // prefix captured by takeOutboundContext, settled with other prompt blocks
	interruptedTaken *InterruptedTurn // taken by a turn not yet sent (takeInterrupted)
	// approveAll remembers an in-memory "allow all for this session" grant across
	// turn-end and idle process closes. Never persisted; cleared on reset, mode or
	// account change, explicit recycle, or bridge restart.
	approveAll            bool
	approveAllMode        string
	approveAllAccountHome string
}

// TurnCtxSent is what has been put into one agent context (maomao fork). It is
// dropped whenever that context is: the agent session id is cleared or switched
// to another conversation, or the agent compacts. A --resume that only forks a
// new id keeps it.
type TurnCtxSent struct {
	delivery    *contextDelivery
	TaskReceipt *taskReceipt `json:"task_receipt,omitempty"`
	// Epoch names this agent context to the gate (POST /context "epoch"); the gate keeps what it
	// already pushed per (key, bot, epoch) and returns only new entries. A new context gets a new
	// epoch because TurnCtx is dropped with it (11-03: the gate alone decides what was pushed).
	Epoch string `json:"epoch,omitempty"`
	// Continued: the chat goes on from an earlier context (full, compacted, resume failed), so the gate
	// does not take its first message for the opening one (#2488). See next.
	Continued      bool            `json:"continued,omitempty"`
	ReferenceSince time.Time       `json:"-"` // deliberately unknown after a bridge restart
	ReferenceIDs   map[string]bool `json:"-"` // agent output sent by this context only
	// LeadHandoff is the switch record this agent context already received, and
	// LeadHandoffAt is the time of its last update block (#274). Both are reset
	// with the rest of TurnCtx when the agent context is replaced.
	LeadHandoff   string    `json:"lead_handoff,omitempty"`
	LeadHandoffAt time.Time `json:"lead_handoff_at,omitempty"`
	// Once: block name → key of every once-per-context block this context got (inject.go).
	Once map[string]string `json:"once,omitempty"`
	// ContextTokens is the agent's last reported prompt size, for agents that do not report
	// compaction (checkRulesContext).
	ContextTokens int `json:"context_tokens,omitempty"`
	// ReplyTasks: the work (reply_task.go key) whose background a reply already brought.
	ReplyTasks []string `json:"reply_tasks,omitempty"`
}

func (s *Session) TryLock() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return false
	}
	s.busy = true
	return true
}

// lockOrWait takes an idle session and returns nil. Otherwise it subscribes
// to the next release under the same mutex so no wake-up can be lost.
func (s *Session) lockOrWait() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.busy {
		s.busy = true
		return nil
	}
	if s.idle == nil {
		s.idle = make(chan struct{})
	}
	return s.idle
}

// Busy reports whether the session is currently locked for an in-flight turn.
// Used by commands (e.g. /ps) that only make sense while a task is running.
func (s *Session) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

func (s *Session) Unlock() {
	s.unlock(true)
}

func (s *Session) UnlockWithoutUpdate() {
	s.unlock(false)
}

func (s *Session) unlock(update bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	if s.idle != nil {
		close(s.idle)
		s.idle = nil
	}
	if update {
		s.UpdatedAt = time.Now()
	}
}

func (s *Session) AddHistory(role, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.History = append(s.History, HistoryEntry{
		Role:      role,
		Content:   content,
		Timestamp: time.Now(),
	})
}

// recordPastAgentSessionID saves the current AgentSessionID to PastAgentSessionIDs
// so it remains visible in KnownAgentSessionIDs after the ID is replaced or cleared.
// Must be called with s.mu held.
func (s *Session) recordPastAgentSessionID() {
	if s.AgentSessionID == "" || s.AgentSessionID == ContinueSession {
		return
	}
	for _, past := range s.PastAgentSessionIDs {
		if past == s.AgentSessionID {
			return
		}
	}
	s.PastAgentSessionIDs = append(s.PastAgentSessionIDs, s.AgentSessionID)
}

// SetAgentInfo atomically sets the agent session ID, agent type, and name.
func (s *Session) SetAgentInfo(agentSessionID, agentType, name string) {
	if agentSessionID == ContinueSession {
		agentSessionID = ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AgentSessionID != agentSessionID {
		s.recordPastAgentSessionID()
		s.TurnCtx = nil // switched to another conversation
	}
	s.AgentSessionID = agentSessionID
	s.AgentType = agentType
	s.Name = name
}

// GetAgentSessionID atomically reads the agent session ID.
func (s *Session) GetLastSeenMsgID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastSeenMsgID
}

func (s *Session) SetLastSeenMsgID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LastSeenMsgID = id
}

// next is the record for the context that replaces t in the same conversation: nothing sent yet, but
// if the gate was already asked in t (or before it), the conversation had its opening message.
// /new and the like make a new Session instead, which starts without a record.
func (t *TurnCtxSent) next() *TurnCtxSent {
	if t == nil || (t.Epoch == "" && !t.Continued) {
		return nil
	}
	return &TurnCtxSent{Continued: true}
}

func (t *TurnCtxSent) clone() *TurnCtxSent {
	if t == nil {
		return nil
	}
	c := *t
	c.delivery = nil
	if t.Once != nil {
		c.Once = make(map[string]string, len(t.Once))
		for k, v := range t.Once {
			c.Once[k] = v
		}
	}
	if t.ReferenceIDs != nil {
		c.ReferenceIDs = make(map[string]bool, len(t.ReferenceIDs))
		for id, sent := range t.ReferenceIDs {
			c.ReferenceIDs[id] = sent
		}
	}
	return &c
}

// UpdateTurnCtx runs fn on the record for the agent's current context.
func (s *Session) UpdateTurnCtx(fn func(*TurnCtxSent)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.TurnCtx == nil {
		s.TurnCtx = &TurnCtxSent{}
	}
	fn(s.TurnCtx)
}

// noteContextTokens records the agent's prompt size; a drop below half the last one is a
// compaction, so the context forgets what was sent (checkRulesContext).
func (s *Session) noteContextTokens(tokens int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.TurnCtx == nil {
		s.TurnCtx = &TurnCtxSent{}
	}
	if tokens*rulesCompactedRatio < s.TurnCtx.ContextTokens {
		s.TurnCtx = &TurnCtxSent{Continued: s.TurnCtx.next() != nil}
	}
	s.TurnCtx.ContextTokens = tokens
}

// ResetTurnCtx forgets what was sent: the agent's context was compacted or replaced.
func (s *Session) ResetTurnCtx() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TurnCtx = s.TurnCtx.next()
}

// startNewConversation makes the next message count as an opening one (Continued).
func (s *Session) startNewConversation() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TurnCtx = nil
}

func (s *Session) GetAgentSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.AgentSessionID
}

func (s *Session) SetLastModel(model string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LastModel = model
}

// SetName atomically updates the session's display name. The management
// API used to write s.Name directly, which raced with GetName / listing
// handlers that read it under s.mu.
func (s *Session) SetName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Name = name
}

// GetName atomically reads the session name.
func (s *Session) GetName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Name
}

// TouchUserActivity records the current time as the last user-driven activity
// on this session. Call this once per incoming user message, after the idle
// reset check, so that only real user interactions reset the idle timer.
func (s *Session) TouchUserActivity() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LastUserActivity = time.Now()
}

// GetLastUserActivity returns when the last real user message was received.
// Returns zero time if no user message has been processed yet.
func (s *Session) GetLastUserActivity() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastUserActivity
}

func (s *Session) GetUpdatedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.UpdatedAt
}

// SetActiveProvider atomically records the provider name the user last
// switched to for this session. Pass an empty string to clear the choice
// (e.g. on `/provider clear`). Callers are expected to call
// SessionManager.Save() afterwards so the value survives a process restart.
func (s *Session) SetActiveProvider(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ActiveProvider = name
}

// GetActiveProvider atomically reads the provider name the user last
// switched to for this session. Empty means "no explicit choice".
func (s *Session) GetActiveProvider() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ActiveProvider
}

// SetAgentSessionID atomically sets the agent session ID and agent type.
// The ContinueSession sentinel is never persisted — it is only used transiently
// when starting an agent (see engine); storing it on disk breaks resume (#255).
// When the existing ID is replaced or cleared, it is saved to PastAgentSessionIDs
// so filterOwnedSessions continues to recognise the session.
func (s *Session) SetAgentSessionID(id, agentType string) {
	if id == ContinueSession {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AgentSessionID != id {
		s.recordPastAgentSessionID()
	}
	if id == "" {
		s.TurnCtx = s.TurnCtx.next() // the next process starts with an empty context
		s.clearApproveAllLocked()
	}
	s.AgentSessionID = id
	s.AgentType = agentType
}

func (s *Session) setApproveAll(mode, accountHome string) {
	s.mu.Lock()
	s.approveAll = true
	s.approveAllMode = mode
	s.approveAllAccountHome = accountHome
	s.mu.Unlock()
}

func (s *Session) clearApproveAll() {
	s.mu.Lock()
	s.clearApproveAllLocked()
	s.mu.Unlock()
}

func (s *Session) clearApproveAllLocked() {
	s.approveAll = false
	s.approveAllMode = ""
	s.approveAllAccountHome = ""
}

func (s *Session) checkApproveAll(mode, accountHome string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.approveAll {
		return false
	}
	if s.approveAllMode != mode || s.approveAllAccountHome != accountHome {
		s.clearApproveAllLocked()
		return false
	}
	return true
}

func (sm *SessionManager) clearAllApproveAll() {
	if sm == nil {
		return
	}
	sm.mu.RLock()
	sessions := make([]*Session, 0, len(sm.sessions))
	for _, s := range sm.sessions {
		if s != nil {
			sessions = append(sessions, s)
		}
	}
	sm.mu.RUnlock()
	for _, s := range sessions {
		s.clearApproveAll()
	}
}

// CompareAndSetAgentSessionID sets the agent session ID only if it is currently
// empty or still holds the erroneous persisted ContinueSession sentinel.
// Returns true if the value was set, false if a real session ID was already stored.
func (s *Session) CompareAndSetAgentSessionID(id, agentType string) bool {
	if id == "" || id == ContinueSession {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.AgentSessionID != "" && s.AgentSessionID != ContinueSession {
		return false
	}
	s.AgentSessionID = id
	s.AgentType = agentType
	return true
}

func (s *Session) stripContinueSessionSentinel() {
	s.mu.Lock()
	if s.AgentSessionID == ContinueSession {
		s.AgentSessionID = ""
	}
	s.mu.Unlock()
}

func (s *Session) ClearHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.History = nil
	s.histRewrite = true
}

// HistoryLen returns the current number of history entries.
func (s *Session) HistoryLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.History)
}

// GetHistory returns the last n entries. If n <= 0, returns all.
func (s *Session) GetHistory(n int) []HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := len(s.History)
	if n <= 0 || n > total {
		n = total
	}
	out := make([]HistoryEntry, n)
	copy(out, s.History[total-n:])
	return out
}

// UserMeta stores human-readable display info for a session key.
type UserMeta struct {
	UserName string `json:"user_name,omitempty"`
	ChatName string `json:"chat_name,omitempty"`
	// Direct: a private chat with the bot. `bothouse sessions` hides it from other roles.
	Direct bool `json:"direct,omitempty"`
}

// snapshotVersion tracks the schema version so we can detect data saved by
// older code that didn't persist all migration flags.
//   - 0 (missing): original format or early PastIDTracking-only format
//   - 1: full LegacyData persistence
const snapshotVersion = 1

// sessionSnapshot is the JSON-serializable state of the SessionManager.
type sessionSnapshot struct {
	Sessions       map[string]*Session  `json:"sessions"`
	ActiveSession  map[string]string    `json:"active_session"`
	UserSessions   map[string][]string  `json:"user_sessions"`
	Counter        int64                `json:"counter"`
	SessionNames   map[string]string    `json:"session_names,omitempty"`    // agent session ID → custom name
	UserMeta       map[string]*UserMeta `json:"user_meta,omitempty"`        // sessionKey → display info
	PastIDTracking bool                 `json:"past_id_tracking,omitempty"` // true once PastAgentSessionIDs is supported
	LegacyData     bool                 `json:"legacy_data,omitempty"`      // true while pre-fix sessions exist
	Version        int                  `json:"version,omitempty"`          // schema version for migration detection
	// PastAgentSessionIDs keeps the agent session IDs of records a workspace reset removed.
	PastAgentSessionIDs []string `json:"past_agent_session_ids,omitempty"`
}

// SessionManager supports multiple named sessions per user with active-session tracking.
// It can persist state to a JSON file and reload on startup.
type SessionManager struct {
	resetEpoch    string
	activation    map[string]string
	resetting     map[string]bool
	mu            sync.RWMutex
	sessions      map[string]*Session
	activeSession map[string]string
	userSessions  map[string][]string
	sessionNames  map[string]string    // agent session ID → custom name
	userMeta      map[string]*UserMeta // sessionKey → display info
	counter       int64
	storePath     string   // empty = no persistence
	pastAgentIDs  []string // agent session IDs of removed records (resetActiveSession)
	saveBuf       []byte   // reusable compact snapshot encoding buffer, guarded by mu

	// legacyData is true when sessions were loaded from a snapshot that
	// predates PastAgentSessionIDs tracking. In this state, many sessions
	// may have lost their AgentSessionID through /new or provider switches.
	// KnownAgentSessionIDs returns nil to disable filterOwnedSessions.
	legacyData bool
}

func NewSessionManager(storePath string) *SessionManager {
	sm := &SessionManager{
		resetEpoch:    rand.Text(),
		activation:    make(map[string]string),
		resetting:     make(map[string]bool),
		sessions:      make(map[string]*Session),
		activeSession: make(map[string]string),
		userSessions:  make(map[string][]string),
		sessionNames:  make(map[string]string),
		userMeta:      make(map[string]*UserMeta),
		storePath:     storePath,
	}
	if storePath != "" {
		sm.load()
	}
	return sm
}

// StorePath returns the file path used for session persistence.
func (sm *SessionManager) StorePath() string {
	return sm.storePath
}

func (sm *SessionManager) nextID() string {
	sm.counter++
	return fmt.Sprintf("s%d", sm.counter)
}

func (sm *SessionManager) GetOrCreateActive(userKey string) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if s := sm.sessions[sm.activeSession[userKey]]; s != nil {
		return s
	}
	s := sm.createLocked(userKey, "default")
	sm.saveLocked()
	return s
}

// Resolve the selected storage ID under the same lock as the active mapping.
// Never create a default or silently pick its successor for a guarded send.
func (sm *SessionManager) activeForMessage(userKey string, target *bridgeSessionTarget) *Session {
	if target == nil {
		return sm.GetOrCreateActive(userKey)
	}
	if target.manager != sm {
		target.reject("")
		return nil
	}
	if target.id == "" {
		session := sm.GetOrCreateActive(userKey)
		target.id = session.ID
		target.bound(session.ID)
		return session
	}
	sm.mu.RLock()
	active := sm.activeSession[userKey]
	session := sm.sessions[active]
	sm.mu.RUnlock()
	if active == target.id && session != nil {
		return session
	}
	target.reject(active)
	return nil
}

func (sm *SessionManager) NewSession(userKey, name string) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	s := sm.createLocked(userKey, name)
	sm.saveLocked()
	return s
}

// NewSideSession registers a new session for userKey without changing the active
// session. Used for isolated one-off runs (e.g. cron with session_mode=new_per_run)
// so the user's current chat remains the default target for normal messages.
func (sm *SessionManager) NewSideSession(userKey, name string) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	id := sm.nextID()
	now := time.Now()
	s := &Session{
		ID:        id,
		Name:      name,
		CreatedAt: now,
		UpdatedAt: now,
		Side:      true,
		// A fresh id never inherits a history file left behind under the same name.
		histRewrite: true,
	}
	sm.sessions[id] = s
	sm.userSessions[userKey] = append(sm.userSessions[userKey], id)
	sm.saveLocked()
	return s
}

func (sm *SessionManager) createLocked(userKey, name string) *Session {
	id := sm.nextID()
	now := time.Now()
	s := &Session{
		ID:        id,
		Name:      name,
		CreatedAt: now,
		UpdatedAt: now,
		// A fresh id never inherits a history file left behind under the same name.
		histRewrite: true,
	}
	sm.sessions[id] = s
	sm.setActiveLocked(userKey, id)
	sm.userSessions[userKey] = append(sm.userSessions[userKey], id)
	return s
}

func (sm *SessionManager) SwitchSession(userKey, target string) (*Session, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	for _, sid := range sm.userSessions[userKey] {
		s := sm.sessions[sid]
		if s != nil && (s.ID == target || s.Name == target) {
			sm.setActiveLocked(userKey, s.ID)
			sm.saveLocked()
			return s, nil
		}
	}
	return nil, fmt.Errorf("session %q not found", target)
}

// SwitchToAgentSession finds or creates an internal session that maps to the
// given agent session ID. If an existing session already references agentSID,
// it becomes the active session. Otherwise a new session is created so the
// previous session's AgentSessionID is preserved in KnownAgentSessionIDs.
func (sm *SessionManager) SwitchToAgentSession(userKey, agentSID, agentName, summary string) *Session {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	for _, sid := range sm.userSessions[userKey] {
		s := sm.sessions[sid]
		if s == nil {
			continue
		}
		s.mu.Lock()
		aid := s.AgentSessionID
		s.mu.Unlock()
		if aid == agentSID {
			sm.setActiveLocked(userKey, s.ID)
			sm.saveLocked()
			return s
		}
	}

	s := sm.createLocked(userKey, summary)
	s.SetAgentInfo(agentSID, agentName, summary)
	sm.saveLocked()
	return s
}

func (sm *SessionManager) ListSessions(userKey string) []*Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	ids := sm.userSessions[userKey]
	out := make([]*Session, 0, len(ids))
	for _, sid := range ids {
		if s, ok := sm.sessions[sid]; ok {
			out = append(out, s)
		}
	}
	return out
}

func (sm *SessionManager) ActiveSessionID(userKey string) string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.activeSession[userKey]
}

// SetSessionName sets a custom display name for an agent session.
func (sm *SessionManager) SetSessionName(agentSessionID, name string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if name == "" {
		delete(sm.sessionNames, agentSessionID)
	} else {
		sm.sessionNames[agentSessionID] = name
	}
	sm.saveLocked()
}

// GetSessionName returns the custom name for an agent session, or "".
func (sm *SessionManager) GetSessionName(agentSessionID string) string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.sessionNames[agentSessionID]
}

// UpdateUserMeta updates the human-readable metadata for a session key.
// Only non-empty fields are applied (merge behavior).
func (sm *SessionManager) UpdateUserMeta(sessionKey, userName, chatName string) {
	if userName == "" && chatName == "" {
		return
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	meta, ok := sm.userMeta[sessionKey]
	if !ok {
		meta = &UserMeta{}
		sm.userMeta[sessionKey] = meta
	}
	if userName != "" {
		meta.UserName = userName
	}
	if chatName != "" {
		meta.ChatName = chatName
	}
}

// MarkDirect records that sessionKey is a private chat with the bot.
func (sm *SessionManager) MarkDirect(sessionKey string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	meta, ok := sm.userMeta[sessionKey]
	if !ok {
		meta = &UserMeta{}
		sm.userMeta[sessionKey] = meta
	}
	meta.Direct = true
}

// GetUserMeta returns a copy of the stored metadata for a session key, or nil.
func (sm *SessionManager) GetUserMeta(sessionKey string) *UserMeta {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	m := sm.userMeta[sessionKey]
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

// AllSessions returns all sessions across all user keys.
func (sm *SessionManager) AllSessions() []*Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	out := make([]*Session, 0, len(sm.sessions))
	for _, s := range sm.sessions {
		out = append(out, s)
	}
	return out
}

func (sm *SessionManager) latestActiveSession() (string, *Session, time.Time) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	var key string
	var latest *Session
	var latestAt time.Time
	for sessionKey, id := range sm.activeSession {
		session := sm.sessions[id]
		if session == nil {
			continue
		}
		session.mu.Lock()
		at := session.UpdatedAt
		if session.LastUserActivity.After(at) {
			at = session.LastUserActivity
		}
		if n := len(session.History); n > 0 && session.History[n-1].Timestamp.After(at) {
			at = session.History[n-1].Timestamp
		}
		session.mu.Unlock()
		if at.After(latestAt) || at.Equal(latestAt) && (key == "" || sessionKey < key) {
			key, latest, latestAt = sessionKey, session, at
		}
	}
	return key, latest, latestAt
}

// KnownAgentSessionIDs returns the set of agent session IDs tracked by cc-connect.
// This is used to filter agent.ListSessions() output to only sessions owned by
// cc-connect, excluding sessions created by external CLI usage in the same work_dir.
// It includes both current and historical agent session IDs so that sessions whose
// IDs were cleared (e.g. after /new or provider switch) remain visible.
//
// Legacy data: when the snapshot was written before PastAgentSessionIDs tracking
// existed, many sessions may have silently lost their IDs through /new or provider
// switches. Returns nil unconditionally while legacyData is true, disabling
// filterOwnedSessions. legacyData is only cleared once every session has at least
// one tracked ID (current or past), meaning the data has been fully migrated.
func (sm *SessionManager) KnownAgentSessionIDs() map[string]struct{} {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if sm.legacyData {
		return nil
	}
	ids := make(map[string]struct{})
	for _, s := range sm.sessions {
		s.mu.Lock()
		if s.AgentSessionID != "" {
			ids[s.AgentSessionID] = struct{}{}
		}
		for _, past := range s.PastAgentSessionIDs {
			ids[past] = struct{}{}
		}
		s.mu.Unlock()
	}
	for _, past := range sm.pastAgentIDs {
		ids[past] = struct{}{}
	}
	return ids
}

// SessionKeyMap returns a mapping from session ID to the user key (session_key) it belongs to,
// plus active session IDs for each user key.
func (sm *SessionManager) SessionKeyMap() (idToKey map[string]string, activeIDs map[string]bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	idToKey = make(map[string]string, len(sm.sessions))
	activeIDs = make(map[string]bool)
	for userKey, ids := range sm.userSessions {
		for _, sid := range ids {
			idToKey[sid] = userKey
		}
		if aid, ok := sm.activeSession[userKey]; ok {
			activeIDs[aid] = true
		}
	}
	return
}

// FindByID looks up a session by its internal ID across all users.
func (sm *SessionManager) FindByID(id string) *Session {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.sessions[id]
}

// DeleteByID removes a session by its internal ID from all tracking structures.
func (sm *SessionManager) DeleteByID(id string) bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if _, ok := sm.sessions[id]; !ok {
		return false
	}
	sm.deleteByIDLocked(id)
	sm.saveLocked()
	return true
}

// DeleteByAgentSessionID removes all local sessions mapped to the given
// agent session ID. It returns the number of removed local sessions.
func (sm *SessionManager) DeleteByAgentSessionID(agentSessionID string) int {
	if agentSessionID == "" {
		return 0
	}

	sm.mu.Lock()
	defer sm.mu.Unlock()

	removed := 0
	for id, s := range sm.sessions {
		s.mu.Lock()
		matched := s.AgentSessionID == agentSessionID
		s.mu.Unlock()
		if !matched {
			continue
		}
		sm.deleteByIDLocked(id)
		removed++
	}
	if removed > 0 {
		sm.saveLocked()
	}
	return removed
}

func (sm *SessionManager) deleteByIDLocked(id string) {
	sm.removeSessionRecordLocked(id)
	for userKey, ids := range sm.userSessions {
		for i, sid := range ids {
			if sid == id {
				sm.userSessions[userKey] = append(ids[:i], ids[i+1:]...)
				break
			}
		}
		if sm.activeSession[userKey] == id {
			sm.setActiveLocked(userKey, "")
		}
	}
}

func (sm *SessionManager) removeSessionRecordLocked(id string) {
	delete(sm.sessions, id)
	if sm.storePath != "" {
		if err := os.Remove(sessionHistoryPath(sm.storePath, id)); err != nil && !os.IsNotExist(err) {
			slog.Warn("session: failed to remove history file", "session", id, "error", err)
		}
	}
}

func (sm *SessionManager) recordPastAgentIDLocked(id string) {
	if id == "" || id == ContinueSession || slices.Contains(sm.pastAgentIDs, id) {
		return
	}
	sm.pastAgentIDs = append(sm.pastAgentIDs, id)
}

// PruneChannel removes persisted sessions for a permanently gone channel (e.g., HTTP 404
// Unknown Channel), preserving every associated agent session ID in pastAgentIDs so usage
// accounting remains accurate. Returns the number of removed session records.
func (sm *SessionManager) PruneChannel(chat string) int {
	if sm == nil || chat == "" {
		return 0
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()

	var matchedKeys []string
	for k := range sm.userSessions {
		if chatOf(k) == chat {
			matchedKeys = append(matchedKeys, k)
		}
	}
	for k := range sm.activeSession {
		if chatOf(k) == chat && !slices.Contains(matchedKeys, k) {
			matchedKeys = append(matchedKeys, k)
		}
	}
	for k := range sm.userMeta {
		if chatOf(k) == chat && !slices.Contains(matchedKeys, k) {
			matchedKeys = append(matchedKeys, k)
		}
	}
	if len(matchedKeys) == 0 {
		return 0
	}
	pruned := 0
	for _, k := range matchedKeys {
		for _, sid := range sm.userSessions[k] {
			if s := sm.sessions[sid]; s != nil {
				s.mu.Lock()
				agentID := s.AgentSessionID
				past := slices.Clone(s.PastAgentSessionIDs)
				s.mu.Unlock()
				sm.recordPastAgentIDLocked(agentID)
				for _, pid := range past {
					sm.recordPastAgentIDLocked(pid)
				}
			}
			sm.removeSessionRecordLocked(sid)
			pruned++
		}
		delete(sm.userSessions, k)
		delete(sm.activeSession, k)
		delete(sm.userMeta, k)
		delete(sm.activation, k)
		delete(sm.resetting, k)
	}
	sm.saveLocked()
	return pruned
}

// keepPastAgentIDsLocked takes over the agent session IDs of records removed from userKey. They go
// to userKey's active session: readers of the store file (channel isolation, scoring) tell which
// chat a transcript belongs to by the record that lists it. Without one they stay with the manager.
func (sm *SessionManager) keepPastAgentIDsLocked(userKey string, ids []string) {
	active := sm.sessions[sm.activeSession[userKey]]
	if active == nil {
		for _, id := range ids {
			sm.recordPastAgentIDLocked(id)
		}
		return
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	for _, id := range ids {
		if id != "" && id != ContinueSession && !slices.Contains(active.PastAgentSessionIDs, id) {
			active.PastAgentSessionIDs = append(active.PastAgentSessionIDs, id)
		}
	}
}

// dropEmptySessionLocked removes s when it holds no conversation and no turn is
// running in it (a starting side run has no agent ID yet). The caller passes the
// returned past agent IDs to keepPastAgentIDsLocked: usage import and /list go by them.
func (sm *SessionManager) dropEmptySessionLocked(s *Session) (pastIDs []string, dropped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy || s.AgentSessionID != "" || len(s.History) != 0 || s.HandoffFrom != "" || len(s.PendingOutbound) != 0 {
		return nil, false
	}
	if !s.histRewrite && sm.storePath != "" {
		hasDisk, err := hasSessionHistoryFile(sm.storePath, s.ID)
		if err != nil {
			slog.Warn("session: failed to check history file before pruning; keeping record", "session", s.ID, "error", err)
			return nil, false
		}
		if hasDisk {
			return nil, false
		}
	}
	sm.removeSessionRecordLocked(s.ID)
	return s.PastAgentSessionIDs, true
}

// pruneEmptyUserSessionsLocked removes inactive sessions for userKey that hold no
// conversation and have no running turn, keeping their past agent session IDs.
func (sm *SessionManager) pruneEmptyUserSessionsLocked(userKey string) {
	active := sm.activeSession[userKey]
	ids := sm.userSessions[userKey]
	kept := ids[:0]
	var pastIDs []string
	for _, sid := range ids {
		if sid == active {
			kept = append(kept, sid)
			continue
		}
		s := sm.sessions[sid]
		if s == nil {
			continue
		}
		if past, dropped := sm.dropEmptySessionLocked(s); dropped {
			pastIDs = append(pastIDs, past...)
			continue
		}
		kept = append(kept, sid)
	}
	sm.keepPastAgentIDsLocked(userKey, pastIDs)
	if len(kept) == 0 {
		delete(sm.userSessions, userKey)
	} else {
		sm.userSessions[userKey] = kept
	}
}

// resetActiveSession atomically clears and detaches userKey's active session
// when it still matches expected and expectedAgentID. Superseded empty records
// for userKey are removed so repeated resets keep retained sessions bounded.
// When retire is true and no non-empty records remain for userKey, the key
// itself is retired instead of creating a placeholder session; a subsequent
// GetOrCreateActive allocates a fresh ID.
func (sm *SessionManager) resetActiveSession(userKey string, expected *Session, expectedAgentID string, retire, save bool) (*Session, bool) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	cur := sm.sessions[sm.activeSession[userKey]]
	if cur == nil || cur != expected {
		return nil, false
	}

	cur.mu.Lock()
	if cur.AgentSessionID != expectedAgentID {
		cur.mu.Unlock()
		return nil, false
	}
	cur.recordPastAgentSessionID()
	cur.AgentSessionID = ""
	cur.AgentType = ""
	cur.History = nil
	cur.histRewrite = true
	cur.HandoffFrom = ""
	cur.HandoffReason = ""
	cur.handoffTaken = [2]string{}
	cur.TurnCtx = nil
	cur.clearApproveAllLocked()
	cur.mu.Unlock()

	sm.setActiveLocked(userKey, "")
	sm.pruneEmptyUserSessionsLocked(userKey)
	kept := sm.userSessions[userKey]

	var fresh *Session
	if retire && len(kept) == 0 {
		delete(sm.userMeta, userKey)
		delete(sm.activation, userKey)
	} else {
		fresh = sm.createLocked(userKey, "")
	}
	if save {
		sm.saveLocked()
	}
	return fresh, true
}

// Save persists current state to disk. Safe to call from outside (e.g. after message processing).
// It takes the write lock like every other saveLocked caller: saveLocked writes legacyData, and
// two saves running at once could land an older snapshot on disk after a newer one.
func (sm *SessionManager) Save() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.saveLocked()
}

func trimTrailingNewline(buf *bytes.Buffer) {
	b := buf.Bytes()
	if n := len(b); n > 0 && b[n-1] == '\n' {
		buf.Truncate(n - 1)
	}
}

func needsJSONEscape(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == '"' || c == '\\' || c >= 0x80 {
			return true
		}
	}
	return false
}

func appendJSONString(buf *bytes.Buffer, enc *json.Encoder, s string) error {
	if !needsJSONEscape(s) {
		buf.WriteByte('"')
		buf.WriteString(s)
		buf.WriteByte('"')
		return nil
	}
	if err := enc.Encode(s); err != nil {
		return err
	}
	trimTrailingNewline(buf)
	return nil
}

func appendJSONTime(buf *bytes.Buffer, t time.Time) {
	var scratch [64]byte
	b := append(scratch[:0], '"')
	b = t.AppendFormat(b, time.RFC3339Nano)
	b = append(b, '"')
	buf.Write(b)
}

func appendJSONStringField(buf *bytes.Buffer, enc *json.Encoder, key, val string, omitempty bool) error {
	if omitempty && val == "" {
		return nil
	}
	buf.WriteString(`,"`)
	buf.WriteString(key)
	buf.WriteString(`":`)
	return appendJSONString(buf, enc, val)
}

func appendSessionDiskJSON(buf *bytes.Buffer, enc *json.Encoder, s *Session, agentSID string) error {
	buf.WriteString(`{"id":`)
	if err := appendJSONString(buf, enc, s.ID); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "name", s.Name, false); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "agent_session_id", agentSID, false); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "agent_type", s.AgentType, true); err != nil {
		return err
	}
	if len(s.PastAgentSessionIDs) > 0 {
		buf.WriteString(`,"past_agent_session_ids":[`)
		for i, pid := range s.PastAgentSessionIDs {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := appendJSONString(buf, enc, pid); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	}
	if err := appendJSONStringField(buf, enc, "last_model", s.LastModel, true); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "active_provider", s.ActiveProvider, true); err != nil {
		return err
	}
	if len(s.PendingOutbound) > 0 {
		buf.WriteString(`,"pending_outbound":`)
		if err := enc.Encode(s.PendingOutbound); err != nil {
			return err
		}
		trimTrailingNewline(buf)
	}
	buf.WriteString(`,"created_at":`)
	appendJSONTime(buf, s.CreatedAt)
	buf.WriteString(`,"updated_at":`)
	appendJSONTime(buf, s.UpdatedAt)
	if err := appendJSONStringField(buf, enc, "last_seen_msg_id", s.LastSeenMsgID, true); err != nil {
		return err
	}
	if s.Side {
		buf.WriteString(`,"side":true`)
	}
	if s.TurnCtx != nil {
		buf.WriteString(`,"turn_ctx":`)
		if err := enc.Encode(s.TurnCtx); err != nil {
			return err
		}
		trimTrailingNewline(buf)
	}
	if err := appendJSONStringField(buf, enc, "handoff_from", s.HandoffFrom, true); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "handoff_reason", s.HandoffReason, true); err != nil {
		return err
	}
	if s.ContextWindow != 0 {
		var num [32]byte
		buf.WriteString(`,"context_window":`)
		buf.Write(fmt.Appendf(num[:0], "%d", s.ContextWindow))
	}
	if err := appendJSONStringField(buf, enc, "context_window_of", s.ContextWindowOf, true); err != nil {
		return err
	}
	if err := appendJSONStringField(buf, enc, "task_handoff", s.TaskHandoff, true); err != nil {
		return err
	}
	buf.WriteByte('}')
	return nil
}

func (sm *SessionManager) saveLocked() {
	if sm.storePath == "" {
		return
	}

	buf := bytes.NewBuffer(sm.saveBuf[:0])
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)

	buf.WriteString(`{"sessions":{`)
	allTracked := sm.legacyData
	first := true
	for id, s := range sm.sessions {
		if !first {
			buf.WriteByte(',')
		}
		first = false
		if err := appendJSONString(buf, enc, id); err != nil {
			slog.Error("session: failed to marshal session id", "session", id, "error", err)
			return
		}
		buf.WriteByte(':')
		if s == nil {
			buf.WriteString("null")
			allTracked = false
			continue
		}

		s.mu.Lock()
		agentSID := s.AgentSessionID
		if agentSID == ContinueSession {
			agentSID = ""
			s.AgentSessionID = ""
		}
		s.flushHistoryLocked(sm.storePath, id) // history goes to the session's own file, not the snapshot
		if allTracked && agentSID == "" && len(s.PastAgentSessionIDs) == 0 {
			allTracked = false
		}
		err := appendSessionDiskJSON(buf, enc, s, agentSID)
		s.mu.Unlock()
		if err != nil {
			slog.Error("session: failed to marshal session", "session", id, "error", err)
			return
		}
	}

	// Auto-clear legacyData once every session has at least one tracked ID.
	if sm.legacyData && allTracked {
		sm.legacyData = false
		slog.Info("session: legacy data migration complete, filtering re-enabled")
	}

	encodeField := func(name string, v any) bool {
		buf.WriteString(`,"`)
		buf.WriteString(name)
		buf.WriteString(`":`)
		if err := enc.Encode(v); err != nil {
			slog.Error("session: failed to marshal field", "field", name, "error", err)
			return false
		}
		trimTrailingNewline(buf)
		return true
	}
	buf.WriteByte('}')
	if !encodeField("active_session", sm.activeSession) ||
		!encodeField("user_sessions", sm.userSessions) ||
		!encodeField("counter", sm.counter) {
		return
	}
	if len(sm.sessionNames) > 0 && !encodeField("session_names", sm.sessionNames) {
		return
	}
	if len(sm.userMeta) > 0 && !encodeField("user_meta", sm.userMeta) {
		return
	}
	buf.WriteString(`,"past_id_tracking":true`)
	if sm.legacyData {
		buf.WriteString(`,"legacy_data":true`)
	}
	if !encodeField("version", snapshotVersion) {
		return
	}
	if len(sm.pastAgentIDs) > 0 && !encodeField("past_agent_session_ids", sm.pastAgentIDs) {
		return
	}
	buf.WriteByte('}')

	data := buf.Bytes()
	if cap(data) > 64<<10 && cap(data) > len(data)*2 {
		sm.saveBuf = make([]byte, 0, len(data))
	} else {
		sm.saveBuf = data[:0]
	}
	if err := os.MkdirAll(filepath.Dir(sm.storePath), 0o755); err != nil {
		slog.Error("session: failed to create dir", "error", err)
		return
	}
	// A retiring process writes its own side file (handover.go), never the one the new process owns.
	if err := AtomicWriteFile(sessionSnapshotPath(sm.storePath), data, 0o644); err != nil {
		slog.Error("session: failed to write", "path", sm.storePath, "error", err)
	}
}

// mergeUserFrom takes over userKey's sessions from another process's snapshot file (a retiring
// process's side file, handover.go): their agent session ids and per-turn state, and which one is
// active. History is not in the snapshot (each session's own append-only file). Returns how many
// sessions were taken over; 0 when the file or the user is not there.
func (sm *SessionManager) mergeUserFrom(path, userKey string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var snap sessionSnapshot
	if json.Unmarshal(data, &snap) != nil {
		return 0
	}
	ids := snap.UserSessions[userKey]
	if len(ids) == 0 {
		return 0
	}
	sm.mu.Lock()
	defer sm.mu.Unlock()
	n := 0
	for _, id := range ids {
		src := snap.Sessions[id]
		if src == nil {
			continue
		}
		dst := sm.sessions[id]
		if dst == nil {
			dst = &Session{ID: id, Name: src.Name, CreatedAt: src.CreatedAt, Side: src.Side}
			sm.sessions[id] = dst
		}
		dst.mu.Lock()
		if src.UpdatedAt.Before(dst.UpdatedAt) {
			// #2521: every retiring process's snapshot lists every chat, also ones it last touched long
			// ago; that state put a chat back on the conversation it had several restarts earlier.
			dst.mu.Unlock()
			continue
		}
		dst.AgentSessionID = src.AgentSessionID
		dst.AgentType = src.AgentType
		dst.PastAgentSessionIDs = append([]string(nil), src.PastAgentSessionIDs...)
		dst.LastModel = src.LastModel
		dst.ActiveProvider = src.ActiveProvider
		dst.LastSeenMsgID = src.LastSeenMsgID
		dst.TurnCtx = src.TurnCtx.clone()
		dst.PendingOutbound = append([]ChannelHistoryMessage(nil), src.PendingOutbound...)
		dst.HandoffFrom, dst.HandoffReason = src.HandoffFrom, src.HandoffReason
		dst.ContextWindow, dst.ContextWindowOf = src.ContextWindow, src.ContextWindowOf
		dst.TaskHandoff = src.TaskHandoff
		if src.UpdatedAt.After(dst.UpdatedAt) {
			dst.UpdatedAt = src.UpdatedAt
		}
		dst.mu.Unlock()
		n++
	}
	if n == 0 {
		return 0 // all older than what this process has
	}
	if sm.userSessions == nil {
		sm.userSessions = map[string][]string{}
	}
	sm.userSessions[userKey] = append([]string(nil), ids...)
	if a := snap.ActiveSession[userKey]; a != "" {
		if sm.activeSession == nil {
			sm.activeSession = map[string]string{}
		}
		sm.activeSession[userKey] = a
	}
	if snap.Counter > sm.counter {
		sm.counter = snap.Counter
	}
	if n > 0 {
		sm.saveLocked()
	}
	return n
}

func (sm *SessionManager) load() {
	data, err := os.ReadFile(sm.storePath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Error("session: failed to read", "path", sm.storePath, "error", err)
		}
		return
	}
	var snap sessionSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		slog.Error("session: failed to unmarshal", "path", sm.storePath, "error", err)
		return
	}
	sm.sessions = snap.Sessions
	sm.activeSession = snap.ActiveSession
	sm.userSessions = snap.UserSessions
	sm.sessionNames = snap.SessionNames
	sm.userMeta = snap.UserMeta
	sm.counter = snap.Counter
	sm.pastAgentIDs = snap.PastAgentSessionIDs
	if snap.Version >= snapshotVersion {
		sm.legacyData = snap.LegacyData
	} else {
		// Snapshot was written before LegacyData persistence existed.
		sm.legacyData = !snap.PastIDTracking
		if !sm.legacyData {
			// PastIDTracking was set by a prior code version but LegacyData
			// wasn't persisted. Check for sessions that lost their IDs before
			// PastAgentSessionIDs tracking was available.
			for _, s := range sm.sessions {
				if s.AgentSessionID == "" && len(s.PastAgentSessionIDs) == 0 {
					sm.legacyData = true
					slog.Info("session: detected untracked sessions from prior data loss, enabling legacy mode")
					break
				}
			}
		}
	}

	if sm.sessions == nil {
		sm.sessions = make(map[string]*Session)
	}
	if sm.activeSession == nil {
		sm.activeSession = make(map[string]string)
	}
	if sm.userSessions == nil {
		sm.userSessions = make(map[string][]string)
	}
	if sm.sessionNames == nil {
		sm.sessionNames = make(map[string]string)
	}
	if sm.userMeta == nil {
		sm.userMeta = make(map[string]*UserMeta)
	}

	for _, s := range sm.sessions {
		s.stripContinueSessionSentinel()
	}
	if sm.loadHistories(data) {
		sm.saveLocked() // drop the inline history now that it is in the per-session files
	}

	slog.Info("session: loaded from disk", "path", sm.storePath, "sessions", len(sm.sessions))
}

// InvalidateForAgent clears AgentSessionID on all sessions whose AgentType
// does not match the current agent. This handles the case where the user
// switches agent types (e.g. opencode → pi) and stale session IDs from the
// old agent would cause errors.
func (sm *SessionManager) InvalidateForAgent(agentType string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	invalidated := 0
	for _, s := range sm.sessions {
		s.mu.Lock()
		if s.AgentSessionID != "" && s.AgentType != "" && s.AgentType != agentType {
			slog.Info("session: invalidating stale agent session",
				"session", s.ID,
				"old_agent", s.AgentType,
				"new_agent", agentType,
				"old_agent_session_id", s.AgentSessionID,
			)
			s.recordPastAgentSessionID()
			s.AgentSessionID = ""
			s.AgentType = agentType
			s.TurnCtx = nil
			invalidated++
		}
		s.mu.Unlock()
	}
	if invalidated > 0 {
		sm.saveLocked()
	}
}

// ParseSessionKey extracts the base chat identifier from a sessionKey.
// SessionKey formats:
//   - "platform:chatID:userID" → baseChat="platform:chatID", userOrThread="userID"
//   - "platform:chatID:root:rootID" → baseChat="platform:chatID", userOrThread="root:rootID"
//   - "platform:chatID" → baseChat="platform:chatID", userOrThread=""
func ParseSessionKey(sessionKey string) (platform, baseChat, userOrThread string) {
	parts := strings.SplitN(sessionKey, ":", 4)
	if len(parts) < 2 {
		return sessionKey, "", ""
	}
	platform = parts[0]
	if len(parts) == 2 {
		// "platform:chatID" - shared session mode
		return platform, sessionKey, ""
	}
	if len(parts) == 3 {
		// "platform:chatID:userID" - default mode
		return platform, platform + ":" + parts[1], parts[2]
	}
	// "platform:chatID:root:rootID" - thread isolation mode
	return platform, platform + ":" + parts[1], parts[2] + ":" + parts[3]
}

// PruneResult reports the outcome of a prune operation.
type PruneResult struct {
	RemovedSessions []string // IDs of removed sessions
	MergedHistory   int      // Total history entries merged
	ChatsAffected   int      // Number of chat groups with duplicates
}

// PruneDuplicateSessions removes duplicate sessions for the same chat_id,
// keeping only the most recently active one per base chat. History from
// older sessions is merged into the kept session.
//
// This addresses the issue where the same chat_id can have multiple session
// records due to:
//  1. Different users sending messages (different sessionKeys)
//  2. Thread isolation creating per-thread sessions
//  3. Accidental duplicate creation via race conditions
//
// When mergeHistory=true, history entries from removed sessions are appended
// to the kept session (sorted by timestamp). When false, only empty sessions
// are removed.
func (sm *SessionManager) PruneDuplicateSessions(mergeHistory bool) PruneResult {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	// Group sessions by baseChat
	chatSessions := make(map[string][]*Session)  // baseChat -> sessions
	sessionToBaseChat := make(map[string]string) // session.ID -> baseChat

	for userKey, sessionIDs := range sm.userSessions {
		_, baseChat, _ := ParseSessionKey(userKey)
		for _, sid := range sessionIDs {
			s, ok := sm.sessions[sid]
			if !ok || s == nil {
				continue
			}
			chatSessions[baseChat] = append(chatSessions[baseChat], s)
			sessionToBaseChat[sid] = baseChat
		}
	}

	result := PruneResult{}
	kept := make(map[string]*Session) // baseChat -> session to keep

	// For each baseChat with multiple sessions, decide which to keep
	for baseChat, sessions := range chatSessions {
		if len(sessions) <= 1 {
			continue
		}
		result.ChatsAffected++

		// Sort by UpdatedAt descending (most recent first)
		sort.Slice(sessions, func(i, j int) bool {
			return sessions[i].GetUpdatedAt().After(sessions[j].GetUpdatedAt())
		})

		// Find the best session to keep
		// Priority: most recent session with history, or most recent if none has history
		var keep *Session
		for _, s := range sessions {
			s.mu.Lock()
			hasHistory := len(s.History) > 0
			s.mu.Unlock()
			if hasHistory {
				keep = s
				break
			}
		}
		// If no session has history, keep the most recent one
		if keep == nil {
			keep = sessions[0]
		}
		kept[baseChat] = keep

		// Process other sessions for removal
		for _, old := range sessions {
			if old.ID == keep.ID {
				continue // Skip the one we're keeping
			}

			old.mu.Lock()
			hasHistory := len(old.History) > 0
			oldHistoryLen := len(old.History)
			old.mu.Unlock()

			// When not merging: only remove empty sessions
			if !mergeHistory && hasHistory {
				continue // Keep sessions with history when not merging
			}

			// Merge history before removal
			if mergeHistory && hasHistory {
				keep.mu.Lock()
				old.mu.Lock()
				// Append old history to keep, then sort by timestamp.
				// Use SliceStable so that entries with equal timestamps
				// preserve their original relative order — relevant for
				// IM platforms that timestamp at second precision.
				keep.History = append(keep.History, old.History...)
				sort.SliceStable(keep.History, func(i, j int) bool {
					return keep.History[i].Timestamp.Before(keep.History[j].Timestamp)
				})
				keep.histRewrite = true // reordered, not appended
				result.MergedHistory += oldHistoryLen
				old.mu.Unlock()
				keep.mu.Unlock()
			}

			// Remove old session
			sm.deleteByIDLocked(old.ID)
			result.RemovedSessions = append(result.RemovedSessions, old.ID)

			slog.Info("session: pruned duplicate",
				"removed_session", old.ID,
				"kept_session", keep.ID,
				"base_chat", baseChat,
				"history_merged", oldHistoryLen,
			)
		}
	}

	// Update activeSession: point each userKey to the kept session
	for userKey, sessionIDs := range sm.userSessions {
		if len(sessionIDs) == 0 {
			continue
		}
		_, baseChat, _ := ParseSessionKey(userKey)
		if keep, ok := kept[baseChat]; ok {
			sm.setActiveLocked(userKey, keep.ID)
		}
	}

	if len(result.RemovedSessions) > 0 {
		sm.saveLocked()
		slog.Info("session: prune complete",
			"removed", len(result.RemovedSessions),
			"merged_history", result.MergedHistory,
			"chats_affected", result.ChatsAffected,
		)
	}

	return result
}

// PruneEmptySessions removes sessions with no history entries. Returns count of removed.
func (sm *SessionManager) PruneEmptySessions() int {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	removed := 0
	for _, s := range sm.sessions {
		s.mu.Lock()
		isEmpty := len(s.History) == 0
		s.mu.Unlock()

		if isEmpty {
			sm.deleteByIDLocked(s.ID)
			removed++
		}
	}

	if removed > 0 {
		sm.saveLocked()
		slog.Info("session: pruned empty sessions", "removed", removed)
	}
	return removed
}

// UserKeys returns every user key (session key) that has a session.
func (sm *SessionManager) UserKeys() []string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	out := make([]string, 0, len(sm.userSessions))
	for k := range sm.userSessions {
		out = append(out, k)
	}
	return out
}

// ChatPublic reports whether chat ("platform:channel") is a public channel by this
// manager's records: some session in it has a real name (not empty, not the channel id)
// and none of them is a private chat. Unknown counts as not public (#1069).
func (sm *SessionManager) ChatPublic(chat string) (named, direct bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	_, id, _ := strings.Cut(chat, ":")
	for key, m := range sm.userMeta {
		if m == nil || chatOf(key) != chat {
			continue
		}
		if m.Direct {
			direct = true
		}
		if name := strings.TrimSpace(m.ChatName); name != "" && name != id {
			named = true
		}
	}
	return named, direct
}
