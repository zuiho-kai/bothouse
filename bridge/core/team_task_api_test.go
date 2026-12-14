package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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
