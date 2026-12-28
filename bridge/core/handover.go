package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Overlapped restart (#2481). Installing a new bridge restarted the process, and every turn
// running in any channel was cut and resumed (12-07: four installs in six minutes; even with the
// drain, a turn still running at the two-minute cap was cut). A restart now overlaps the two
// processes, like nginx's binary upgrade or Cloudflare's tableflip:
//
//   - The old process retires (SIGUSR2 from the keeper, keeper_unix.go in cmd): it gives up its
//     listeners, schedulers and instance lock, ignores the platforms' inbound (the new process
//     gets it), starts no new turn (one that would start is journaled as held), and keeps running
//     the turns it has — agent processes, replies, background work — until they end. Its
//     journal and session snapshots go to side files from then on (journalSavePath,
//     sessionSnapshotPath), so the two processes never write the same file. It publishes the
//     chats it is still busy with in run/handover/<pid>.json and exits when there are none.
//   - The new process starts at once. A chat the old one is busy with is left to it: a message
//     for it is held, its journal entry is not resumed. When the old process lets the chat go
//     (or dies), the new one takes over what it left for the chat (held messages, a turn cut by
//     a crash, the session's agent session id) and runs the held messages as their turn.

var processRetiring atomic.Bool

// ProcessRetiring: this process handed the bridge to a newer one and only finishes its turns.
func ProcessRetiring() bool { return processRetiring.Load() }

// handoverDir holds one state file per retiring process.
func handoverDir(dataDir string) string { return filepath.Join(dataDir, "run", "handover") }

func handoverStatePath(dataDir string, pid int) string {
	return filepath.Join(handoverDir(dataDir), strconv.Itoa(pid)+".json")
}

// retiringSuffix: side files of a retiring process carry its pid.
func retiringSuffix(pid int) string { return ".retiring-" + strconv.Itoa(pid) }

// journalSavePath / sessionSnapshotPath: where this process writes a journal or session snapshot
// whose normal place is path (the side file once it retires).
func journalSavePath(path string) string {
	if ProcessRetiring() {
		return path + retiringSuffix(os.Getpid())
	}
	return path
}

func sessionSnapshotPath(path string) string { return journalSavePath(path) }

// HandoverKey is a chat the retiring process still runs a turn or background work on.
type HandoverKey struct {
	Project        string `json:"project"`
	InteractiveKey string `json:"interactive_key"`
	SessionKey     string `json:"session_key,omitempty"`
}

// HandoverState is run/handover/<pid>.json.
type HandoverState struct {
	PID      int           `json:"pid"`
	Since    time.Time     `json:"since"`
	Released bool          `json:"released"` // listeners, schedulers and the instance lock are given up
	Busy     []HandoverKey `json:"busy"`
	Exited   bool          `json:"exited,omitempty"`
	Updated  time.Time     `json:"updated"`
}

func writeHandoverState(dataDir string, st HandoverState) error {
	if err := os.MkdirAll(handoverDir(dataDir), 0o755); err != nil {
		return err
	}
	st.Updated = time.Now()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(handoverStatePath(dataDir, st.PID), data, 0o644)
}

// ReadHandoverState reads the state a retiring process published (the keeper waits on Released).
func ReadHandoverState(dataDir string, pid int) (HandoverState, bool) {
	data, err := os.ReadFile(handoverStatePath(dataDir, pid))
	if err != nil {
		return HandoverState{}, false
	}
	var st HandoverState
	if json.Unmarshal(data, &st) != nil {
		return HandoverState{}, false
	}
	return st, true
}

func pidAlive(pid int) bool { return pid > 0 && processAlive(pid) }

// ---- retiring side ----

// Retirement is the retiring process's view of its engines.
type Retirement struct {
	dataDir string
	engines []*Engine
	since   time.Time
	abort   atomic.Bool
}

// Abort ends Wait now (the service is being stopped): the turns still running are cut and the
// next process resumes them, as a plain stop always did.
func (r *Retirement) Abort() { r.abort.Store(true) }

// BeginRetire switches this process to retiring. The caller has already stopped its listeners,
// schedulers and instance lock; the state file says so (the keeper starts the new process on it).
func BeginRetire(dataDir string, engines []*Engine) *Retirement {
	for _, e := range engines {
		settleDeferred(e) // the journal the next process reads: without the turns an older process finished meanwhile
	}
	processRetiring.Store(true)
	r := &Retirement{dataDir: dataDir, engines: engines, since: time.Now()}
	for _, e := range engines {
		if e.board != nil {
			e.board.detach(e)
		}
		if j := e.turnJournalStore(); j != nil {
			j.mu.Lock()
			if err := j.saveLocked(); err != nil { // the side file exists from the start: the new process reads it
				slog.Warn("handover: journal side file write failed", "project", e.name, "error", err)
			}
			j.mu.Unlock()
		}
	}
	busy := r.Busy()
	if err := writeHandoverState(dataDir, HandoverState{PID: os.Getpid(), Since: r.since, Released: true, Busy: busy}); err != nil {
		slog.Error("handover: state file write failed", "error", err)
	}
	slog.Info("handover: retiring; finishing the turns this process runs", "busy", len(busy), "keys", handoverKeysText(busy))
	return r
}

// Busy lists the chats this process still runs a turn or background work on.
func (r *Retirement) Busy() []HandoverKey {
	var out []HandoverKey
	for _, e := range r.engines {
		out = append(out, retireSessionOwners(e, retireBusyKeys(e))...)
	}
	return out
}

func retireSessionOwners(engine *Engine, busy []HandoverKey) []HandoverKey {
	owned := make(map[string]bool, len(busy))
	for _, key := range busy {
		owned[key.InteractiveKey] = true
	}
	engine.interactiveMu.Lock()
	defer engine.interactiveMu.Unlock()
	for key, state := range engine.interactiveStates {
		if owned[key] || state == nil {
			continue
		}
		state.mu.Lock()
		session := state.agentSession
		closing := state.agentCloseDone != nil
		if closing {
			select {
			case <-state.agentCloseDone:
				closing = false
			default:
			}
		}
		active := false
		if session != nil && session.Alive() && !state.stopped {
			active = state.processClaimed || state.pending != nil || len(state.pendingMessages) > 0 ||
				agentStillAnswering(state) || agentHasBackgroundWork(session)
			if !active && agentSessionResumable(state.agent, session) {
				token := engine.agentSessionIdleSeq.Add(1)
				state.agentSessionIdleToken = token
				go engine.cleanupInteractiveStateForIdleToken(key, state, token, 0)
				closing = true
			}
		}
		state.mu.Unlock()
		if closing || active || state.agentStartDone != nil {
			busy = append(busy, HandoverKey{Project: engine.name, InteractiveKey: key})
		}
	}
	return busy
}

// Shell commands and unjournaled turns (relays, input) keep this worker
// alive after release without reserving a chat on the new worker.
func (r *Retirement) workerBusy() bool {
	for _, e := range r.engines {
		if e.nextShells.Load() != 0 {
			return true
		}
		for _, sm := range e.allSessionManagers() {
			for _, s := range sm.AllSessions() {
				if s.Busy() {
					return true
				}
			}
		}
	}
	return false
}

// retireMaxWait caps how long a retired process may keep finishing its turns (#2938). Without a
// cap one long turn kept an old process alive for hours (12-12: 3h20m on one codex turn), still
// connected next to the new one. At the cap the turns still running are cut, as on Abort, and the
// next process resumes them from the journal.
var retireMaxWait = 30 * time.Minute

// Wait publishes the busy chats until none is left, until retireMaxWait has passed, or until
// Abort (the service is stopped); returns how many were still busy.
func (r *Retirement) Wait() int {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := "\x00"
	for {
		busy := r.Busy()
		text := handoverKeysText(busy)
		if text != last {
			if err := writeHandoverState(r.dataDir, HandoverState{PID: os.Getpid(), Since: r.since, Released: true, Busy: busy}); err != nil {
				slog.Warn("handover: state file write failed", "error", err)
			}
			slog.Info("handover: still finishing", "busy", len(busy), "keys", text)
			last = text
		}
		if len(busy) == 0 && !r.workerBusy() {
			return 0
		}
		if r.abort.Load() {
			slog.Warn("handover: stop requested while retiring; stopping the turns still running", "busy", len(busy), "keys", text)
			return len(busy)
		}
		if time.Since(r.since) >= retireMaxWait {
			slog.Warn("handover: retire wait cap reached; stopping the turns still running", "cap", retireMaxWait, "busy", len(busy), "keys", text)
			return len(busy)
		}
		<-tick.C
	}
}

// Finish marks the state file exited (the new process takes over everything left).
func (r *Retirement) Finish() {
	_ = writeHandoverState(r.dataDir, HandoverState{PID: os.Getpid(), Since: r.since, Released: true, Exited: true})
	slog.Info("handover: retired process exits", "ran", time.Since(r.since).Round(time.Second))
}

func handoverKeysText(keys []HandoverKey) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k.Project+" "+k.InteractiveKey)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

