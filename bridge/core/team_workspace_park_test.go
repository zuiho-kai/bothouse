package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// handoffsOf returns a copy of the recorded handoffs to workspace key.
func handoffsOf(e *Engine, key string) []TeamHandoff {
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	return append([]TeamHandoff(nil), testLoadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir)).Handoffs[key]...)
}

// Discord/Feishu (the bridge records the owner): parking the only task frees the workspace at
// once, keeps the handoff (Parked, not Closed) and resets the lead's session there, so another
// chat channel takes it with a clean context.
func TestWorkspaceParkFreesAndResetsSession(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}
	old := e.sessions.GetOrCreateActive(exitWSKey)
	old.SetAgentSessionID("a1", "test")
	old.AddHistory("user", "旧活的上下文")
	oldID := old.ID

	freed, err := e.ParkTeamWorkspace(exitWSKey)
	if err != nil || !freed {
		t.Fatalf("park = %v, %v; want freed", freed, err)
	}
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("ws1 still owned after its only task was parked")
	}
	hs := handoffsOf(e, "discord:ws1")
	if len(hs) != 1 || hs[0].Parked.IsZero() || !hs[0].Closed.IsZero() {
		t.Fatalf("handoffs = %+v, want one parked, not closed", hs)
	}
	fresh := e.sessions.GetOrCreateActive(exitWSKey)
	if fresh.ID == oldID || fresh.GetAgentSessionID() != "" || len(fresh.GetHistory(0)) != 0 {
		t.Fatalf("session not reset: id %s (old %s), agent %q, history %d", fresh.ID, oldID, fresh.GetAgentSessionID(), len(fresh.GetHistory(0)))
	}
	if from, _ := fresh.TakeHandoffFrom(); from != "" {
		t.Fatalf("fresh session inherits the paused task's transcript %q", from)
	}
	// #1729: free means free. A's paused task does not keep ws1 for A (it resumes in whichever
	// workspace is free, with its saved session); B takes it.
	if err := e.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); err != nil {
		t.Fatalf("claim by B of a free workspace = %v", err)
	}
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); !errors.Is(err, ErrTeamWorkspaceOwned) {
		t.Fatalf("claim by A while B has it = %v, want ErrTeamWorkspaceOwned", err)
	}
	if _, err := e.ParkTeamWorkspace("discord:ws9"); !errors.Is(err, ErrTeamWorkspaceNotOwned) {
		t.Fatalf("park of an unowned workspace = %v, want ErrTeamWorkspaceNotOwned", err)
	}
}

// Two tasks in one workspace: parking one keeps it owned (the other is in work); parking the
// second frees it. A later reset does not close the parked handoffs.
func TestWorkspaceParkKeepsWhileOtherTaskInWork(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	for range 2 {
		if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
			t.Fatal(err)
		}
	}
	if freed, err := e.ParkTeamWorkspace("discord:ws1"); err != nil || freed {
		t.Fatalf("park first = %v, %v; want kept", freed, err)
	}
	if p, ok := e.WorkspaceParent("ws1"); !ok || p != "chatA" {
		t.Fatalf("parent after parking one of two = %q,%v", p, ok)
	}
	if err := e.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); !errors.Is(err, ErrTeamWorkspaceOwned) {
		t.Fatalf("claim by B = %v, want ErrTeamWorkspaceOwned", err)
	}
	if freed, err := e.ParkTeamWorkspace("discord:ws1"); err != nil || !freed {
		t.Fatalf("park second = %v, %v; want freed", freed, err)
	}
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("ws1 still owned after both tasks were parked")
	}
	for _, h := range handoffsOf(e, "discord:ws1") {
		if h.Parked.IsZero() || !h.Closed.IsZero() {
			t.Fatalf("handoff %+v: want parked, not closed", h)
		}
	}
}

// A paused task resumes through claim (no separate command): the owner comes back and the new
// handoff is appended next to the parked one. A workspace left free by a paused task is any chat
// channel's to take (#1729); the paused task then resumes in another free one.
func TestWorkspaceParkResumeByClaim(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ParkTeamWorkspace("discord:ws1"); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatalf("resume by claim = %v", err)
	}
	if p, ok := e.WorkspaceParent("ws1"); !ok || p != "chatA" {
		t.Fatalf("parent after resume = %q,%v", p, ok)
	}
	hs := handoffsOf(e, "discord:ws1")
	if len(hs) != 2 || hs[0].Parked.IsZero() || !teamHandoffOpen(hs[1]) {
		t.Fatalf("handoffs = %+v, want the parked one and a new open one", hs)
	}
	if _, err := e.ParkTeamWorkspace("discord:ws1"); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); err != nil {
		t.Fatalf("claim by B of the workspace the paused task left free = %v", err)
	}
	if p, ok := e.WorkspaceParent("ws1"); !ok || p != "chatB" {
		t.Fatalf("parent after B's claim = %q,%v", p, ok)
	}
}

