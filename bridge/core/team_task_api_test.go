package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #699 D: board.py's done / reject / wait move the task's state through the bridge; a task the
// bridge never saw is left alone (known=false), a pause of a task still in its workspace is the
// park's (409).
func TestTeamTaskTransitionAPI(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	e.ensureTeamWS()
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#5", 5); err != nil {
		t.Fatal(err)
	}
	exitBoardItemChat(t, e, 5, "任务", "discord:chatA")
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	call := func(body string) (int, TeamTaskTransitionResult) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		var r TeamTaskTransitionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, r
	}
	if code, r := call(`{"id":99,"to":"closed"}`); code != http.StatusOK || r.Known {
		t.Fatalf("unknown task = %d %+v, want 200 known=false", code, r)
	}
	if code, _ := call(`{"id":5,"to":"paused"}`); code != http.StatusConflict {
		t.Fatalf("pause of a task in its workspace = %d, want 409 (the park pauses it)", code)
	}
	if code, r := call(`{"id":5,"to":"closed","why":"done"}`); code != http.StatusOK || r.State != string(TeamTaskClosed) {
		t.Fatalf("done = %d %+v", code, r)
	}
	if code, r := call(`{"id":5,"to":"closed"}`); code != http.StatusOK || r.State != string(TeamTaskClosed) {
		t.Fatalf("repeated done = %d %+v, want 200 unchanged", code, r)
	}
	if code, _ := call(`{"id":5,"to":"dispatched"}`); code != http.StatusBadRequest {
		t.Fatalf("dispatched through the board = %d, want 400 (a claim dispatches)", code)
	}
	if code, _ := call(`{"id":5,"to":"paused","reopen":true}`); code != http.StatusForbidden {
		t.Fatalf("reopen without project = %d, want 403", code)
	}
	if code, _ := call(`{"id":5,"to":"paused","reopen":true,"project":"orange","session_key":"discord:other"}`); code != http.StatusConflict {
		t.Fatalf("reopen from another chat = %d, want 409", code)
	}
	if code, result := call(`{"id":5,"to":"paused","reopen":true,"project":"orange","session_key":"discord:chatA"}`); code != http.StatusOK || result.State != string(TeamTaskPaused) {
		t.Fatalf("authorized reopen = %d %+v, want paused", code, result)
	}
}

func TestTeamTaskTransitionAPIReturnIdentity(t *testing.T) {
	for _, target := range []TeamTaskState{TeamTaskReturned, TeamTaskFailed} {
		t.Run(string(target), func(t *testing.T) {
			e, _, _ := exitFixture(t, nil)
			e.SetTeam(t.TempDir(), "橘", true)
			e.ensureTeamWS()
			exitBoardItemChat(t, e, 5, "任务", "discord:chatA")
			exitBoardItemChat(t, e, 99, "旧卡", "discord:chatA")
			if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#5", 5); err != nil {
				t.Fatal(err)
			}
			oldHandoff := teamHandoffID(handoffsOf(e, "discord:ws1")[0])
			if _, err := e.ParkTeamWorkspace("discord:ws1"); err != nil {
				t.Fatal(err)
			}
			if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#5", 5); err != nil {
				t.Fatal(err)
			}
			rows := handoffsOf(e, "discord:ws1")
			handoff := teamHandoffID(rows[len(rows)-1])
			before, _, _ := e.TeamTask(5)
			server := &APIServer{engines: map[string]*Engine{e.name: e}}
			for _, scenario := range []struct {
				name, project, session, claim string
				id, wantCode                  int
			}{
				{"missing_project", "", "discord:ws1", handoff, 5, http.StatusForbidden},
				{"missing_session", e.name, "", handoff, 5, http.StatusConflict},
				{"missing_handoff", e.name, "discord:ws1", "", 5, http.StatusConflict},
				{"previous_claim", e.name, "discord:ws1", oldHandoff, 5, http.StatusConflict},
				{"other_workspace", e.name, "discord:ws2", handoff, 5, http.StatusConflict},
				{"old_board_only_task", e.name, "discord:ws1", handoff, 99, http.StatusConflict},
				{"current_claim", e.name, "discord:ws1", handoff, 5, http.StatusOK},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					body, err := json.Marshal(map[string]any{"id": scenario.id, "to": target, "project": scenario.project, "session_key": scenario.session, "handoff": scenario.claim})
					if err != nil {
						t.Fatal(err)
					}
					recorder := httptest.NewRecorder()
					server.handleTeamTaskTransition(recorder, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(string(body))))
					if recorder.Code != scenario.wantCode {
						t.Fatalf("HTTP %d: %s, want %d", recorder.Code, recorder.Body.String(), scenario.wantCode)
					}
					after, _, err := e.TeamTask(5)
					if err != nil || (scenario.wantCode != http.StatusOK && after != before) || (scenario.wantCode == http.StatusOK && after.State != target) {
						t.Fatalf("task before=%+v after=%+v err=%v", before, after, err)
					}
					if task, known, err := e.TeamTask(99); err != nil || known {
						t.Fatalf("old board-only task gained state: %+v known=%t err=%v", task, known, err)
					}
				})
			}
		})
	}
}