// retireBusyKeys: chats with a turn this process runs (journal active) or background work it
// kept the agent process for.
func retireBusyKeys(e *Engine) []HandoverKey {
	j := e.turnJournalStore()
	if j == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []HandoverKey
	add := func(en *TurnJournalEntry, key string) {
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		k := HandoverKey{Project: e.name, InteractiveKey: key}
		if en != nil {
			k.SessionKey = en.SessionKey
		}
		out = append(out, k)
	}
	j.mu.Lock()
	for key, id := range j.active {
		add(j.entries[id], key)
	}
	var waiting []TurnJournalEntry
	for id, en := range j.entries {
		if en.BackgroundWork != "" && !j.inherited[id] {
			waiting = append(waiting, *en)
		}
	}
	j.mu.Unlock()
	// #2732: an entry waiting for background work keeps the chat only while an agent process of
	// this engine still runs that work. 12-10 16:56 a /new closed the kept process just as its turn
	// ended; the background entry outlived the process and held workspace 4 for four hours.
	for i := range waiting {
		en := &waiting[i]
		if seen[en.InteractiveKey] {
			continue
		}
		if !backgroundWorkLive(e, en.InteractiveKey) {
			slog.Info("handover: no agent process still runs the background work this chat waited for; letting it go",
				"project", e.name, "key", en.InteractiveKey, "work", en.BackgroundWork)
			if err := j.BackgroundDone(en.InteractiveKey); err != nil {
				slog.Warn("turn journal: background done failed", "key", en.InteractiveKey, "error", err)
			}
			continue
		}
		add(en, en.InteractiveKey)
	}
	return out
}