// parkingPlatform is a cloud_web-like platform that also takes park requests
// (TeamWorkspaceParker); parkErr answers them (e.g. an older gateway's busy).
type parkingPlatform struct {
	*ownerPlatform
	parkMu  sync.Mutex
	parkErr error
	parks   []string // "ws@claim"
}

func (p *parkingPlatform) ParkTeamWorkspaceChannel(_ context.Context, ws, claim string) error {
	p.parkMu.Lock()
	p.parks = append(p.parks, ws+"@"+claim)
	err := p.parkErr
	p.parkMu.Unlock()
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.owner = ""
	p.mu.Unlock()
	p.released <- ws
	return nil
}

// cloud_web/DSH: park asks the gateway to pause and release (naming the claim); the record
// stays pending until it agrees. A busy answer (older gateway without park) keeps it and the
// park is retried before the next claim.
func TestWorkspaceParkOnPlatformRetries(t *testing.T) {
	e, op := newOwnerFixture(t)
	p := &parkingPlatform{ownerPlatform: op, parkErr: errors.New("cloud_web: team_workspace release: busy")}
	e.platforms = []Platform{p}
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}
	if freed, err := e.ParkTeamWorkspace("discord:ws1"); err != nil || !freed {
		t.Fatalf("park = %v, %v", freed, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		p.parkMu.Lock()
		n := len(p.parks)
		p.parkMu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("gateway not asked to park ws1")
		}
		time.Sleep(10 * time.Millisecond)
	}
	teamWorkspaceOpMu.Lock()
	teamWorkspaceOpMu.Unlock()
	if got, ok := e.WorkspaceParent("ws1"); !ok || got != "chatA" {
		t.Fatalf("busy park dropped A's record: %q,%v", got, ok)
	}
	if err := e.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); !errors.Is(err, ErrTeamWorkspaceOwned) {
		t.Fatalf("claim by B while the gateway is busy = %v", err)
	}
	p.parkMu.Lock()
	p.parkErr = nil
	p.parkMu.Unlock()
	if err := e.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); err != nil {
		t.Fatalf("claim by B after the gateway parked ws1 = %v", err)
	}
	p.parkMu.Lock()
	defer p.parkMu.Unlock()
	for _, x := range p.parks {
		if x != "ws1@1" {
			t.Fatalf("park %q does not name A's claim 1", x)
		}
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	if len(op.releases) != 0 {
		t.Fatalf("plain release sent for a park: %v", op.releases)
	}
}

// Discord/Feishu do not count tasks (ActiveKnown false): a free workspace with a task in work on
// the bridge's record is busy and skipped (one task per workspace, a7212692 #615); parked ones
// do not count.
func TestWorkspacePlanSkipsBusyByOwnCount(t *testing.T) {
	path := teamWorkspacePath(t.TempDir())
	self := TeamChannel{ID: "100", Name: "聊天", ParentID: "cat"}
	guild := []TeamChannel{self, {ID: "201", Name: "工作区1", ParentID: "cat"}, {ID: "202", Name: "工作区2", ParentID: "cat"}}
	now := time.Now()
	set := func(open, parked int) {
		var hs []TeamHandoff
		for range open {
			hs = append(hs, TeamHandoff{Chat: "discord:100", At: now})
		}
		for range parked {
			hs = append(hs, TeamHandoff{Chat: "discord:100", At: now, Parked: now})
		}
		teamWorkspaceStore.mu.Lock()
		st := testLoadTeamWorkspacesLocked(path)
		st.Parents = map[string][]TeamWorkspace{}
		st.Handoffs = map[string][]TeamHandoff{"discord:201": hs}
		teamWorkspaceStore.mu.Unlock()
	}
	for _, c := range []struct {
		open, parked int
		want         string
	}{{3, 0, "202"}, {1, 0, "202"}, {0, 0, "201"}, {0, 5, "201"}} {
		set(c.open, c.parked)
		_, _, _, adopted, err := teamWorkspacePlan(path, "discord:100", self, guild, true)
		if err != nil || adopted != c.want {
			t.Fatalf("open %d parked %d: adopted %q, %v; want %s", c.open, c.parked, adopted, err, c.want)
		}
	}
}