func TestTeamWorkspaceClaimAPIBoardOwnership(t *testing.T) {
	for _, scenario := range []struct {
		name, session string
		closed        bool
		wantCode      int
	}{
		{"current_chat", "discord:chatA", false, http.StatusOK},
		{"other_chat", "discord:chatB", false, http.StatusConflict},
		{"completed_task", "discord:chatA", true, http.StatusConflict},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			e, _, _ := exitFixture(t, nil)
			e.SetTeam(t.TempDir(), "橘", true)
			e.ensureTeamWS()
			writeReleaseBoard(t, e, map[string]any{"id": 5, "what": "任务", "who": "橘", "at": time.Now().Format(time.RFC3339), "chat": "discord:chatA"})
			if scenario.closed {
				if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#5", 5); err != nil {
					t.Fatal(err)
				}
				teamWorkspaceStore.mu.Lock()
				_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: 5, To: TeamTaskClosed, By: "board"}, time.Now())
				teamWorkspaceStore.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			before, knownBefore, err := e.TeamTask(5)
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{"project": e.name, "session_key": scenario.session, "workspace_id": "ws2", "name": "工作区2", "board": 5})
			if err != nil {
				t.Fatal(err)
			}
			server := &APIServer{engines: map[string]*Engine{e.name: e}}
			recorder := httptest.NewRecorder()
			server.handleTeamWorkspaceClaim(recorder, httptest.NewRequest(http.MethodPost, "/team/workspace/claim", strings.NewReader(string(body))))
			if recorder.Code != scenario.wantCode {
				t.Fatalf("HTTP %d: %s, want %d", recorder.Code, recorder.Body.String(), scenario.wantCode)
			}
			after, knownAfter, err := e.TeamTask(5)
			if err != nil || (scenario.wantCode != http.StatusOK && (after != before || knownAfter != knownBefore)) || (scenario.wantCode == http.StatusOK && (!knownAfter || after.State != TeamTaskDispatched || after.WS != "discord:ws2")) {
				t.Fatalf("claim before=%+v after=%+v known=%t err=%v", before, after, knownAfter, err)
			}
			if scenario.wantCode != http.StatusOK && len(handoffsOf(e, "discord:ws2")) != 0 {
				t.Fatal("refused claim created a handoff")
			}
		})
	}
}