// backgroundIdleLetGo: how long a kept agent process may sit alive with no background work and
// no answer under way before a retiring process stops waiting for it. The gap between a task
// ending and the agent's own turn on its result is seconds; this only debounces it.
var backgroundIdleLetGo = 2 * time.Minute

var backgroundIdleSince sync.Map // engine name + "\x00" + key -> time.Time

// backgroundWorkLive: the agent process kept on key for background work is still there and the
// work (or the turn reading its result) is not over. A package function, not an Engine method:
// the Engine method count is a ratchet that may only go down (TestEngineShapeRatchet).
func backgroundWorkLive(e *Engine, key string) bool {
	id := e.name + "\x00" + key
	e.interactiveMu.Lock()
	state := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	if state == nil {
		backgroundIdleSince.Delete(id)
		return false
	}
	state.mu.Lock()
	as := state.agentSession
	if as == nil || state.stopped || !as.Alive() {
		state.mu.Unlock()
		backgroundIdleSince.Delete(id)
		return false
	}
	working := agentHasBackgroundWork(as) || agentStillAnswering(state) || state.pending != nil || len(state.pendingMessages) > 0
	state.mu.Unlock()
	if working {
		backgroundIdleSince.Delete(id)
		return true
	}
	first, _ := backgroundIdleSince.LoadOrStore(id, time.Now())
	if time.Since(first.(time.Time)) < backgroundIdleLetGo {
		return true
	}
	backgroundIdleSince.Delete(id)
	return false
}

// ---- taking-over side ----

// handoverPeers caches the retiring processes' states (read at most once a second).
type handoverPeers struct {
	mu     sync.Mutex
	read   time.Time
	states []HandoverState
}

var peerCache handoverPeers