// A state file from before park (no "parked") reads as before; an old record whose only handoff
// was parked is free after the upgrade like a finished one.
func TestWorkspaceParkStateCompatible(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	raw := `{"parents":{"discord:chatA":[{"name":"工作区1","id":"ws1"}],"discord:chatB":[{"name":"工作区2","id":"ws2"}]},
"handoffs":{"discord:ws1":[{"chat":"discord:chatA","at":"` + at + `"}],"discord:ws2":[{"chat":"discord:chatB","at":"` + at + `","parked":"` + at + `"}]}}`
	if err := os.WriteFile(teamWorkspacePath(dir), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	forgetWorkspaceCache(dir)
	teamWorkspaceStore.mu.Lock()
	st := testLoadTeamWorkspacesLocked(teamWorkspacePath(dir))
	_, ws1 := teamWorkspaceOwnerLocked(st, "discord", "ws1")
	owner2, _ := teamWorkspaceOwnerLocked(st, "discord", "ws2")
	open, parked := teamWorkspaceCountsLocked(st, "discord:ws1")
	teamWorkspaceStore.mu.Unlock()
	if ws1.ID != "ws1" || open != 1 || parked != 0 {
		t.Fatalf("old open handoff: record %+v open %d parked %d", ws1, open, parked)
	}
	if owner2 != "" {
		t.Fatalf("old record with only a parked handoff still owned by %q", owner2)
	}
	b, _ := json.Marshal(TeamHandoff{Chat: "discord:x"})
	if string(b) != `{"chat":"discord:x"}` {
		t.Fatalf("unparked handoff writes %s", b)
	}
}

// POST /team/workspace/park: 400 without session_key, 404 for a workspace nobody owns; the
// last task in work frees it and resets the teammates' sessions there too; with another task in
// work it answers freed=false and keeps their sessions.
func TestTeamWorkspaceParkAPI(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	e.teamWS = newTeamWorkspaces()
	sub := NewEngine("sub", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(sub.cancel)
	s := &APIServer{engines: map[string]*Engine{"lead": e, "sub": sub}}
	park := func(body string) (*httptest.ResponseRecorder, TeamWorkspaceParkResult) {
		rec := httptest.NewRecorder()
		s.handleTeamWorkspacePark(rec, httptest.NewRequest(http.MethodPost, "/team/workspace/park", strings.NewReader(body)))
		var r TeamWorkspaceParkResult
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec, r
	}
	if rec, _ := park(`{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no session_key: %d", rec.Code)
	}
	if rec, _ := park(`{"session_key":"discord:ws1"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unowned: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 2; i++ {
		if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
			t.Fatal(err)
		}
	}
	subOld := sub.sessions.GetOrCreateActive("discord:ws1:u2")
	subOld.AddHistory("user", "队友在旧活里的上下文")
	if rec, _ := park(`{"session_key":"discord:ws1","chat":"discord:chatB"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("park for a chat that does not own ws1: %d %s", rec.Code, rec.Body.String())
	}
	if rec, _ := park(`{"session_key":"discord:ws1","chat":"discord:chatA","before":"yesterday"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad before: %d %s", rec.Code, rec.Body.String())
	}
	if rec, r := park(`{"session_key":"discord:chatA:u1","workspace_id":"ws1"}`); rec.Code != http.StatusOK || r.Freed || r.Workspace != "discord:ws1" {
		t.Fatalf("park 1 of 2: %d %s", rec.Code, rec.Body.String())
	}
	if got := sub.sessions.GetOrCreateActive("discord:ws1:u2"); got.ID != subOld.ID {
		t.Fatal("teammate session reset while another task is in work")
	}
	if rec, r := park(`{"session_key":"discord:ws1:u1"}`); rec.Code != http.StatusOK || !r.Freed {
		t.Fatalf("park 2 of 2: %d %s", rec.Code, rec.Body.String())
	}
	if got := sub.sessions.GetOrCreateActive("discord:ws1:u2"); got.ID == subOld.ID || len(got.GetHistory(0)) != 0 {
		t.Fatal("teammate session not reset when the workspace was freed")
	}
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("ws1 still owned")
	}
}

// Pausing chat A's task must not touch the workspace once it is a later task's: A's task finished
// (the workspace was released after it) and A claimed it again for a later task (chat B never
// takes it, #762). The board names the chat and when it bound the task; park then refuses (not
// owned) and the later task stays in work.
func TestWorkspaceParkOnlyTheChatsOwnTask(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}
	boundA := time.Now()
	time.Sleep(2 * time.Millisecond)
	if !e.releaseTeamWorkspace(exitWSKey, time.Now(), false) { // A's task done: back to the pool
		t.Fatal("ws1 not released after its task")
	}

	// A claims ws1 again for a later task D. Pausing the old task parks nothing.
	time.Sleep(2 * time.Millisecond)
	if err := e.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}
	boundD := time.Now()
	if _, err := e.ParkTeamWorkspaceFor("discord:ws1", "discord:chatA", boundA); !errors.Is(err, ErrTeamWorkspaceNotOwned) {
		t.Fatalf("A pausing its old task while ws1 works on D = %v, want ErrTeamWorkspaceNotOwned", err)
	}
	if p, ok := e.WorkspaceParent("ws1"); !ok || p != "chatA" {
		t.Fatalf("parent = %q,%v; want chatA (D in work)", p, ok)
	}
	// Pausing D itself (bound after its claim) parks it and frees the workspace.
	if freed, err := e.ParkTeamWorkspaceFor("discord:ws1", "discord:chatA", boundD); err != nil || !freed {
		t.Fatalf("A pausing D = %v, %v; want freed", freed, err)
	}
}

// #1729: th ask runs inside the workspace's own turn. Its park pauses the task at once but
// leaves the workspace and the session alone until that turn ends (11-17 00:52: the reset closed
// the session of the turn that was running the command, waited two minutes for it under the
// workspace lock, and every workspace list and claim on the bridge timed out meanwhile).
func TestWorkspaceParkFromItsOwnTurnFreesAtTurnEnd(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatal(err)
	}
	s := e.sessions.GetOrCreateActive(exitWSKey)
	s.SetAgentSessionID("a1", "test")
	sid := s.ID
	end := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: e.name, TaskID: 7})

	freed, err := e.ParkTeamWorkspaceWhy(exitWSKey, "", time.Time{}, "workspace park", false)
	if err != nil || freed {
		t.Fatalf("park under its own turn = %v, %v; want paused, not freed yet", freed, err)
	}
	if task, _, _ := e.TeamTask(7); task.State != TeamTaskPaused {
		t.Fatalf("task state = %q, want paused at once", task.State)
	}
	if _, ok := e.WorkspaceParent("ws1"); !ok {
		t.Fatal("ws1 given back while the turn that asked still runs in it")
	}
	if cur := e.sessions.GetOrCreateActive(exitWSKey); cur.ID != sid || cur.GetAgentSessionID() != "a1" {
		t.Fatal("session reset under the running turn")
	}
	// Another task is kept out while that turn runs; the same task may come back into it.
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "u", 8); !errors.Is(err, ErrTeamWorkspaceOwned) {
		t.Fatalf("claim of another task during the turn = %v, want ErrTeamWorkspaceOwned", err)
	}

	end()
	e.releaseReturnedWorkspace(exitWSKey)
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("ws1 still owned after the turn that paused its task ended")
	}
	if cur := e.sessions.GetOrCreateActive(exitWSKey); cur.ID == sid || cur.GetAgentSessionID() != "" {
		t.Fatal("session not reset when the workspace was given back")
	}
}

