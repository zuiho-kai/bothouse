package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Turn journal (#618 K1): one entry per running interactive turn, written to
// disk when the turn starts and removed when it ends normally. A bridge killed
// mid-turn (launchd kickstart -k, SIGKILL) leaves the entry behind, so the next
// start can see which turns were cut off and resume them (K4, turn_resume.go).
// A turn that ends while the engine is stopping is kept and marked interrupted
// instead of deleted: its end was caused by the shutdown, not by finishing.

// Turn trigger kinds recorded in TurnJournalEntry.Trigger.
const (
	TurnTriggerUser      = "user"
	TurnTriggerTimer     = "timer"
	TurnTriggerCron      = "cron"
	TurnTriggerHeartbeat = "heartbeat"
	TurnTriggerWorkspace = "workspace" // a workspace handoff wake-up (TimerJob.Handoff)
)

// Entry kinds (TurnJournalEntry.Kind). Only interactive turns are written now;
// "bg" (background task records) is reserved for K10.
const (
	TurnKindTurn = "turn"
	TurnKindBG   = "bg"
)

// The timer can be gone by the time a held turn is replayed.
type supplementBinding struct {
	Board   int    `json:"board"`
	Handoff string `json:"handoff"`
}

func (s *supplementBinding) current(e *Engine, sessionKey string) bool {
	return currentSupplement(e, &TimerJob{SessionKey: sessionKey, SupplementBoard: s.Board, TaskHandoff: s.Handoff})
}

const turnJournalMaxUserMessage = 2000 // runes

// turnJournalMaxQueuedMessage caps one queued message. The journal copy is the
// only one a restart has (the queue is in memory), so it is replayed as the
// message itself, not a summary: a lead-accept wake (#1278, ~4–5k runes: four
// paragraphs, the 2000-rune report, then the th ok / th no lines) must
// arrive whole. 5 queued × 12k runes keeps the file small.
const turnJournalMaxQueuedMessage = 12000 // runes

// truncateKeepEnds cuts s to max runes keeping its head and its tail: a message
// ends with what to do (th ok / th no, 「回 NO_REPLY」), so a plain head
// cut (truncateRunes) dropped exactly that part (#1278).
func truncateKeepEnds(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	tail := max / 3
	mark := fmt.Sprintf("\n…（重启存档时中间略去 %d 字）…\n", len(runes)-max)
	head := max - tail - len([]rune(mark))
	if head < 0 {
		head = 0
	}
	return string(runes[:head]) + mark + string(runes[len(runes)-tail:])
}

// TurnJournalEntry is the on-disk record of one running turn.
type TurnJournalEntry struct {
	Authorization   *AuthorizationTurn `json:"authorization,omitempty"`
	TurnID          string             `json:"turn_id"`
	Kind            string             `json:"kind,omitempty"` // TurnKind*; "" reads as TurnKindTurn
	Project         string             `json:"project"`
	SessionKey      string             `json:"session_key"`
	InteractiveKey  string             `json:"interactive_key"`
	WorkspaceDir    string             `json:"workspace_dir,omitempty"`
	Platform        string             `json:"platform,omitempty"`
	Trigger         string             `json:"trigger"`
	InitiatorKind   string             `json:"initiator_kind,omitempty"` // who started the turn: TurnInitiator*; "" in older entries
	InitiatorID     string             `json:"initiator_id,omitempty"`   // which one: user id, role name, timer job
	AgentSessionID  string             `json:"agent_session_id,omitempty"`
	AgentCanResume  bool               `json:"agent_can_resume,omitempty"` // the session said a later process can resume it by id (ResumableSession; #2897)
	AgentPID        int                `json:"agent_pid,omitempty"`
	AgentPGID       int                `json:"agent_pgid,omitempty"`
	LastUserMessage string             `json:"last_user_message,omitempty"`
	StartedAt       time.Time          `json:"started_at"`
	// ResumedFrom is the TurnID of the interrupted turn this one continues
	// (empty for an original turn); following it gives the resume chain.
	ResumedFrom string `json:"resumed_from,omitempty"`
	// Supersedes (not stored) is the TurnID of an entry this one replaces: a
	// prompt-too-long re-run on a fresh session takes over the failed turn's
	// entry, so the message is not left recorded twice.
	Supersedes string `json:"-"`
	// NoProgressCount counts consecutive resumes that made no progress; K4
	// stops resuming when it reaches its limit.
	NoProgressCount int       `json:"no_progress_count,omitempty"`
	Interrupted     bool      `json:"interrupted,omitempty"`
	InterruptedAt   time.Time `json:"interrupted_at,omitempty"`

	// #618 K4 (turn_resume.go). AgentType is Agent.Name() of the agent that
	// ran the turn (picks how its leftover process is recognised and how the
	// turn resumes); AgentSeenAt is when its process was recorded.
	CronPin     *cronPin  `json:"cron_pin,omitempty"`
	AgentType   string    `json:"agent_type,omitempty"`
	AgentSeenAt time.Time `json:"agent_seen_at,omitempty"`
	// TimerJobID names the timer job a timer/workspace turn came from, so a
	// resume can leave it to the timer when the timer will re-run it.
	TimerJobID string             `json:"timer_job_id,omitempty"`
	Supplement *supplementBinding `json:"supplement,omitempty"`
	// LastStep/LastText: the turn's latest tool step and text, for the resume
	// prompt; ProgressAt is when either last changed.
	LastStep   string    `json:"last_step,omitempty"`
	LastText   string    `json:"last_text,omitempty"`
	ProgressAt time.Time `json:"progress_at,omitempty"`
	// QueuedMessages are the messages waiting behind this turn (in memory
	// only otherwise); a resume folds them into its turn.
	QueuedMessages []string `json:"queued_messages,omitempty"`
	// MessageID / QueuedMessageIDs: platform ids of the turn's message and of the queued
	// ones, so restart catch-up (missed_catchup.go) does not answer them a second time.
	MessageID        string   `json:"message_id,omitempty"`
	QueuedMessageIDs []string `json:"queued_message_ids,omitempty"`
	// CarriedIDs: messages whose words this turn's prompt carries besides MessageID (those of the
	// entry it resumes, and messages put into it while it ran); answered when it is (#2534).
	CarriedIDs []string `json:"carried_ids,omitempty"`
	// ResumedAt is set when a resume of this entry was handed off; an entry
	// still on disk with it set at the next start was not resumed to the end.
	ResumedAt time.Time `json:"resumed_at,omitempty"`
	// Abandoned: resuming stopped (no progress / too old) and the channel was
	// told; the next start removes it.
	Abandoned bool `json:"abandoned,omitempty"`
	// Held (#2481): no turn ran; HeldMessages arrived while the bridge drained for a restart
	// and are sent as they are by the next process (restart_drain.go).
	Held         bool     `json:"held,omitempty"`
	HeldMessages []string `json:"held_messages,omitempty"`
	// BackgroundWork marks an entry written when a turn ended but its agent process was
	// kept for background work (sub-agents, background commands) that had not reported
	// back; the text says what that work is. A restart stops the process, so the entry
	// is resumed like an interrupted turn and the session is told to pick the work up
	// (#1894: 11-23 13:12 a restart stopped a Fable sub-agent and nobody was told).
	BackgroundWork string `json:"background_work,omitempty"`
	// Outcome: set when the turn broke off on its own (turnOutcomeSupervised); the entry
	// stays for the break supervisor (turn_supervise.go), which resumes it or hands it to
	// whoever started it.
	Outcome *turnOutcome `json:"outcome,omitempty"`
	// BreakCount: breaks along the resume chain (carried to the resume), picks the backoff.
	BreakCount int `json:"break_count,omitempty"`
	// HandedOffAt: the supervisor told the initiator; it is not told again.
	HandedOffAt time.Time `json:"handed_off_at,omitempty"`
}

// source: K4 scope review item 10 (notes/restart-k4-resume.md): tool-step writes throttled to >= 5 s.
const turnJournalProgressSave = 5 * time.Second

// TurnJournal stores the entries of one project, keyed by turn id. Entries
// loaded from disk (left by an earlier process) are never replaced by a new
// turn on the same interactive key; only a Begin whose ResumedFrom names one
// removes it. active maps an interactive key to the turn this process is
// running on it (the session lock allows one), so a queued message chained
// into that turn can update it.
type TurnJournal struct {
	mu      sync.Mutex
	path    string
	entries map[string]*TurnJournalEntry // by TurnID
	active  map[string]string            // interactive key -> TurnID (this process)
	// inherited: TurnIDs that were on disk when the journal was opened (left
	// by an earlier process); only these are resumed (K4).
	inherited map[string]bool
	// lastEnded: interactive key -> copy of its last ended turn (KeepBackground copies
	// the routing fields from it when the keep comes after the turn's entry is gone)
	lastEnded map[string]TurnJournalEntry
	// progressSaved: when Progress last wrote each entry (writes are throttled).
	progressSaved map[string]time.Time
	// leftToPeer: inherited TurnIDs an older retiring process still runs; its side journal tells
	// whether they ended, so this process's side journal leaves them out (#2532).
	leftToPeer map[string]bool
}

// TurnJournalPath is where a project's journal lives under the data dir.
func TurnJournalPath(dataDir, project string) string {
	return filepath.Join(dataDir, "turn-journal", sanitizeJournalName(project)+".json")
}

func sanitizeJournalName(s string) string {
	if s == "" {
		return "default"
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == 0 {
			return '_'
		}
		return r
	}, s)
}