// handoverPeerStates: states of other processes that retired on this data dir. A dead process
// counts as exited.
func handoverPeerStates(dataDir string) []HandoverState {
	if dataDir == "" {
		return nil
	}
	peerCache.mu.Lock()
	defer peerCache.mu.Unlock()
	if time.Since(peerCache.read) < time.Second {
		return peerCache.states
	}
	peerCache.read = time.Now()
	peerCache.states = nil
	ents, err := os.ReadDir(handoverDir(dataDir))
	if err != nil {
		return nil
	}
	for _, de := range ents {
		name := de.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		if err != nil || pid == os.Getpid() {
			continue
		}
		st, ok := ReadHandoverState(dataDir, pid)
		if !ok {
			continue
		}
		if !st.Exited && !pidAlive(pid) {
			st.Exited = true
		}
		if !st.Exited {
			st.Busy = dropDeadBackground(dataDir, st)
		}
		peerCache.states = append(peerCache.states, st)
	}
	return peerCache.states
}

// #2732: a retiring process older than the fix above keeps listing a chat whose background work
// has no agent process left (12-10: pid 22240 for 4 hours, 7170 for 8). The new process checks
// the peer's journal itself: when all the peer has on the chat is background work and none of
// those agent processes is alive, the chat is not busy — the new process takes it now. The dead
// entries are marked taken so they are never resumed as cut turns either.
func dropDeadBackground(dataDir string, st HandoverState) []HandoverKey {
	if len(st.Busy) == 0 {
		return st.Busy
	}
	journals := map[string]map[string]*TurnJournalEntry{}
	out := make([]HandoverKey, 0, len(st.Busy))
	for _, k := range st.Busy {
		ens, ok := journals[k.Project]
		if !ok {
			ens = readJournalFile(TurnJournalPath(dataDir, k.Project) + retiringSuffix(st.PID))
			journals[k.Project] = ens
		}
		ids := deadBackgroundOnly(ens, k.InteractiveKey)
		if len(ids) == 0 {
			out = append(out, k)
			continue
		}
		for _, id := range ids {
			if _, dup := deadBackgroundSeen.LoadOrStore(strconv.Itoa(st.PID)+"\x00"+id, struct{}{}); dup {
				continue
			}
			markTaken(dataDir, st.PID, id)
			slog.Info("handover: the retiring process waits on background work whose agent process is gone; taking the chat over",
				"project", k.Project, "key", k.InteractiveKey, "peer_pid", st.PID, "turn", id)
		}
	}
	return out
}

var deadBackgroundSeen sync.Map // peer pid + "\x00" + turn id: logged and marked taken

// deadBackgroundOnly: the ids of the entries on key in a peer journal when every one of them waits
// for background work and none of their agent processes is alive; nil when a turn runs there, an
// agent is alive, or it cannot be told (no entry, no recorded process).
func deadBackgroundOnly(entries map[string]*TurnJournalEntry, key string) []string {
	var ids []string
	for id, en := range entries {
		if en.InteractiveKey != key || en.Held {
			continue
		}
		if en.BackgroundWork == "" || agentProcessLeft(en.AgentPID, en.AgentPGID) {
			return nil
		}
		ids = append(ids, id)
	}
	return ids
}

func resetHandoverPeerCache() {
	peerCache.mu.Lock()
	peerCache.read = time.Time{}
	peerCache.mu.Unlock()
}

// peerBusyOn: a live retiring process still runs a turn of this project on this chat.
func peerBusyOn(e *Engine, interactiveKey string) bool {
	return peerBusy(e.dataDir, e.name, interactiveKey)
}

// peerBusy: a live retiring process still runs a turn on key (an interactive or session key) of
// project ("" = any project).
func peerBusy(dataDir, project, key string) bool {
	if ProcessRetiring() || key == "" {
		return false
	}
	for _, st := range handoverPeerStates(dataDir) {
		if st.Exited {
			continue
		}
		for _, k := range st.Busy {
			if project != "" && k.Project != project {
				continue
			}
			if k.InteractiveKey == key || (k.SessionKey != "" && k.SessionKey == key) {
				return true
			}
		}
	}
	return false
}