// The answer arrives before the asking turn ends: the task is claimed back into the same
// workspace, and the turn's end neither frees it nor resets the session it continues in.
func TestWorkspaceParkFromItsOwnTurnKeptWhenResumed(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatal(err)
	}
	s := e.sessions.GetOrCreateActive(exitWSKey)
	s.SetAgentSessionID("a1", "test")
	sid := s.ID
	end := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: e.name, TaskID: 7})
	if _, err := e.ParkTeamWorkspaceWhy(exitWSKey, "", time.Time{}, "workspace park", false); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatalf("resume into its own running turn = %v", err)
	}
	end()
	e.releaseReturnedWorkspace(exitWSKey)
	if _, ok := e.WorkspaceParent("ws1"); !ok {
		t.Fatal("ws1 given back although its task was resumed into it")
	}
	if cur := e.sessions.GetOrCreateActive(exitWSKey); cur.ID != sid {
		t.Fatal("session reset although the task was resumed into it")
	}
	if task, _, _ := e.TeamTask(7); !teamTaskInWork(task.State) {
		t.Fatalf("task state = %q, want in work", task.State)
	}
}

func TestWorkspaceClaimRejectsSameTaskRunningElsewhereAndPoolExposesRunningTask(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatal(err)
	}
	end := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: e.name, TaskID: 7})
	freed, err := e.ParkTeamWorkspaceWhy(exitWSKey, "", time.Time{}, "workspace park", false)
	if err != nil || freed {
		t.Fatalf("park under running turn = %v, %v; want paused, not freed", freed, err)
	}

	g := newWorkspaceGuild()
	pe := newWorkspaceLead(t, g, t.TempDir())
	pe.teamWS = newTeamWorkspaces()
	pe.sessions.GetOrCreateActive("discord:100")
	endPool := beginTeamTurn(teamTurnFact{Chat: "discord:201", Session: "discord:201", Engine: "doo", TaskID: 7})
	pool, err := pe.TeamWorkspacePool("discord:100")
	endPool()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]TeamWorkspace{}
	for _, w := range pool {
		byID[w.ID] = w
	}
	if got := byID["201"]; got.Open != 1 || got.RunningTask != 7 {
		t.Fatalf("ws 201 pool entry = %+v, want Open=1 RunningTask=7", got)
	}
	if got := byID["202"]; got.Open != 0 || got.RunningTask != 0 {
		t.Fatalf("ws 202 pool entry = %+v, want idle with RunningTask=0", got)
	}

	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws2", "工作区2", "", "t", 7); !errors.Is(err, ErrTeamWorkspaceOwned) {
		t.Fatalf("cross-workspace claim while task turn runs = %v, want ErrTeamWorkspaceOwned", err)
	}

	end()
	e.releaseReturnedWorkspace(exitWSKey)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws2", "工作区2", "", "t", 7); err != nil {
		t.Fatalf("claim after turn ended = %v", err)
	}
}

