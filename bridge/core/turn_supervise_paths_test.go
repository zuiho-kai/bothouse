package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The three paths of the break supervisor (#2885) the matrix (TestTurnBreakMatrix) does not
// reach: a broken entry an earlier process left (restart), a broken entry nobody handed to the
// supervisor (the minute scan), and a role's broken workspace work given to a free teammate.
// Same fake backend and real clock at 1/turnBreakScale as the matrix.

// decideLog records the supervisor's decisions of one engine.
type decideLog struct {
	mu  sync.Mutex
	got []brokenDecision
}

func watchDecisions(e *Engine) *decideLog {
	l := &decideLog{}
	s := turnSupOf(e)
	s.mu.Lock()
	s.onDecide = func(_ TurnJournalEntry, d brokenDecision) {
		l.mu.Lock()
		l.got = append(l.got, d)
		l.mu.Unlock()
	}
	s.mu.Unlock()
	return l
}

func (l *decideLog) actions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, d := range l.got {
		out = append(out, d.action.String())
	}
	return out
}

// brokenPathEntry: a turn on key that ran a tool and then broke (cls: the error class).
func brokenPathEntry(id, project, key, cls string, initiatorKind, initiatorID string) TurnJournalEntry {
	now := time.Now()
	return TurnJournalEntry{
		TurnID:          id,
		Project:         project,
		SessionKey:      key,
		InteractiveKey:  key,
		Platform:        chatPlatform(key),
		Trigger:         TurnTriggerUser,
		InitiatorKind:   initiatorKind,
		InitiatorID:     initiatorID,
		AgentType:       "stub-" + project,
		LastUserMessage: "把 #12 合了",
		LastStep:        "Bash gh pr merge 12",
		StartedAt:       now.Add(-10 * time.Second),
		ProgressAt:      now.Add(-2 * time.Second),
		Interrupted:     true,
		InterruptedAt:   now.Add(-time.Second),
		BreakCount:      1,
		Outcome:         &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: cls},
	}
}

// writeInheritedJournal leaves entries on disk as an earlier process would (before the engine
// opens its journal).
func writeInheritedJournal(t *testing.T, dataDir, project string, entries ...TurnJournalEntry) {
	t.Helper()
	path := TurnJournalPath(dataDir, project)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func toldInChat(r *breakRole) bool {
	for _, p := range r.plats {
		for _, m := range p.sentAll() {
			if strings.Contains(m.text, "⚠️ "+brokenHandoffHead) {
				return true
			}
		}
	}
	return false
}

func firstPrompt(a *breakScriptAgent) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.prompts) == 0 {
		return ""
	}
	return a.prompts[0]
}