// holdForPeer holds a message for a chat a retiring process is busy with; the takeover runs it
// when the chat is let go.
func holdMessageForPeer(e *Engine, p Platform, msg *Message, interactiveKey, workspaceDir string, session *Session) bool {
	if msg == nil || msg.inputTurn != nil || !peerBusyOn(e, interactiveKey) {
		return false
	}
	trigger := turnTriggerOf(msg)
	if trigger == "relay" || trigger == "relay_task" || trigger == TurnTriggerHeartbeat {
		return false
	}
	if keepResumed(e, msg.resumedFrom) {
		msg.restartHeld = true
		return true
	}
	en := TurnJournalEntry{SessionKey: msg.SessionKey, InteractiveKey: interactiveKey, WorkspaceDir: workspaceDir,
		Platform: msg.Platform, Trigger: trigger, TimerJobID: msg.timerJobID, Supplement: msg.supplement, MessageID: msg.MessageID, CronPin: msg.cronPin}
	if session != nil {
		en.AgentSessionID = session.GetAgentSessionID()
	}
	var ids []string
	if msg.MessageID != "" {
		ids = []string{msg.MessageID}
	}
	if !holdJournaled(e, en, []string{msg.Content}, ids) {
		return false
	}
	peer, ranFor := peerTurnInfo(e, interactiveKey)
	slog.Info("handover: message queued because the previous turn of this chat still runs in a retiring process",
		"project", e.name, "key", interactiveKey, "peer_pid", peer, "turn_running", ranFor.Round(time.Second))
	notifyPeerHold(e, p, msg.ReplyCtx, interactiveKey)
	startHandoverTakeover(e)
	msg.restartHeld = true
	return true
}

// splitPeerEntries takes out of entries the ones on a chat a live retiring process is busy with;
// the takeover handles them when the chat is let go.
func splitPeerEntries(e *Engine, entries []TurnJournalEntry) (mine, deferred []TurnJournalEntry) {
	for _, en := range entries {
		if peerBusyOn(e, en.InteractiveKey) {
			deferred = append(deferred, en)
			continue
		}
		mine = append(mine, en)
	}
	return mine, deferred
}

// takeover state of one engine
type handoverTakeover struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	stopped  bool
	running  bool
	deferred map[string]TurnJournalEntry // inherited entries left to a retiring process, by TurnID
	adopted  map[string]bool             // peer side-journal TurnIDs already taken over
	again    map[string]bool             // TurnIDs whose delivery was held: deliver once the chat is free
}

// takeovers: per engine, kept off Engine (engine_shape_test.go ratchet).
var (
	takeoversMu sync.Mutex
	takeovers   = map[*Engine]*handoverTakeover{}
)

func takeover(e *Engine) *handoverTakeover {
	takeoversMu.Lock()
	defer takeoversMu.Unlock()
	if e.ctx.Err() != nil {
		return nil
	}
	t := takeovers[e]
	if t == nil {
		t = &handoverTakeover{deferred: map[string]TurnJournalEntry{}, adopted: map[string]bool{}, again: map[string]bool{}}
		takeovers[e] = t
	}
	return t
}

func takeoverExisting(e *Engine) *handoverTakeover {
	takeoversMu.Lock()
	defer takeoversMu.Unlock()
	return takeovers[e]
}

// deferToPeer remembers inherited entries a retiring process still works on and starts the loop.
func deferToPeer(e *Engine, entries []TurnJournalEntry) {
	if len(entries) == 0 {
		return
	}
	t := takeover(e)
	if t == nil {
		return
	}
	t.mu.Lock()
	for _, en := range entries {
		t.deferred[en.TurnID] = en
		if j := e.turnJournalStore(); j != nil {
			j.setLeftToPeer(en.TurnID, true)
		}
	}
	t.mu.Unlock()
	slog.Info("handover: left to the retiring process until it lets go", "project", e.name, "entries", len(entries))
	startHandoverTakeover(e)
}

// handoverTakeoverEvery: how often the takeover looks at the retiring processes.
var handoverTakeoverEvery = 2 * time.Second

func startHandoverTakeover(e *Engine) {
	every := handoverTakeoverEvery
	t := takeover(e)
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.stopped || t.running || e.ctx.Err() != nil {
		t.mu.Unlock()
		return
	}
	t.running = true
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer func() {
			t.mu.Lock()
			t.running = false
			t.mu.Unlock()
			t.wg.Done()
		}()
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-tick.C:
			}
			if done := takeoverStep(e); done {
				return
			}
		}
	}()
}