// OpenTurnJournal loads (or starts) the journal at path. A missing or broken
// file yields an empty journal; a broken file is logged, not fatal.
func OpenTurnJournal(path string) (*TurnJournal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	j := &TurnJournal{path: path, entries: map[string]*TurnJournalEntry{}, active: map[string]string{},
		inherited: map[string]bool{}, progressSaved: map[string]time.Time{}, lastEnded: map[string]TurnJournalEntry{}}
	data, err := os.ReadFile(path)
	if err == nil && len(data) > 0 {
		var list []*TurnJournalEntry
		if err := json.Unmarshal(data, &list); err != nil {
			slog.Error("turn journal: failed to load", "path", path, "error", err)
		} else {
			for _, en := range list {
				if en != nil && en.TurnID != "" {
					j.entries[en.TurnID] = en
					j.inherited[en.TurnID] = true
				}
			}
		}
	}
	return j, nil
}

func (j *TurnJournal) saveLocked() error {
	list := make([]*TurnJournalEntry, 0, len(j.entries))
	retiring := ProcessRetiring()
	for id, en := range j.entries {
		if retiring && j.leftToPeer[id] {
			continue
		}
		list = append(list, en)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].StartedAt.Before(list[b].StartedAt) })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	// 0600: last_user_message may hold private channel text.
	// A retiring process writes its own side file (handover.go), never the one the new process owns.
	return AtomicWriteFile(journalSavePath(j.path), data, 0o600)
}