func TestTeamTaskTransitionAPIArchive(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "lead", true)
	e.ensureTeamWS()
	writeBoardRows(t, e.team.dir, team.TaskBoardFile,
		map[string]any{
			"id": 7, "what": "protected goal", "chat": "discord:chatA", "sk": "discord:chatA",
			"goal": true, "closure_original": "original requirement",
		},
		map[string]any{
			"id": 8, "what": "cross-channel goal", "chat": "discord:chatA", "sk": "discord:chatA",
			"goal": true, "closure_original": "cross requirement",
		},
		map[string]any{
			"id": 9, "what": "isolated goal", "chat": "discord:isoA", "sk": "discord:isoA",
			"goal": true, "closure_original": "isolated requirement",
		},
	)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#7", 7); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws2", "工作区2", "", "#8", 8); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:isoA", "ws3", "工作区3", "", "#9", 9); err != nil {
		t.Fatal(err)
	}
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	call := func(body string) (int, string, TeamTaskTransitionResult) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		var r TeamTaskTransitionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, strings.TrimSpace(rec.Body.String()), r
	}

	// Missing or unknown project is rejected with 403.
	if code, body, _ := call(`{"id":7,"to":"closed","why":"obsolete","archive":true,"session_key":"discord:chatA"}`); code != http.StatusForbidden {
		t.Fatalf("archive without project = %d %q, want 403", code, body)
	}
	if code, body, _ := call(`{"id":7,"to":"closed","why":"obsolete","archive":true,"project":"unknown","session_key":"discord:chatA"}`); code != http.StatusForbidden {
		t.Fatalf("archive with unknown project = %d %q, want 403", code, body)
	}
	// Missing, blank, or bare-prefix session_key is rejected with 409 even with cross_channel_why.
	for _, badSession := range []string{
		`{"id":7,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","cross_channel_why":"bypass"}`,
		`{"id":7,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"   ","cross_channel_why":"bypass"}`,
		`{"id":7,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:","cross_channel_why":"bypass"}`,
	} {
		if code, body, _ := call(badSession); code != http.StatusConflict || !strings.Contains(body, "session_key is required for archive") {
			t.Fatalf("archive with invalid session_key (%s) = %d %q, want 409 session_key is required for archive", badSession, code, body)
		}
		if task, known, err := e.TeamTask(7); err != nil || !known || task.State != TeamTaskDispatched {
			t.Fatalf("invalid session_key mutated task = %+v known=%t err=%v", task, known, err)
		}
	}
	// Active workspace cannot self-archive its own in-work task (even with cross_channel_why).
	if code, body, _ := call(`{"id":7,"to":"closed","why":"give up","archive":true,"project":"` + e.name + `","session_key":"discord:ws1"}`); code != http.StatusConflict {
		t.Fatalf("active workspace self-archive = %d %q, want 409", code, body)
	}
	if code, body, _ := call(`{"id":7,"to":"closed","why":"give up","archive":true,"project":"` + e.name + `","session_key":"discord:ws1","cross_channel_why":"bypass"}`); code != http.StatusConflict {
		t.Fatalf("active workspace self-archive with cross_channel_why = %d %q, want 409", code, body)
	}
	// Another chat without explicit cross_channel_why is rejected with 409.
	if code, body, _ := call(`{"id":7,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatB"}`); code != http.StatusConflict {
		t.Fatalf("cross-channel archive without reason = %d %q, want 409", code, body)
	}
	// Channel isolation blocks archive even with cross_channel_why.
	e.channelIsolationConfigured.Store(true)
	e.channelIsolationEnabled.Store(true)
	if err := os.WriteFile(filepath.Join(e.dataDir, "channel_isolation.json"), []byte(`{"channels":{"discord:isoA":{"deny_bots":["`+e.name+`"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, body, _ := call(`{"id":9,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatB","cross_channel_why":"cleanup"}`); code != http.StatusForbidden {
		t.Fatalf("isolated channel archive = %d %q, want 403", code, body)
	}

	// Normal close on a protected goal without closure receipt remains blocked.
	if code, body, _ := call(`{"id":7,"to":"closed","why":"done","project":"` + e.name + `","session_key":"discord:chatA"}`); code != http.StatusConflict || !strings.Contains(body, "终验") {
		t.Fatalf("normal close without closure = %d %q, want 409", code, body)
	}
	// Archive requires to=closed, non-empty why, and cannot combine with reopen.
	for _, bad := range []string{
		`{"id":7,"to":"paused","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatA"}`,
		`{"id":7,"to":"closed","why":"obsolete","archive":true,"reopen":true,"project":"` + e.name + `","session_key":"discord:chatA"}`,
		`{"id":7,"to":"closed","why":"   ","archive":true,"project":"` + e.name + `","session_key":"discord:chatA"}`,
		`{"id":7,"to":"closed","archive":true,"project":"` + e.name + `","session_key":"discord:chatA"}`,
	} {
		if code, body, _ := call(bad); code != http.StatusBadRequest {
			t.Fatalf("bad archive request %s = %d %q, want 400", bad, code, body)
		}
	}
	// Authorized caller in owning chat closes the protected goal and records the reason.
	if code, body, r := call(`{"id":7,"to":"closed","why":"superseded by #8","archive":true,"project":"` + e.name + `","session_key":"discord:chatA"}`); code != http.StatusOK || r.State != string(TeamTaskClosed) {
		t.Fatalf("audited archive = %d %q %+v, want 200 closed", code, body, r)
	}
	task, known, err := e.TeamTask(7)
	if err != nil || !known || task.State != TeamTaskClosed || task.Why != "superseded by #8" {
		t.Fatalf("task state = %+v known=%t err=%v", task, known, err)
	}
	// Authorized cross-channel archive on a non-isolated chat succeeds.
	if code, body, r := call(`{"id":8,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatB","cross_channel_why":"operator cleanup"}`); code != http.StatusOK || r.State != string(TeamTaskClosed) {
		t.Fatalf("authorized cross-channel archive = %d %q %+v, want 200 closed", code, body, r)
	}
}

func TestTeamTaskTransitionAPIArchiveBoardOnlyCanResume(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "lead", true)
	e.ensureTeamWS()
	writeBoardRows(t, e.team.dir, team.TaskBoardFile,
		map[string]any{
			"id": 15, "what": "board-only protected goal", "chat": "discord:chatA", "sk": "discord:chatA",
			"dispatcher": e.name, "goal": true, "closure_original": "original requirement",
		},
	)
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	call := func(body string) (int, string, TeamTaskTransitionResult) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		var r TeamTaskTransitionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, strings.TrimSpace(rec.Body.String()), r
	}

	// Archiving an unknown ID not present on any board file does not fabricate state.
	if code, body, r := call(`{"id":999,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatA"}`); code != http.StatusOK || r.Known {
		t.Fatalf("archive nonexistent id = %d %q %+v, want 200 known=false", code, body, r)
	}
	if task, known, err := e.TeamTask(999); err != nil || known {
		t.Fatalf("nonexistent id gained bridge state: %+v known=%t err=%v", task, known, err)
	}

	// Cross-channel archive of a board-only item creates a closed bridge record bound to its owning chat.
	if code, body, r := call(`{"id":15,"to":"closed","why":"superseded","archive":true,"project":"` + e.name + `","session_key":"discord:chatB","cross_channel_why":"cleanup"}`); code != http.StatusOK || !r.Known || r.State != string(TeamTaskClosed) {
		t.Fatalf("board-only archive = %d %q %+v, want 200 known=true closed", code, body, r)
	}
	task, known, err := e.TeamTask(15)
	if err != nil || !known || task.State != TeamTaskClosed || task.Chat != "discord:chatA" || task.Why != "superseded" {
		t.Fatalf("board-only archived task = %+v known=%t err=%v", task, known, err)
	}

	// Simulate board.py moving the row to board-done.jsonl.
	writeBoardRows(t, e.team.dir, team.TaskBoardFile)
	writeBoardRows(t, e.team.dir, team.TaskBoardDoneFile,
		map[string]any{
			"id": 15, "what": "board-only protected goal", "chat": "discord:chatA", "sk": "discord:chatA",
			"dispatcher": e.name, "goal": true, "archived": true, "archive_why": "superseded", "done_at": "12-01 10:00",
		},
	)

	// Resume from another chat is denied, while resume from the owning chat is allowed and reopens cleanly.
	otherCheck := (workspaceStateChecker{e}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
		Board: 15, Action: "resume", Project: e.name, SessionKey: "discord:chatB",
	})
	if otherCheck.Allowed {
		t.Fatalf("other chat unexpectedly allowed to resume: %+v", otherCheck)
	}
	ownCheck := (workspaceStateChecker{e}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
		Board: 15, Action: "resume", Project: e.name, SessionKey: "discord:chatA",
	})
	if !ownCheck.Allowed || ownCheck.State != string(TeamTaskClosed) {
		t.Fatalf("owning chat resume check = %+v, want allowed closed", ownCheck)
	}
	if code, body, r := call(`{"id":15,"to":"paused","reopen":true,"project":"` + e.name + `","session_key":"discord:chatA"}`); code != http.StatusOK || !r.Known || r.State != string(TeamTaskPaused) {
		t.Fatalf("reopen board-only archived task = %d %q %+v, want 200 paused", code, body, r)
	}
}