// stopHandoverTakeover waits for any active takeover loop on e to exit. Call after e.cancel().
func stopHandoverTakeover(e *Engine) {
	takeoversMu.Lock()
	t := takeovers[e]
	delete(takeovers, e)
	takeoversMu.Unlock()
	if t == nil {
		return
	}
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()
	t.wg.Wait()
}

// takeoverStep takes over the chats the retiring processes let go of; true when nothing is left
// to wait for.
func takeoverStep(e *Engine) bool {
	j := e.turnJournalStore()
	if j == nil {
		return true
	}
	if ProcessRetiring() {
		return true // #2521: what is left runs in the newer process; delivered here it would only be held again
	}
	if restartDrainActive(e.dataDir) {
		return false // a drain holds messages for the next process; not ours to run now
	}
	t := takeover(e)
	if t == nil {
		return true
	}
	resetHandoverPeerCache()
	peers := handoverPeerStates(e.dataDir)
	side, busy, waiting := readPeerSides(e, peers)
	var resume []TurnJournalEntry
	t.mu.Lock()
	// released: interactive key let go in this step -> an entry on it (session key, workspace)
	released := settleDeferredLocked(e, t, side, busy)
	// what it left on chats it let go of
	for id, se := range side {
		en := se.en
		if t.adopted[id] || busy[en.InteractiveKey] {
			continue
		}
		switch {
		case en.Kind != "" && en.Kind != TurnKindTurn && en.BackgroundWork == "":
			// another part's entry (not a turn): left alone
		case en.Held && en.Abandoned:
			// given up on and said so: nothing to take over
		case en.Held:
			base := *en
			base.TurnID, base.Held, base.HeldMessages, base.QueuedMessages, base.QueuedMessageIDs, base.StartedAt = "", false, nil, nil, nil, time.Time{}
			base.ResumedAt, base.NoProgressCount = time.Time{}, 0 // it never ran (#2534)
			msgs, ids := en.heldMessages()
			if err := j.Hold(base, msgs, ids); err != nil {
				slog.Warn("handover: adopt held messages failed", "key", en.InteractiveKey, "error", err)
				continue
			}
			if err := j.Delete(id); err != nil { // inherited under the same id: moved, not copied
				slog.Warn("handover: delete adopted entry failed", "turn", id, "error", err)
			}
			slog.Info("handover: took over messages held by the retiring process", "project", e.name, "key", en.InteractiveKey, "messages", len(en.HeldMessages))
			released[en.InteractiveKey] = *en
		case se.exited:
			// it stopped (limit or crash) before this turn ended: resume it as an interrupted turn
			if err := j.adopt(*en); err != nil {
				slog.Warn("handover: adopt interrupted turn failed", "turn", id, "error", err)
				continue
			}
			resume = append(resume, *en)
			released[en.InteractiveKey] = *en
			slog.Info("handover: the retiring process stopped before this turn ended; resuming it", "project", e.name, "key", en.InteractiveKey, "turn", id)
		default:
			// alive, chat let go, entry still there: one it did not run; taken over when it exits
			continue
		}
		t.adopted[id] = true
		if en.Held || se.exited {
			for _, pid := range se.pids { // #2532: one entry can be in several side files
				markTaken(e.dataDir, pid, id)
			}
		}
	}
	t.mu.Unlock()
	// a chat let go: its session state from the retiring process first, then the held messages on it
	for _, en := range released {
		mergePeerSessions(e, peers, en)
	}
	for _, en := range j.List() {
		if t.takeAgain(en.TurnID, busy[en.InteractiveKey]) {
			resume = append(resume, en)
			continue
		}
		if !en.Held || j.isInherited(en.TurnID) || busy[en.InteractiveKey] || t.isDelivering(en.TurnID) {
			continue
		}
		if _, ok := released[en.InteractiveKey]; !ok {
			mergePeerSessions(e, peers, en) // held here while a peer was busy, let go since
		}
		resume = append(resume, en)
	}
	if len(resume) > 0 {
		t.markDelivering(resume)
		resumeEntries(e, resume)
	}
	t.mu.Lock()
	pending := len(t.deferred)
	left := map[int]bool{} // peers with entries not taken over yet
	for id, se := range side {
		if !t.adopted[id] {
			for _, pid := range se.pids {
				left[pid] = true
			}
		}
	}
	t.mu.Unlock()
	// #2532: an exited process's files go at once; kept until every peer was gone, one long turn kept
	// the files of all the installs since, and each new process read them again.
	for _, st := range peers {
		if st.Exited && !left[st.PID] {
			cleanupPeerFiles(e, st.PID)
		}
	}
	return !waiting && pending == 0
}