func (j *TurnJournal) setLeftToPeer(turnID string, left bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !left {
		delete(j.leftToPeer, turnID)
		return
	}
	if j.leftToPeer == nil {
		j.leftToPeer = map[string]bool{}
	}
	j.leftToPeer[turnID] = true
}

// adopt puts an entry a retiring process left (a turn it stopped before it ended) into this
// journal as left by an earlier process, so it resumes like an interrupted turn (handover.go).
func (j *TurnJournal) adopt(en TurnJournalEntry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	cp := en
	if !cp.Interrupted {
		cp.Interrupted = true
		cp.InterruptedAt = time.Now()
	}
	j.entries[cp.TurnID] = &cp
	j.inherited[cp.TurnID] = true
	return j.saveLocked()
}

// isInherited: the entry was left by an earlier process (or adopted from a retiring one).
func (j *TurnJournal) isInherited(turnID string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.inherited[turnID]
}

// resumedAsk is the request a resumed turn works on: the request of the entry it
// continues, not the bridge's resume prompt (#2897). Keeping the prompt nested the
// summaries of a chain of breaks: 「在做：（上一轮因出错断了）在做：（上一轮…」.
func resumedAsk(continued, prompt string) string {
	if continued != "" {
		return continued
	}
	return prompt
}

// Begin records a turn as started and makes it the active turn of its
// interactive key. It never replaces another entry; when ResumedFrom is set,
// the entry it continues is removed, and likewise the one named by
// Supersedes. TurnID, Kind and StartedAt are filled in
// when empty.
func (j *TurnJournal) Begin(en TurnJournalEntry) (TurnJournalEntry, error) {
	return j.begin(en, true)
}