func TestWorkspaceReassignStopClearsFreeAtTurnEndAndAllowsNewClaim(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatal(err)
	}
	e.sessions.GetOrCreateActive(exitWSKey).SetAgentSessionID("a1", "test")
	end := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: e.name, TaskID: 7})
	defer end()

	freed, err := e.ParkTeamWorkspaceWhy(exitWSKey, "", time.Time{}, "ask in turn", false)
	if err != nil || freed {
		t.Fatalf("in-turn park = %v, %v; want paused without freeing", freed, err)
	}
	if _, err := e.ParkTeamWorkspaceWhy(exitWSKey, "discord:chatA", time.Time{}, "no-stop retry", false); !errors.Is(err, ErrTeamWorkspaceNotOwned) {
		t.Fatalf("park without stop after in-turn park = %v, want ErrTeamWorkspaceNotOwned", err)
	}
	if _, err := e.ParkTeamWorkspaceWhy(exitWSKey, "discord:chatB", time.Time{}, "wrong chat", true); !errors.Is(err, ErrTeamWorkspaceNotOwned) {
		t.Fatalf("park by another chat = %v, want ErrTeamWorkspaceNotOwned", err)
	}

	freed, err = e.ParkTeamWorkspaceWhy(exitWSKey, "discord:chatA", time.Time{}, "reassign", true)
	if err != nil || !freed {
		t.Fatalf("stop-park on FreeAtTurnEnd workspace = %v, %v; want freed=true", freed, err)
	}
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("ws1 still owned after stop-park")
	}
	if teamTurnRunning(exitWSKey) {
		t.Fatal("turn still marked running after stop-park")
	}
	if got := e.sessions.GetOrCreateActive(exitWSKey).GetAgentSessionID(); got != "" {
		t.Fatalf("session = %q after stop-park, want reset", got)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws2", "工作区2", "", "t", 7); err != nil {
		t.Fatalf("claim on new workspace after stop-park = %v", err)
	}
}