// peerSideEntry is an entry in the side journals of retiring processes.
type peerSideEntry struct {
	en     *TurnJournalEntry
	exited bool  // every process listing it has exited
	pids   []int // the processes listing it
}

// readPeerSides: the entries the peers' side journals hold and no newer process has taken over (by
// TurnID), the chats a live peer still works on, and whether any peer is alive.
func readPeerSides(e *Engine, peers []HandoverState) (side map[string]peerSideEntry, busy map[string]bool, alive bool) {
	side, busy = map[string]peerSideEntry{}, map[string]bool{}
	jpath := TurnJournalPath(e.dataDir, e.name)
	for _, st := range peers {
		if !st.Exited {
			alive = true
			for _, k := range st.Busy {
				if k.Project == e.name {
					busy[k.InteractiveKey] = true
				}
			}
		}
		taken := readTaken(e.dataDir, st.PID)
		for id, en := range readJournalFile(jpath + retiringSuffix(st.PID)) {
			if taken[id] {
				continue // an earlier new process took it over; the side file still lists it
			}
			se, dup := side[id]
			side[id] = peerSideEntry{en: en, exited: st.Exited && (!dup || se.exited), pids: append(se.pids, st.PID)}
		}
	}
	return side, busy, alive
}

// settleDeferred deletes the inherited entries a retiring process has finished since.
func settleDeferred(e *Engine) {
	if e.turnJournalStore() == nil {
		return
	}
	t := takeoverExisting(e)
	if t == nil {
		return
	}
	resetHandoverPeerCache()
	side, busy, _ := readPeerSides(e, handoverPeerStates(e.dataDir))
	t.mu.Lock()
	defer t.mu.Unlock()
	settleDeferredLocked(e, t, side, busy)
}

// settleDeferredLocked (t.mu held) settles the deferred entries on chats let go: gone from the
// retiring process's journal = it finished them. Returns the chats let go.
func settleDeferredLocked(e *Engine, t *handoverTakeover, side map[string]peerSideEntry, busy map[string]bool) map[string]TurnJournalEntry {
	j := e.turnJournalStore()
	released := map[string]TurnJournalEntry{}
	for id, d := range t.deferred {
		if busy[d.InteractiveKey] {
			continue
		}
		j.setLeftToPeer(id, false)
		if _, still := side[id]; !still {
			if err := j.Delete(id); err != nil {
				slog.Warn("handover: delete finished entry failed", "turn", id, "error", err)
			}
			slog.Info("handover: the retiring process finished this turn", "project", e.name, "key", d.InteractiveKey, "turn", id)
		}
		delete(t.deferred, id)
		released[d.InteractiveKey] = d
	}
	return released
}

// takeAgain: turnID's delivery was held and its chat is free now; clears the mark.
func (t *handoverTakeover) takeAgain(turnID string, busy bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if busy || !t.again[turnID] {
		return false
	}
	delete(t.again, turnID)
	return true
}

// keepResumed: a message being held is the delivery of journal entry turnID. That entry stays as it
// is and is delivered later; a held copy next to it ran the message twice, and a copy of the copy at
// every further restart (#2521). False when there is no such entry.
func keepResumed(e *Engine, turnID string) bool {
	j := e.turnJournalStore()
	if j == nil || turnID == "" {
		return false
	}
	ok, err := j.Update(turnID, func(x *TurnJournalEntry) { x.ResumedAt = time.Time{} }) // not a resume without progress
	if err != nil {
		slog.Warn("handover: keep resumed entry failed", "turn", turnID, "error", err)
	}
	if !ok {
		return false
	}
	slog.Info("handover: resume held; its entry stays for later", "project", e.name, "turn", turnID)
	if !ProcessRetiring() {
		if t := takeover(e); t != nil {
			t.mu.Lock()
			t.again[turnID] = true
			t.mu.Unlock()
			startHandoverTakeover(e)
		}
	}
	return true
}