func pathWait(d time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

func newPathsTeam(t *testing.T, dataDir string) (lead, worker *breakRole) {
	t.Helper()
	resetTeamTurns(t)
	teamDir := t.TempDir()
	parents := mapParent{"discord:ws1": "discord:chatA"}
	lead = newBreakRole(t, "orange", "橘", "1001", true, teamDir, dataDir, parents)
	worker = newBreakRole(t, "whale", "鲸鱼娘", "1002", false, teamDir, dataDir, parents)
	writePassWakeLeadSelection(t, dataDir, "orange", "橘")
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine(lead.e.name, lead.e)
	rm.RegisterEngine(worker.e.name, worker.e)
	lead.e.relayManager, worker.e.relayManager = rm, rm
	return lead, worker
}

// Path 1a: a turn that broke off in the earlier process (rate limit, Outcome kept) and is still
// in the journal at start goes to the supervisor and is resumed once on its session with the
// 「上一轮因…断了」 prompt — not also re-run by the plain restart resume, nobody told or woken.
func TestTurnBreakPathRestartResumesInherited(t *testing.T) {
	shortenTurnBreakWaits(t)
	dataDir := t.TempDir()
	key := "discord:chatA:u1"
	writeInheritedJournal(t, dataDir, "whale", brokenPathEntry("old-rl", "whale", key, "rate_limit", TurnInitiatorPerson, "u1"))
	lead, worker := newPathsTeam(t, dataDir)
	log := watchDecisions(worker.e)

	worker.e.ResumeInterruptedTurns()
	if !pathWait(scaled(2*time.Minute), func() bool { return worker.agent.promptsWith("断了）在做") > 0 }) {
		t.Fatalf("inherited break not resumed within %s; decisions %v, prompts %d", scaled(2*time.Minute), log.actions(), worker.agent.promptCount())
	}
	time.Sleep(scaled(30 * time.Second)) // room for a second (wrong) resume or a notice
	if got := log.actions(); len(got) == 0 || got[0] != "resume" {
		t.Fatalf("decisions: %v, want resume first", got)
	}
	if n := worker.agent.promptCount(); n != 1 {
		t.Fatalf("resumed %d times, want once (supervisor only, not the plain restart resume too)", n)
	}
	if !strings.Contains(firstPrompt(worker.agent), "限流") {
		t.Fatalf("resume prompt must say why it broke: %q", firstPrompt(worker.agent))
	}
	if toldInChat(worker) || lead.agent.promptCount() > 0 {
		t.Fatalf("a resumable break must not be handed off: told=%v lead prompts=%d", toldInChat(worker), lead.agent.promptCount())
	}
}

// Path 1b: an inherited break that waiting does not cure (login) is handed to its initiator at
// start: the person is told in the channel, the primary role woken; it is not resumed, and the
// entry is gone.
func TestTurnBreakPathRestartHandsOffInherited(t *testing.T) {
	shortenTurnBreakWaits(t)
	dataDir := t.TempDir()
	key := "discord:chatA:u1"
	writeInheritedJournal(t, dataDir, "whale", brokenPathEntry("old-login", "whale", key, errClassPermanent.String(), TurnInitiatorPerson, "u1"))
	lead, worker := newPathsTeam(t, dataDir)
	log := watchDecisions(worker.e)

	worker.e.ResumeInterruptedTurns()
	if !pathWait(scaled(2*time.Minute), func() bool { return toldInChat(worker) && lead.agent.promptCount() > 0 }) {
		t.Fatalf("inherited login break not handed off: decisions %v told=%v lead prompts=%d", log.actions(), toldInChat(worker), lead.agent.promptCount())
	}
	time.Sleep(scaled(30 * time.Second))
	if got := log.actions(); len(got) != 1 || got[0] != "handoff" {
		t.Fatalf("decisions: %v, want one handoff", got)
	}
	if n := worker.agent.promptCount(); n != 0 {
		t.Fatalf("a login break must not be resumed (%d prompts)", n)
	}
	if _, ok := worker.e.turnJournalStore().Get("old-login"); ok {
		t.Fatal("handed-off entry must leave the journal")
	}
}

// Path 2: a broken entry of this process that never reached superviseBroken (the hand-off at the
// turn end missed, a timer lost) is picked up by the minute scan: nothing before the first scan,
// resumed after it.
func TestTurnBreakPathScanPicksUpMissedBreak(t *testing.T) {
	shortenTurnBreakWaits(t)
	dataDir := t.TempDir()
	lead, worker := newPathsTeam(t, dataDir)
	log := watchDecisions(worker.e)
	j := worker.e.turnJournalStore()
	key := "discord:chatA:u1"
	en := brokenPathEntry("", "whale", key, "transient", TurnInitiatorPerson, "u1")
	en.Interrupted, en.InterruptedAt, en.Outcome = false, time.Time{}, nil
	began, err := j.Begin(en)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Update(began.TurnID, func(x *TurnJournalEntry) {
		x.Outcome = &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: "transient"}
		x.BreakCount = 1
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Mark(began.TurnID); err != nil { // the turn ended broken; superviseBroken is NOT called
		t.Fatal(err)
	}
	scanStarted := time.Now()
	startTurnSupervisor(worker.e)

	time.Sleep(turnSuperviseScan / 2)
	if got := log.actions(); len(got) != 0 || worker.agent.promptCount() != 0 {
		t.Fatalf("before the first scan nothing may act on it: decisions %v prompts %d", got, worker.agent.promptCount())
	}
	if !pathWait(turnSuperviseScan+scaled(2*time.Minute), func() bool { return worker.agent.promptsWith("断了）在做") > 0 }) {
		t.Fatalf("scan did not pick up the missed break: decisions %v", log.actions())
	}
	if since := time.Since(scanStarted); since < turnSuperviseScan {
		t.Fatalf("resumed after %s, before the first scan (%s): not the scan's doing", since, turnSuperviseScan)
	}
	time.Sleep(scaled(30 * time.Second))
	if n := worker.agent.promptsWith("断了）在做"); n != 1 {
		t.Fatalf("resumed %d times, want once (later scans must skip it)", n)
	}
	if toldInChat(worker) || lead.agent.promptCount() > 0 {
		t.Fatal("a resumable missed break must not be handed off")
	}
}

// Path 3: a role started the work, the broken role owns the workspace's board handoff, and a
// teammate is free: the hand-off reassigns it to the teammate (board owner moves, teammate gets
// the takeover prompt, channel told who took it) instead of waking the initiating role, and the
// broken role is not resumed.
func TestTurnBreakPathReassignsToFreeTeammate(t *testing.T) {
	shortenTurnBreakWaits(t)
	dataDir := t.TempDir()
	lead, worker := newPathsTeam(t, dataDir)
	parents := mapParent{"discord:ws1": "discord:chatA"}
	third := newBreakRole(t, "longniang", "龙娘", "1003", false, lead.e.team.dir, dataDir, parents)
	rm := lead.e.relayManager
	rm.RegisterEngine(third.e.name, third.e)
	third.e.relayManager = rm
	third.e.timerScheduler.RegisterEngine(third.e.name, third.e) // the takeover wake is a timer job
	bots := map[string]string{"orange": "orange", "whale": "whale", "longniang": "longniang"}
	rm.Bind("discord", "chatA", bots)
	rm.Bind("discord", "ws1", bots)
	for _, r := range []*breakRole{lead, worker, third} {
		r.e.recoverQuotaFor(r.e.quotaScopeFor(r.e.agent, modelOf(r.e.agent)))
	}
	worker.e.handoffWatchOn.Store(true)

	ws, chat := "discord:ws1", "discord:chatA"
	now := time.Now()
	teamWorkspaceStore.mu.Lock()
	st := testLoadTeamWorkspacesLocked(teamWorkspacePath(dataDir))
	st.Handoffs = map[string][]TeamHandoff{ws: {{Chat: chat, At: now, Due: now.Add(time.Hour), Owner: "whale", Title: "#170 额度用量快捷按钮", Board: 170}}}
	st.Parents = map[string][]TeamWorkspace{chat: {{ID: "ws1", Name: "ws-170"}}} // ws1 belongs to chatA (Engine.WorkspaceParent)
	err := saveTeamWorkspacesLocked(teamWorkspacePath(dataDir), st)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	writeReleaseBoard(t, lead.e, map[string]any{"id": 170, "what": "额度用量快捷按钮", "where": "/notes/h170.md", "status": "进行中", "who": "whale", "ws": ws, "sk": ws, "chat": chat})

	log := watchDecisions(worker.e)
	j := worker.e.turnJournalStore()
	// a login break: waiting does not help, so it is handed off at once
	en := brokenPathEntry("", "whale", ws, "", TurnInitiatorRole, "orange")
	en.Trigger = TurnTriggerWorkspace
	en.Interrupted, en.InterruptedAt, en.Outcome = false, time.Time{}, nil
	began, err := j.Begin(en)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Update(began.TurnID, func(x *TurnJournalEntry) {
		x.Outcome = &turnOutcome{Kind: turnOutcomeBroken, Reason: outcomeReasonAgentError, ErrClass: errClassPermanent.String()}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Mark(began.TurnID); err != nil {
		t.Fatal(err)
	}
	superviseBroken(worker.e, began.TurnID)

	if !pathWait(scaled(2*time.Minute), func() bool { return third.agent.promptsWith("从停点接着做") > 0 }) {
		t.Fatalf("free teammate not given the work: decisions %v, longniang prompts %d, board %+v", log.actions(), third.agent.promptCount(), readTeamTaskBoard(lead.e.team.dir))
	}
	time.Sleep(scaled(30 * time.Second))
	if got := log.actions(); len(got) != 1 || got[0] != "handoff" {
		t.Fatalf("decisions: %v, want one handoff", got)
	}
	if items := readTeamTaskBoard(lead.e.team.dir); len(items) != 1 || !third.e.quotaOwns(items[0].Who) {
		t.Fatalf("board owner must move to the free teammate: %+v", items)
	}
	teamWorkspaceStore.mu.Lock()
	h := testLoadTeamWorkspacesLocked(teamWorkspacePath(dataDir)).Handoffs[ws][0]
	teamWorkspaceStore.mu.Unlock()
	if !third.e.quotaOwns(h.Owner) {
		t.Fatalf("handoff owner must move: %+v", h)
	}
	if n := lead.agent.promptCount(); n != 0 {
		t.Fatalf("the initiating role must not be woken when the work was reassigned (%d prompts: %q)", n, firstPrompt(lead.agent))
	}
	if n := worker.agent.promptCount(); n != 0 {
		t.Fatalf("the broken role must not be resumed (%d prompts)", n)
	}
	if toldInChat(worker) {
		t.Fatal("reassigned work must not also post the ⚠️ hand-off line")
	}
	var notice bool
	for _, r := range []*breakRole{lead, worker, third} {
		for _, p := range r.plats {
			for _, m := range p.sentAll() {
				if strings.Contains(m.text, "已自动改派给") {
					notice = true
				}
			}
		}
	}
	if !notice {
		t.Fatal("the channel must be told who took the work")
	}
}