func TestWorkspaceParkResetsPeerRelaySessions(t *testing.T) {
	lead, _, _ := exitFixture(t, nil)
	lead.SetTeam(t.TempDir(), "lead", true)

	peerAgent := &relayMemoryAgent{}
	peer := NewEngine("peer", peerAgent, nil, "", LangEnglish)
	t.Cleanup(peer.cancel)

	rm := NewRelayManager("")
	rm.RegisterEngine("lead", lead)
	rm.RegisterEngine("peer", peer)
	lead.SetRelayManager(rm)
	peer.SetRelayManager(rm)

	if err := lead.ClaimTeamWorkspace("discord:chatA", "ws1", "工作区1"); err != nil {
		t.Fatal(err)
	}

	// Same-task consecutive relays in the same workspace reuse the active relay session.
	if _, err := peer.HandleRelay(context.Background(), "lead", "discord:ws1", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := peer.HandleRelay(context.Background(), "lead", "discord:ws1", "second"); err != nil {
		t.Fatal(err)
	}
	if _, r0 := peerAgent.turn(0); r0 != "" {
		t.Fatalf("first relay resume = %q, want empty", r0)
	}
	if _, r1 := peerAgent.turn(1); r1 != "relay-ctx-1" {
		t.Fatalf("second relay resume = %q, want %q", r1, "relay-ctx-1")
	}

	const (
		directKey   = "discord:ws1"
		relayKey    = "relay:lead:discord:ws1"
		otherCaller = "relay:other:discord:ws1"
		taskRelay   = "relay:lead:discord:ws1:task:t1:r1"
		otherWS     = "relay:lead:discord:ws2"
		parentChat  = "relay:lead:discord:chatA"
		prefixTrap  = "relay:lead:discord:ws10"
		nextOrder   = "relay:next:order-1:1"
	)

	relayOld := peer.sessions.GetOrCreateActive(relayKey)
	relayOld.AddHistory("user", "old task context")
	relayOld.SetHandoffFrom("old-transcript", "compact")
	relayOld.mu.Lock()
	relayOld.TurnCtx = &TurnCtxSent{Once: map[string]string{"k": "v"}}
	relayOld.mu.Unlock()

	seed := func(key, agentID string) string {
		s := peer.sessions.GetOrCreateActive(key)
		s.SetAgentSessionID(agentID, "test")
		s.AddHistory("user", "ctx-"+key)
		return s.ID
	}
	oldIDs := map[string]string{
		directKey:   seed(directKey, "agent-direct"),
		relayKey:    relayOld.ID,
		otherCaller: seed(otherCaller, "agent-other"),
		taskRelay:   seed(taskRelay, "agent-task"),
		otherWS:     seed(otherWS, "agent-ws2"),
		parentChat:  seed(parentChat, "agent-parent"),
		prefixTrap:  seed(prefixTrap, "agent-ws10"),
		nextOrder:   seed(nextOrder, "agent-next"),
	}

	freed, err := lead.ParkTeamWorkspace("discord:ws1")
	if err != nil || !freed {
		t.Fatalf("park = %v, %v; want freed", freed, err)
	}

	for _, key := range []string{directKey, relayKey, otherCaller, taskRelay} {
		cur := peer.sessions.GetOrCreateActive(key)
		if cur.ID == oldIDs[key] || cur.GetAgentSessionID() != "" || len(cur.GetHistory(0)) != 0 {
			t.Fatalf("%s not reset: id=%s (old=%s) agent=%q history=%d",
				key, cur.ID, oldIDs[key], cur.GetAgentSessionID(), len(cur.GetHistory(0)))
		}
		if from, _ := cur.TakeHandoffFrom(); from != "" {
			t.Fatalf("%s inherited handoff %q", key, from)
		}
		cur.mu.Lock()
		turnCtx := cur.TurnCtx
		cur.mu.Unlock()
		if turnCtx != nil {
			t.Fatalf("%s kept TurnCtx %+v", key, turnCtx)
		}
	}

	for key, wantAgent := range map[string]string{
		otherWS:    "agent-ws2",
		parentChat: "agent-parent",
		prefixTrap: "agent-ws10",
		nextOrder:  "agent-next",
	} {
		cur := peer.sessions.GetOrCreateActive(key)
		if cur.ID != oldIDs[key] || cur.GetAgentSessionID() != wantAgent {
			t.Fatalf("%s unexpectedly changed: id=%s (old=%s) agent=%q (want=%q)",
				key, cur.ID, oldIDs[key], cur.GetAgentSessionID(), wantAgent)
		}
	}

	// Re-running reset does not churn already-clean relay sessions.
	cleanIDs := map[string]string{
		relayKey:    peer.sessions.GetOrCreateActive(relayKey).ID,
		otherCaller: peer.sessions.GetOrCreateActive(otherCaller).ID,
		taskRelay:   peer.sessions.GetOrCreateActive(taskRelay).ID,
	}
	if n := peer.ResetTeamWorkspaceSessions("discord:ws1"); n != 1 {
		t.Fatalf("second reset count = %d, want 1 (direct session only)", n)
	}
	for key, wantID := range cleanIDs {
		if got := peer.sessions.GetOrCreateActive(key).ID; got != wantID {
			t.Fatalf("clean relay session %s rotated on second reset: %s -> %s", key, wantID, got)
		}
	}

	// A new task claiming the same workspace gets a fresh relay session on the peer.
	if err := lead.ClaimTeamWorkspace("discord:chatB", "ws1", "工作区1"); err != nil {
		t.Fatalf("claim by chatB = %v", err)
	}
	if _, err := peer.HandleRelay(context.Background(), "lead", "discord:ws1", "new task"); err != nil {
		t.Fatal(err)
	}
	if _, r2 := peerAgent.turn(2); r2 != "" {
		t.Fatalf("new task relay resume = %q, want empty", r2)
	}
}

func TestWorkspaceDeferredParkResetsPeerRelaySessionsAtTurnEnd(t *testing.T) {
	lead, _, _ := exitFixture(t, nil)
	lead.SetTeam(t.TempDir(), "lead", true)

	peer := NewEngine("peer", &relayMemoryAgent{}, nil, "", LangEnglish)
	t.Cleanup(peer.cancel)

	rm := NewRelayManager("")
	rm.RegisterEngine("lead", lead)
	rm.RegisterEngine("peer", peer)
	lead.SetRelayManager(rm)
	peer.SetRelayManager(rm)

	if err := lead.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "t", 7); err != nil {
		t.Fatal(err)
	}
	relayKey := "relay:lead:discord:ws1"
	s := peer.sessions.GetOrCreateActive(relayKey)
	s.SetAgentSessionID("agent-relay-old", "test")
	oldID := s.ID

	end := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: lead.name, TaskID: 7})
	freed, err := lead.ParkTeamWorkspaceWhy(exitWSKey, "", time.Time{}, "ask in turn", false)
	if err != nil || freed {
		t.Fatalf("deferred park = %v, %v; want paused without freeing", freed, err)
	}
	if cur := peer.sessions.GetOrCreateActive(relayKey); cur.ID != oldID || cur.GetAgentSessionID() != "agent-relay-old" {
		t.Fatal("peer relay session reset while workspace turn was still running")
	}

	end()
	lead.releaseReturnedWorkspace(exitWSKey)
	if cur := peer.sessions.GetOrCreateActive(relayKey); cur.ID == oldID || cur.GetAgentSessionID() != "" {
		t.Fatalf("peer relay session not reset after deferred release: id=%s (old=%s) agent=%q",
			cur.ID, oldID, cur.GetAgentSessionID())
	}
}