// A pending turn is durable without replacing the currently running entry.
func (j *TurnJournal) begin(en TurnJournalEntry, active bool) (TurnJournalEntry, error) {
	if en.CronPin != nil {
		en.AgentType, _, _ = strings.Cut(en.CronPin.Executor, ":")
	}
	if en.TurnID == "" {
		en.TurnID = newTurnID()
	}
	if en.Kind == "" {
		en.Kind = TurnKindTurn
	}
	if en.StartedAt.IsZero() {
		en.StartedAt = time.Now()
	}
	en.LastUserMessage = truncateKeepEnds(en.LastUserMessage, turnJournalMaxUserMessage)
	j.mu.Lock()
	defer j.mu.Unlock()
	if en.ResumedFrom != "" {
		if old, ok := j.entries[en.ResumedFrom]; ok {
			en.CarriedIDs = append(en.CarriedIDs, old.messageIDs()...)
			if old.InitiatorKind != "" { // a resume carries on the work of whoever started it
				en.InitiatorKind, en.InitiatorID = old.InitiatorKind, old.InitiatorID
			}
			en.BreakCount = old.BreakCount
			en.LastUserMessage = resumedAsk(old.LastUserMessage, en.LastUserMessage)
		}
		delete(j.entries, en.ResumedFrom)
	}
	if en.Supersedes != "" {
		if old, ok := j.entries[en.Supersedes]; ok {
			en.CarriedIDs = append(en.CarriedIDs, old.CarriedIDs...)
			j.clearActiveLocked(old.InteractiveKey, en.Supersedes)
			delete(j.entries, en.Supersedes)
		}
	}
	en.Supersedes = ""
	cp := en
	j.entries[en.TurnID] = &cp
	if active && en.Kind == TurnKindTurn && en.InteractiveKey != "" {
		j.active[en.InteractiveKey] = en.TurnID
	}
	return en, j.saveLocked()
}

// Hold appends msgs to this process's held entry for base.InteractiveKey, or adds one (#2481).
func (j *TurnJournal) Hold(base TurnJournalEntry, msgs, ids []string) error {
	j.mu.Lock()
	for id, en := range j.entries {
		if en.Held && !en.Abandoned && !j.inherited[id] && en.ResumedAt.IsZero() &&
			turnAuthorizationGroup(*en) == turnAuthorizationGroup(base) { // one being delivered takes no more
			en.HeldMessages = append(en.HeldMessages, msgs...)
			en.QueuedMessageIDs = append(en.QueuedMessageIDs, pairIDs(msgs, ids)...)
			err := j.saveLocked()
			j.mu.Unlock()
			return err
		}
	}
	j.mu.Unlock()
	base.Held = true
	base.HeldMessages = append([]string{}, msgs...)
	base.QueuedMessageIDs = append([]string{}, pairIDs(msgs, ids)...)
	if len(msgs) > 0 {
		base.LastUserMessage = msgs[len(msgs)-1]
	}
	_, err := j.begin(base, false)
	return err
}

// Active returns the turn id this process is running on key ("" if none).
func (j *TurnJournal) Active(key string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.active[key]
}

// Update applies fn to the entry turnID and saves; false when there is none.
// fn must not change TurnID.
func (j *TurnJournal) Update(turnID string, fn func(*TurnJournalEntry)) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return false, nil
	}
	fn(en)
	en.TurnID = turnID
	en.LastUserMessage = truncateKeepEnds(en.LastUserMessage, turnJournalMaxUserMessage)
	return true, j.saveLocked()
}

// Mark flags the entry turnID as interrupted (kept on disk for resume); the
// turn is no longer active.
func (j *TurnJournal) Mark(turnID string) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return false, nil
	}
	en.Interrupted = true
	en.InterruptedAt = time.Now()
	j.clearActiveLocked(en.InteractiveKey, turnID)
	return true, j.saveLocked()
}

// Delete removes the entry turnID (no-op when it is gone).
func (j *TurnJournal) Delete(turnID string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return nil
	}
	delete(j.entries, turnID)
	delete(j.progressSaved, turnID)
	j.clearActiveLocked(en.InteractiveKey, turnID)
	if en.BackgroundWork == "" && en.InteractiveKey != "" && j.lastEnded != nil {
		j.lastEnded[en.InteractiveKey] = *en
	}
	return j.saveLocked()
}