// takenPath lists the side-journal entries of retiring process pid that a newer process has taken
// over. The side file belongs to the retiring process and keeps listing them, so without this every
// later process took the same messages over again (#2521).
func takenPath(dataDir string, pid int) string {
	return filepath.Join(handoverDir(dataDir), strconv.Itoa(pid)+".taken")
}

func readTaken(dataDir string, pid int) map[string]bool {
	data, err := os.ReadFile(takenPath(dataDir, pid))
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for _, id := range strings.Fields(string(data)) {
		out[id] = true
	}
	return out
}

func markTaken(dataDir string, pid int, turnID string) {
	f, err := os.OpenFile(takenPath(dataDir, pid), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("handover: taken list not written", "pid", pid, "turn", turnID, "error", err)
		return
	}
	defer f.Close()
	_, _ = f.WriteString(turnID + "\n")
}

// markInheritedTaken: entries this process inherited and runs itself are not also taken from a side file.
func markInheritedTaken(e *Engine, entries []TurnJournalEntry) {
	for _, st := range handoverPeerStates(e.dataDir) {
		side := readJournalFile(TurnJournalPath(e.dataDir, e.name) + retiringSuffix(st.PID))
		for _, en := range entries {
			if side[en.TurnID] != nil {
				markTaken(e.dataDir, st.PID, en.TurnID)
			}
		}
	}
}

func (t *handoverTakeover) isDelivering(turnID string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.adopted["deliver:"+turnID]
}

func (t *handoverTakeover) markDelivering(entries []TurnJournalEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, en := range entries {
		t.adopted["deliver:"+en.TurnID] = true
	}
}

// mergePeerSessions copies the session state of the chat from each retiring process's snapshot
// side files (agent session id, last seen message), so the next turn resumes the conversation the
// retiring process last ran.
func mergePeerSessions(e *Engine, peers []HandoverState, en TurnJournalEntry) {
	if en.WorkspaceDir != "" {
		_, _, _ = e.getOrCreateWorkspaceAgent(en.WorkspaceDir) // its session store must exist to take the state over
	}
	keys := []string{en.InteractiveKey, en.SessionKey}
	for _, sm := range e.allSessionManagers() {
		if sm.StorePath() == "" {
			continue
		}
		for _, st := range peers {
			side := sm.StorePath() + retiringSuffix(st.PID)
			for _, k := range keys {
				if k == "" {
					continue
				}
				if n := sm.mergeUserFrom(side, k); n > 0 {
					slog.Info("handover: took over session state from the retiring process", "project", e.name, "key", k, "sessions", n)
				}
			}
		}
	}
}

// cleanupPeerFiles removes an exited peer's state and side files once everything is taken over.
func cleanupPeerFiles(e *Engine, pid int) {
	suffix := retiringSuffix(pid)
	_ = os.Remove(TurnJournalPath(e.dataDir, e.name) + suffix)
	for _, sm := range e.allSessionManagers() {
		if sm.StorePath() != "" {
			_ = os.Remove(sm.StorePath() + suffix)
		}
	}
	// the state file is shared by all projects: the last engine to look removes it when every
	// project's journal side file is gone
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(TurnJournalPath(e.dataDir, e.name)), "*"+suffix))
	if len(matches) == 0 {
		_ = os.Remove(handoverStatePath(e.dataDir, pid))
		_ = os.Remove(takenPath(e.dataDir, pid))
	}
}

// readJournalFile reads a journal file as entries by TurnID (nil when absent).
func readJournalFile(path string) map[string]*TurnJournalEntry {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	var list []*TurnJournalEntry
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	out := make(map[string]*TurnJournalEntry, len(list))
	for _, en := range list {
		if en != nil && en.TurnID != "" {
			out[en.TurnID] = en
		}
	}
	return out
}

// HandoverSummary is one line for logs: the retiring processes and what they are busy with.
func HandoverSummary(dataDir string) string {
	resetHandoverPeerCache()
	var parts []string
	for _, st := range handoverPeerStates(dataDir) {
		state := "running"
		if st.Exited {
			state = "exited"
		}
		parts = append(parts, fmt.Sprintf("pid %d %s busy %d", st.PID, state, len(st.Busy)))
	}
	return strings.Join(parts, "; ")
}