func TestWorkspaceResetRelaySessionQQGroup(t *testing.T) {
	e := NewEngine("peer", &relayMemoryAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)

	keys := []string{
		"relay:lead:qq:g:12345",
		"relay:lead:qq:12345:67890",
		"relay:lead:qq:g:12345:task:t1",
		"relay:lead:qq:g:99999",
	}
	oldIDs := make(map[string]string, len(keys))
	for _, k := range keys {
		s := e.sessions.GetOrCreateActive(k)
		s.SetAgentSessionID("agent-"+k, "test")
		oldIDs[k] = s.ID
	}

	if n := e.ResetTeamWorkspaceSessions("qq:g:12345"); n != 3 {
		t.Fatalf("reset count = %d, want 3", n)
	}
	for _, k := range keys[:3] {
		if cur := e.sessions.GetOrCreateActive(k); cur.ID == oldIDs[k] || cur.GetAgentSessionID() != "" {
			t.Fatalf("%s not reset: id=%s (old=%s) agent=%q", k, cur.ID, oldIDs[k], cur.GetAgentSessionID())
		}
	}
	if cur := e.sessions.GetOrCreateActive(keys[3]); cur.ID != oldIDs[keys[3]] || cur.GetAgentSessionID() != "agent-"+keys[3] {
		t.Fatalf("unrelated QQ group relay session modified: %s", keys[3])
	}
}