// KeepBackground records that the agent process on key was kept after its turn
// for background work that has not reported back (#1894). The entry copies the
// chat routing of the key's running or last ended turn, replaces an earlier such
// entry on the key, and is not active. false when there is nothing to copy.
func (j *TurnJournal) KeepBackground(key, work string, now time.Time) (bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var src *TurnJournalEntry
	if id := j.active[key]; id != "" {
		src = j.entries[id]
	}
	if src == nil {
		if en, ok := j.lastEnded[key]; ok {
			src = &en
		}
	}
	for id, en := range j.entries {
		if en.InteractiveKey == key && en.BackgroundWork != "" {
			if src == nil {
				cp := *en
				src = &cp
			}
			delete(j.entries, id)
			delete(j.inherited, id)
		}
	}
	if src == nil {
		return false, nil
	}
	en := TurnJournalEntry{
		Authorization:   src.Authorization,
		TurnID:          newTurnID(),
		Kind:            TurnKindTurn,
		Project:         src.Project,
		SessionKey:      src.SessionKey,
		InteractiveKey:  key,
		WorkspaceDir:    src.WorkspaceDir,
		Platform:        src.Platform,
		Trigger:         src.Trigger,
		InitiatorKind:   src.InitiatorKind,
		InitiatorID:     src.InitiatorID,
		AgentSessionID:  src.AgentSessionID,
		AgentCanResume:  src.AgentCanResume,
		AgentPID:        src.AgentPID,
		AgentPGID:       src.AgentPGID,
		AgentType:       src.AgentType,
		CronPin:         src.CronPin,
		AgentSeenAt:     src.AgentSeenAt,
		LastUserMessage: src.LastUserMessage,
		StartedAt:       now,
		BackgroundWork:  work,
	}
	j.entries[en.TurnID] = &en
	return true, j.saveLocked()
}

// BackgroundDone removes the background-work entry on key: the kept process closed
// after its work reported back. Not called while the bridge stops: then the entry
// must survive into the next start.
func (j *TurnJournal) BackgroundDone(key string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	changed := false
	for id, en := range j.entries {
		if en.InteractiveKey == key && en.BackgroundWork != "" {
			delete(j.entries, id)
			delete(j.inherited, id)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return j.saveLocked()
}

// Progress records that turnID made progress: a tool step and/or text (either
// may be empty). clearCount (real progress: a tool step or a finished answer)
// resets NoProgressCount. Writes are throttled to one per
// turnJournalProgressSave unless the count changes.
func (j *TurnJournal) Progress(turnID, step, text string, clearCount bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return nil
	}
	now := time.Now()
	if step != "" {
		en.LastStep = truncateRunes(step, turnJournalMaxUserMessage)
	}
	if text != "" {
		en.LastText = truncateRunes(text, turnJournalMaxUserMessage)
	}
	en.ProgressAt = now
	countChanged := clearCount && en.NoProgressCount != 0
	if clearCount {
		en.NoProgressCount = 0
	}
	if !countChanged && now.Sub(j.progressSaved[turnID]) < turnJournalProgressSave {
		return nil
	}
	j.progressSaved[turnID] = now
	return j.saveLocked()
}

// SetQueued replaces the queued messages recorded on turnID.
func (j *TurnJournal) SetQueued(turnID string, msgs []string) error {
	return j.SetQueuedWithIDs(turnID, msgs, nil)
}

// SetQueuedWithIDs is SetQueued that also records the platform ids of the queued messages.
func (j *TurnJournal) SetQueuedWithIDs(turnID string, msgs, ids []string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return nil
	}
	if len(msgs) == 0 && len(en.QueuedMessages) == 0 && len(ids) == 0 && len(en.QueuedMessageIDs) == 0 {
		return nil
	}
	en.QueuedMessageIDs = ids
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, truncateKeepEnds(m, turnJournalMaxQueuedMessage))
	}
	if len(out) == 0 {
		out = nil
	}
	en.QueuedMessages = out
	return j.saveLocked()
}

// Inherited returns copies of the entries that were on disk when the journal
// was opened and are still there, oldest first.
func (j *TurnJournal) Inherited() []TurnJournalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]TurnJournalEntry, 0, len(j.inherited))
	for id := range j.inherited {
		if en, ok := j.entries[id]; ok {
			out = append(out, *en)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartedAt.Before(out[b].StartedAt) })
	return out
}

// Get returns a copy of the entry turnID.
func (j *TurnJournal) Get(turnID string) (TurnJournalEntry, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	en, ok := j.entries[turnID]
	if !ok {
		return TurnJournalEntry{}, false
	}
	return *en, true
}

func (j *TurnJournal) clearActiveLocked(key, turnID string) {
	if j.active[key] == turnID {
		delete(j.active, key)
	}
}

// List returns copies of all entries, oldest first.
func (j *TurnJournal) List() []TurnJournalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]TurnJournalEntry, 0, len(j.entries))
	for _, en := range j.entries {
		out = append(out, *en)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartedAt.Before(out[b].StartedAt) })
	return out
}

func newTurnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

// AgentProcessInfo is implemented by agent sessions that run a local process,
// so the journal can name the process (group) a cut-off turn left running.
type AgentProcessInfo interface {
	ProcessID() int
	ProcessGroupID() int
}