func TestTeamTaskTransitionAPIArchiveRejectsUnownedBoardItem(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "lead", true)
	e.ensureTeamWS()
	writeBoardRows(t, e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 16, "what": "unowned row", "dispatcher": e.name},
		map[string]any{"id": 17, "what": "bare prefix row", "chat": "discord:", "sk": "   ", "dispatcher": e.name},
		map[string]any{"id": 18, "what": "sk-only row", "sk": "discord:chatB", "dispatcher": e.name},
	)
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	call := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	for _, id := range []int{16, 17, 18} {
		req := `{"id":` + strconv.Itoa(id) + `,"to":"closed","why":"obsolete","archive":true,"project":"` + e.name + `","session_key":"discord:chatB","cross_channel_why":"cleanup"}`
		code, body := call(req)
		if code != http.StatusConflict || !strings.Contains(body, "task owner chat is required for archive") {
			t.Fatalf("archive unowned id=%d = %d %q, want 409 missing owner", id, code, body)
		}
		if task, known, err := e.TeamTask(id); err != nil || known {
			t.Fatalf("unowned id=%d persisted caller as owner: %+v known=%t err=%v", id, task, known, err)
		}
		chk := (workspaceStateChecker{e}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
			Board: id, Action: "resume", Project: e.name, SessionKey: "discord:chatB",
		})
		if chk.Allowed {
			t.Fatalf("caller unexpectedly allowed to resume unowned id=%d: %+v", id, chk)
		}
	}
}