// ---- engine wiring ----

// turnJournalStore returns the project's journal, opened on first use; nil
// when the engine has no data dir (tests, ephemeral engines).
func (e *Engine) turnJournalStore() *TurnJournal {
	e.turnJournalOnce.Do(func() {
		if e.dataDir == "" {
			return
		}
		j, err := OpenTurnJournal(TurnJournalPath(e.dataDir, e.name))
		if err != nil {
			slog.Warn("turn journal: open failed", "project", e.name, "error", err)
			return
		}
		e.turnJournal = j
	})
	return e.turnJournal
}

// TurnJournal exposes the project's journal (K4 resume reads it).
func (e *Engine) TurnJournal() *TurnJournal { return e.turnJournalStore() }

func timerTurnTrigger(job *TimerJob) string {
	if job != nil && job.Handoff {
		return TurnTriggerWorkspace
	}
	return TurnTriggerTimer
}

func turnTriggerOf(msg *Message) string {
	if msg.turnTrigger != "" {
		return msg.turnTrigger
	}
	if msg.UserID == "heartbeat" {
		return TurnTriggerHeartbeat
	}
	if msg.scheduledFrom != nil {
		return TurnTriggerTimer
	}
	return TurnTriggerUser
}

func queuedTurnTrigger(q *queuedMessage) string {
	return turnTriggerOf(&Message{turnTrigger: q.turnTrigger, UserID: q.userID, scheduledFrom: q.scheduledFrom})
}

// journalTurnBegin writes the entry for a turn whose user message was just
// saved, before the agent is started (pid/session id follow in
// journalTurnAgent). Returns the turn id ("" when the journal is off or the
// write failed). Persist voice marks with the text: the resume journal stores
// strings, so the in-memory FromVoice/voiceMarked flags will not survive restart.
func (e *Engine) journalTurnBegin(msg *Message, interactiveKey, workspaceDir string, session *Session) string {
	j := e.turnJournalStore()
	if j == nil || msg == nil || msg.inputTurn != nil {
		return ""
	}
	en := TurnJournalEntry{
		Authorization:   msg.authorization,
		Project:         e.name,
		SessionKey:      msg.SessionKey,
		InteractiveKey:  interactiveKey,
		WorkspaceDir:    workspaceDir,
		Platform:        msg.Platform,
		Trigger:         turnTriggerOf(msg),
		LastUserMessage: withVoiceNote(msg.Content, msg.FromVoice && !msg.voiceMarked),
		MessageID:       msg.MessageID,
		ResumedFrom:     msg.resumedFrom,
		Supersedes:      msg.journalSupersedes,
		AgentType:       e.agentTypeName(),
		TimerJobID:      msg.timerJobID,
		Supplement:      msg.supplement,
		CronPin:         msg.cronPin,
		NoProgressCount: msg.resumeNoProgress,
	}
	en.InitiatorKind, en.InitiatorID = messageInitiator(msg)
	if session != nil {
		en.AgentSessionID = session.GetAgentSessionID()
	}
	out, err := j.Begin(en)
	if err != nil {
		slog.Warn("turn journal: begin failed", "key", interactiveKey, "error", err)
		return ""
	}
	noteTurnBegun(e, interactiveKey, en.InitiatorKind, en.ResumedFrom)
	moveBrokenCards(e, en.ResumedFrom, out.TurnID)
	return out.TurnID
}

func journalAgentFields(en *TurnJournalEntry, as AgentSession) {
	if as == nil {
		return
	}
	if id := as.CurrentSessionID(); id != "" {
		en.AgentSessionID = id
	}
	if r, ok := as.(ResumableSession); ok {
		en.AgentCanResume = r.CanResume()
	}
	if pi, ok := as.(AgentProcessInfo); ok {
		pid, pgid := pi.ProcessID(), pi.ProcessGroupID()
		if pid != en.AgentPID || pgid != en.AgentPGID || en.AgentSeenAt.IsZero() {
			en.AgentSeenAt = time.Now()
		}
		en.AgentPID = pid
		en.AgentPGID = pgid
	}
}

func (e *Engine) agentTypeName() string {
	if e.agent == nil {
		return ""
	}
	return e.agent.Name()
}