func TestArchivedBoardItemExcludedFromCompletionHelpers(t *testing.T) {
	dir := t.TempDir()
	writeBoardRows(t, dir, team.TaskBoardDoneFile,
		map[string]any{"id": 10, "chat": "room:main", "done_at": "01-01 12:00", "review_accepted_at": "yes"},
		map[string]any{"id": 11, "chat": "room:main", "done_at": "01-01 12:05", "archived": true, "archive_why": "obsolete"},
		map[string]any{"id": 12, "chat": "room:main", "done_at": "01-01 12:06", "review_accepted_at": "yes", "archived": true, "archive_why": "void"},
	)
	closed := closedBoardIDs(dir)
	if !closed[10] || closed[11] || closed[12] {
		t.Fatalf("closedBoardIDs = %v, want only 10", closed)
	}
	root := teamTaskBoardItem{ID: 20, Chat: "room:main", Goal: true, WholeTask: true, GoalSteps: []int{10, 12}, DependsOn: []int{10, 12}}
	if _, ready := wholeSteps(dir, &root); ready {
		t.Fatal("wholeSteps treated an archived step as completed")
	}
}

func TestTeamTaskTransitionAPIReopenAllowsExecutor(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "exec", false)
	e.ensureTeamWS()
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "#22", 22); err != nil {
		t.Fatal(err)
	}
	writeBoardRows(t, e.team.dir, team.TaskBoardDoneFile,
		map[string]any{
			"id": 22, "what": "executor-owned closed task", "chat": "discord:chatA", "sk": "discord:chatA",
			"dispatcher": "other-lead", "executor": e.name, "done_at": "01-01 12:00",
		},
	)
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	call := func(body string) (int, string, TeamTaskTransitionResult) {
		rec := httptest.NewRecorder()
		s.handleTeamTaskTransition(rec, httptest.NewRequest(http.MethodPost, "/team/task/transition", strings.NewReader(body)))
		var r TeamTaskTransitionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, strings.TrimSpace(rec.Body.String()), r
	}
	if code, body, r := call(`{"id":22,"to":"closed","why":"done"}`); code != http.StatusOK || r.State != string(TeamTaskClosed) {
		t.Fatalf("close setup = %d %q %+v, want 200 closed", code, body, r)
	}

	// Cross-chat reopen by executor is still rejected.
	if code, body, _ := call(`{"id":22,"to":"paused","reopen":true,"project":"` + e.name + `","session_key":"discord:chatB"}`); code != http.StatusConflict {
		t.Fatalf("cross-chat executor reopen = %d %q, want 409", code, body)
	}
	// Owning-chat reopen by executor succeeds and moves task to paused.
	if code, body, r := call(`{"id":22,"to":"paused","reopen":true,"project":"` + e.name + `","session_key":"discord:chatA"}`); code != http.StatusOK || !r.Known || r.State != string(TeamTaskPaused) {
		t.Fatalf("owning-chat executor reopen = %d %q %+v, want 200 paused", code, body, r)
	}
}