// journalTurnAgent records the started agent's session id and process.
func (e *Engine) journalTurnAgent(turnID string, as AgentSession) {
	j := e.turnJournalStore()
	if j == nil || turnID == "" || as == nil {
		return
	}
	if _, err := j.Update(turnID, func(en *TurnJournalEntry) { journalAgentFields(en, as) }); err != nil {
		slog.Warn("turn journal: update failed", "turn", turnID, "error", err)
	}
}

// journalQueuedTurn records a queued message about to be sent. When this
// process already runs a turn on interactiveKey (the queued message is chained
// into it), that entry is rewritten to the queued message and owned=false.
// Otherwise (a queue drained outside processInteractiveMessageWith) a new
// entry is begun and owned=true: the caller ends it with journalTurnEnd.
func (e *Engine) journalQueuedTurn(q *queuedMessage, interactiveKey, workspaceDir string, as AgentSession) (turnID string, owned bool) {
	j := e.turnJournalStore()
	if j == nil || q == nil {
		return "", false
	}
	now := time.Now()
	var carried []string
	initKind, initID := queuedInitiator(q)
	breaks := 0
	ask := withVoiceNote(q.content, q.fromVoice && !q.voiceMarked)
	if old, ok := j.Get(q.resumedFrom); ok {
		carried = old.messageIDs()
		if old.InitiatorKind != "" { // a resume carries on the work of whoever started it
			initKind, initID = old.InitiatorKind, old.InitiatorID
		}
		breaks = old.BreakCount
		ask = resumedAsk(old.LastUserMessage, ask)
	}
	noteTurnBegun(e, interactiveKey, initKind, q.resumedFrom)
	if id := j.Active(interactiveKey); id != "" {
		ok, err := j.Update(id, func(en *TurnJournalEntry) {
			en.LastUserMessage = ask
			en.Authorization = q.authorization
			en.StartedAt = now
			en.Trigger = queuedTurnTrigger(q)
			en.InitiatorKind, en.InitiatorID = initKind, initID
			en.SessionKey = q.msgSessionKey
			en.Platform = q.msgPlatform
			// #618 K4: the chained message is a new turn on this entry.
			en.ResumedFrom = q.resumedFrom
			en.MessageID, en.CarriedIDs = q.messageID, carried
			en.TimerJobID = q.timerJobID
			en.Supplement = nil // supplements never enter the interactive queue
			en.NoProgressCount = q.resumeNoProgress
			en.BreakCount = breaks
			en.Outcome, en.HandedOffAt = nil, time.Time{}
			en.LastStep, en.LastText, en.ProgressAt = "", "", time.Time{}
			en.Interrupted, en.InterruptedAt = false, time.Time{}
			journalAgentFields(en, as)
		})
		if err != nil {
			slog.Warn("turn journal: update failed", "turn", id, "error", err)
		}
		if ok {
			// #618 K4 S4: a resume that waited in the queue kept the entry it
			// continues on disk until now; this entry takes over from it.
			moveBrokenCards(e, q.resumedFrom, id)
			if q.resumedFrom != "" && q.resumedFrom != id {
				if err := j.Delete(q.resumedFrom); err != nil {
					slog.Warn("turn journal: delete resumed entry failed", "turn", q.resumedFrom, "error", err)
				}
			}
			return id, false
		}
	}
	en := TurnJournalEntry{
		Authorization:   q.authorization,
		Project:         e.name,
		SessionKey:      q.msgSessionKey,
		InteractiveKey:  interactiveKey,
		WorkspaceDir:    workspaceDir,
		Platform:        q.msgPlatform,
		Trigger:         queuedTurnTrigger(q),
		LastUserMessage: ask,
		StartedAt:       now,
		MessageID:       q.messageID,
		ResumedFrom:     q.resumedFrom, // Begin removes the entry it continues (S4)
		AgentType:       e.agentTypeName(),
		TimerJobID:      q.timerJobID,
		NoProgressCount: q.resumeNoProgress,
	}
	en.InitiatorKind, en.InitiatorID = initKind, initID
	journalAgentFields(&en, as)
	out, err := j.Begin(en)
	if err != nil {
		slog.Warn("turn journal: begin failed", "key", interactiveKey, "error", err)
		return "", false
	}
	moveBrokenCards(e, q.resumedFrom, out.TurnID)
	return out.TurnID, true
}

// journalTurnEnd ends the entry of a turn with how it ended (turn_outcome.go) and logs one
// "turn outcome" line. The outcome is required: every end says done, stopped, superseded or
// broken. While the engine stops every end counts as broken by bridge_stopping and the entry
// is kept, marked interrupted, for the next start to resume. A break the supervisor owns
// (turnOutcomeSupervised) keeps the entry with its outcome and goes to superviseBroken, which
// decides at once: resume it in its session, or hand it to whoever started it. Every other
// outcome deletes it.
func (e *Engine) journalTurnEnd(turnID string, out turnOutcome) {
	if turnID == "" {
		return
	}
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	final, prior := finalTurnOutcome(out, e.isStoppingForJournal())
	en, had := j.Get(turnID)
	keep := turnOutcomeKeepsEntry(final)
	supervise := had && en.CronPin == nil && brokenForSupervisor(en, final)
	if supervise {
		kept := final
		kept.card = nil
		_, err := j.Update(turnID, func(x *TurnJournalEntry) {
			x.Outcome = &kept
			x.BreakCount++
			x.ResumedAt, x.HandedOffAt = time.Time{}, time.Time{}
		})
		if err != nil {
			slog.Warn("turn journal: keep broken turn failed", "turn", turnID, "error", err)
			supervise = false
		}
	} else if keep && final.Reason != outcomeReasonBridgeStopping {
		keep = false // a supervised kind on an entry the supervisor does not take
	}
	var err error
	if keep {
		_, err = j.Mark(turnID)
	} else {
		err = j.Delete(turnID)
	}
	if err != nil {
		slog.Warn("turn journal: end failed", "turn", turnID, "error", err)
	}
	logTurnOutcome(e.name, turnID, en, had, final, prior, keep && had)
	if supervise && err == nil {
		keepBrokenCard(e, turnID, final.card) // #2897
		superviseBroken(e, turnID)
	} else {
		settleBrokenCards(e, turnID, final) // #2897: done after a resume clears the red cards
	}
}

func (e *Engine) isStoppingForJournal() bool {
	e.platformLifecycleMu.Lock()
	stopping := e.stopping
	e.platformLifecycleMu.Unlock()
	return stopping || (e.ctx != nil && e.ctx.Err() != nil)
}

// journalProgress records progress on the turn running on interactiveKey
// (K4 M4/#10): a tool step or text; clearCount for real progress.
func (e *Engine) journalProgress(interactiveKey, step, text string, clearCount bool) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	id := j.Active(interactiveKey)
	if id == "" {
		return
	}
	if err := j.Progress(id, step, text, clearCount); err != nil {
		slog.Warn("turn journal: progress failed", "turn", id, "error", err)
	}
}

// journalSessionID writes the agent session id the running turn on
// interactiveKey got (a fresh session learns it during its first turn), so a
// turn cut off before it ends can still resume that session (K4 #10).
func (e *Engine) journalSessionID(interactiveKey, sessionID string) {
	j := e.turnJournalStore()
	if j == nil || sessionID == "" {
		return
	}
	id := j.Active(interactiveKey)
	if id == "" {
		return
	}
	en, ok := j.Get(id)
	if !ok || en.AgentSessionID == sessionID {
		return
	}
	if _, err := j.Update(id, func(en *TurnJournalEntry) { en.AgentSessionID = sessionID }); err != nil {
		slog.Warn("turn journal: session id update failed", "turn", id, "error", err)
	}
}

// journalSyncQueued writes the messages queued on state onto the turn running
// on interactiveKey (K4 #12). A resume waiting in the queue is left out: the
// entry it continues is still on disk. Must be called without state.mu.
func (e *Engine) journalSyncQueued(state *interactiveState, interactiveKey string) {
	j := e.turnJournalStore()
	if j == nil || state == nil {
		return
	}
	id := j.Active(interactiveKey)
	if id == "" {
		return
	}
	state.mu.Lock()
	msgs := make([]string, 0, len(state.pendingMessages))
	var ids []string
	for _, q := range state.pendingMessages {
		if q.resumedFrom == "" {
			if q.messageID != "" {
				ids = append(ids, q.messageID)
			}
			for _, c := range q.contextBefore { // folded context goes right before its holder
				if c.messageID != "" {
					ids = append(ids, c.messageID)
				}
				msgs = append(msgs, withVoiceNote(c.content, c.fromVoice && !c.voiceMarked))
			}
			msgs = append(msgs, withVoiceNote(q.content, q.fromVoice && !q.voiceMarked))
		}
	}
	state.mu.Unlock()
	if err := j.SetQueuedWithIDs(id, msgs, ids); err != nil {
		slog.Warn("turn journal: queued update failed", "turn", id, "error", err)
	}
}
