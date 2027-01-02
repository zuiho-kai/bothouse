package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func workspaceCheckFixture2986(t *testing.T, state teamWorkspaceState, active, done []map[string]any) *Engine {
	t.Helper()
	engine := newWorkspaceLead(t, newWorkspaceGuild(), t.TempDir())
	writeReleaseBoard(t, engine, active...)
	var archived bytes.Buffer
	encoder := json.NewEncoder(&archived)
	for _, row := range done {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	donePath := filepath.Join(engine.team.dir, team.TaskBoardDoneFile)
	if err := os.WriteFile(donePath, archived.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Version = teamWorkspaceStateVersion
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	statePath := teamWorkspacePath(engine.dataDir)
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	forgetWorkspaceCache(engine.dataDir)
	before := make(map[string][]byte)
	for _, path := range []string{filepath.Join(engine.team.dir, team.TaskBoardFile), donePath, statePath} {
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = contents
	}
	t.Cleanup(func() {
		for path, contents := range before {
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(contents, after) {
				t.Errorf("read-only workspace check changed %s: err=%v", path, err)
			}
		}
		if _, err := os.Stat(filepath.Join(engine.dataDir, teamTaskLogFile)); !os.IsNotExist(err) {
			t.Errorf("read-only workspace check created task events: %v", err)
		}
		forgetWorkspaceCache(engine.dataDir)
	})
	return engine
}

func TestTeamWorkspaceCheckClosedOldSession2986(t *testing.T) {
	claimed := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	handoff := TeamHandoff{Board: 2986, Chat: "discord:200", Owner: "lead", At: claimed, Closed: claimed.Add(time.Hour)}
	for _, archived := range []bool{false, true} {
		for _, entry := range []struct {
			name, action, session, handoff string
		}{
			{"old_workspace_take", "take", "discord:201:user", teamHandoffID(handoff)},
			{"owner_chat_take", "take", "discord:200:user", ""},
			{"old_workspace_return", "return", "discord:201:user", teamHandoffID(handoff)},
		} {
			name := "active/"
			if archived {
				name = "archived/"
			}
			t.Run(name+entry.name, func(t *testing.T) {
				row := map[string]any{"id": 2986, "chat": "discord:200", "what": "closed task", "who": "lead", "at": "12-13 10:00"}
				var active, done []map[string]any
				if archived {
					done = []map[string]any{row}
				} else {
					active = []map[string]any{row}
				}
				engine := workspaceCheckFixture2986(t, teamWorkspaceState{
					Tasks:    map[int]TeamTask{2986: {ID: 2986, State: TeamTaskClosed, Chat: handoff.Chat, SessionWS: "discord:201", Since: handoff.Closed}},
					Handoffs: map[string][]TeamHandoff{"discord:201": {handoff}},
				}, active, done)
				result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: 2986, Action: entry.action, Project: engine.name, SessionKey: entry.session, Handoff: entry.handoff})
				if result.Allowed || result.State != "closed" || result.Task == nil || result.Task.ID != 2986 {
					t.Fatalf("closed old session check = %+v", result)
				}
				if result.Board == nil || result.Board["active"] != !archived {
					t.Fatalf("wrong board source: %+v", result.Board)
				}
			})
		}
	}
}

func TestTeamWorkspaceCheckReturnRound2986(t *testing.T) {
	claimed := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	old := TeamHandoff{Board: 2986, Chat: "discord:200", Owner: "lead", At: claimed, Closed: claimed.Add(time.Minute)}
	current := TeamHandoff{Board: 2986, Chat: old.Chat, Owner: old.Owner, At: claimed.Add(time.Hour)}
	for _, entry := range []struct {
		name, session, handoff string
		allowed                bool
	}{
		{"current_round", "discord:201:user", teamHandoffID(current), true},
		{"previous_round_same_card", "discord:201:user", teamHandoffID(old), false},
		{"missing_handoff", "discord:201:user", "", false},
		{"another_workspace", "discord:205:user", teamHandoffID(current), false},
	} {
		t.Run(entry.name, func(t *testing.T) {
			engine := workspaceCheckFixture2986(t, teamWorkspaceState{
				Tasks:    map[int]TeamTask{2986: {ID: 2986, State: TeamTaskWorking, Chat: current.Chat, WS: "discord:201", Since: current.At.Add(time.Minute)}},
				Handoffs: map[string][]TeamHandoff{"discord:201": {old, current}},
			}, []map[string]any{{"id": 2986, "chat": current.Chat}}, nil)
			result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: 2986, Action: "return", Project: engine.name, SessionKey: entry.session, Handoff: entry.handoff})
			if result.Allowed != entry.allowed || result.State != "working" {
				t.Fatalf("return check = %+v, want allowed=%v", result, entry.allowed)
			}
			if result.Handoff == nil || teamHandoffID(*result.Handoff) != teamHandoffID(current) {
				t.Fatalf("latest round was not selected: %+v", result.Handoff)
			}
		})
	}
}

func TestTeamWorkspaceCheckReusedWorkspace2986(t *testing.T) {
	claimed := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	old := TeamHandoff{Board: 2985, Chat: "discord:100", Owner: "lead", At: claimed, Closed: claimed.Add(time.Minute)}
	current := TeamHandoff{Board: 2986, Chat: "discord:200", Owner: "lead", At: claimed.Add(time.Hour)}
	engine := workspaceCheckFixture2986(t, teamWorkspaceState{
		Tasks: map[int]TeamTask{
			2985: {ID: 2985, State: TeamTaskClosed, Chat: old.Chat, SessionWS: "discord:201", Since: old.Closed},
			2986: {ID: 2986, State: TeamTaskWorking, Chat: current.Chat, WS: "discord:201", Since: current.At},
		},
		Handoffs: map[string][]TeamHandoff{"discord:201": {old, current}},
	}, []map[string]any{{"id": 2986, "chat": current.Chat}}, []map[string]any{{"id": 2985, "chat": old.Chat}})
	for _, entry := range []struct {
		name, handoff, state string
		board                int
		allowed              bool
	}{
		{"old_card_old_handoff", teamHandoffID(old), "closed", 2985, false},
		{"new_card_old_handoff", teamHandoffID(old), "working", 2986, false},
		{"old_card_new_handoff", teamHandoffID(current), "closed", 2985, false},
		{"new_card_current_handoff", teamHandoffID(current), "working", 2986, true},
	} {
		t.Run(entry.name, func(t *testing.T) {
			result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: entry.board, Action: "return", Project: engine.name, SessionKey: "discord:201:user", Handoff: entry.handoff})
			if result.Allowed != entry.allowed || result.State != entry.state || result.Task == nil || result.Task.ID != entry.board || result.Handoff == nil || result.Handoff.Board != entry.board {
				t.Fatalf("workspace reuse crossed task identities: %+v", result)
			}
		})
	}
}

func TestTeamWorkspaceCheckExplicitResume2986(t *testing.T) {
	for _, entry := range []struct {
		name, session, dispatcher string
		lead, allowed             bool
	}{
		{"own_chat_lead", "discord:200:user", "", true, true},
		{"own_chat_dispatcher", "discord:200:user", "lead", false, true},
		{"own_chat_other_member", "discord:200:user", "other", false, false},
		{"other_chat_lead", "discord:100:user", "", true, false},
		{"workspace_lead", "discord:201:user", "", true, false},
		{"workspace_dispatcher", "discord:201:user", "lead", false, false},
	} {
		t.Run(entry.name, func(t *testing.T) {
			engine := workspaceCheckFixture2986(t, teamWorkspaceState{
				Tasks:    map[int]TeamTask{2986: {ID: 2986, State: TeamTaskClosed, Chat: "discord:200", SessionWS: "discord:201"}},
				Handoffs: map[string][]TeamHandoff{"discord:201": {{Board: 2986, Chat: "discord:200", Owner: "lead"}}},
			}, nil, []map[string]any{{"id": 2986, "chat": "discord:200", "dispatcher": entry.dispatcher}})
			engine.SetTeam(engine.team.dir, "橘", entry.lead)
			result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: 2986, Action: "resume", Project: engine.name, SessionKey: entry.session})
			if result.Allowed != entry.allowed || result.State != "closed" {
				t.Fatalf("explicit resume = %+v, want allowed=%v", result, entry.allowed)
			}
		})
	}
}

func TestTeamWorkspaceCheckMissingRecords2986(t *testing.T) {
	for _, entry := range []struct {
		name  string
		board bool
	}{
		{"missing_board_and_task", false},
		{"board_without_task_state", true},
	} {
		t.Run(entry.name, func(t *testing.T) {
			var active []map[string]any
			if entry.board {
				active = []map[string]any{{"id": 2986, "chat": "discord:200", "what": "task", "who": "lead", "at": "12-13 10:00"}}
			}
			old := TeamHandoff{Board: 2986, Chat: "discord:200", Owner: "lead", At: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
			engine := workspaceCheckFixture2986(t, teamWorkspaceState{Handoffs: map[string][]TeamHandoff{"discord:201": {old}}}, active, nil)
			for _, action := range []string{"resume", "return"} {
				session := "discord:200:user"
				if action == "return" {
					session = "discord:201:user"
				}
				result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: 2986, Action: action, Project: engine.name, SessionKey: session, Handoff: teamHandoffID(old)})
				if result.Allowed || result.State != "unknown" || result.Task != nil || result.Verdict["recorded"] != false {
					t.Fatalf("%s inferred state from old handoff: %+v", action, result)
				}
			}
			if prompt := (workspaceStateChecker{engine}).currentTaskStateBlock("discord:201:user"); !strings.Contains(prompt, "unknown") || !strings.Contains(prompt, "2986") {
				t.Fatalf("missing state is absent from prompt: %s", prompt)
			}
		})
	}
}

func TestTaskStateFollowupInFreshChat(t *testing.T) {
	engine := workspaceCheckFixture2986(t, teamWorkspaceState{Tasks: map[int]TeamTask{
		1: {ID: 1, State: TeamTaskWorking, Chat: "discord:200", WS: "discord:201"},
		2: {ID: 2, State: TeamTaskWorking, Chat: "discord:300", WS: "discord:301"},
		3: {ID: 3, State: TeamTaskPaused, Chat: "discord:200"},
		4: {ID: 4, State: TeamTaskWorking, Chat: "discord:200", WS: "discord:202"},
	}}, []map[string]any{
		{"id": 1, "chat": "discord:200", "what": "读书会邀请", "who": "主持人", "post": "card-link", "where": "private-path"},
		{"id": 2, "chat": "discord:300", "what": "其他频道"},
		{"id": 3, "chat": "discord:200", "what": "暂停事项"},
		{"id": 4, "chat": "discord:200", "what": "内部探针", "probe": true},
	}, nil)
	checker := workspaceStateChecker{engine}
	prompt := checker.currentTaskStateBlock("discord:200:user", "刚才那份邀请再加一句")
	for _, want := range []string{"读书会邀请", "主持人", "card-link", "th say --user", "只问进度", "改要求或叫停", "中断原轮"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("follow-up context lacks %q: %s", want, prompt)
		}
	}
	for _, forbidden := range []string{"其他频道", "暂停事项", "内部探针", "private-path"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("unexpected follow-up context %q", forbidden)
		}
	}
	if workspace := checker.currentTaskStateBlock("discord:201:user"); strings.Contains(workspace, "th say --user") {
		t.Errorf("workspace received chat instructions: %s", workspace)
	}
}

func TestTeamWorkspaceCheckMessageAndPrompt2986(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		name := "unrecorded"
		if recorded {
			name = "recorded"
		}
		t.Run(name, func(t *testing.T) {
			row := map[string]any{"id": 2986, "chat": "discord:200"}
			if recorded {
				row["review_result"] = "needs_regression"
				row["remaining"] = []string{"follow_up_2986"}
			}
			engine := workspaceCheckFixture2986(t, teamWorkspaceState{Tasks: map[int]TeamTask{2986: {ID: 2986, State: TeamTaskClosed, Chat: "discord:200"}}}, nil, []map[string]any{row})
			result := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: 2986, Action: "take", Project: engine.name, SessionKey: "discord:200:user"})
			if result.Allowed || result.Verdict["recorded"] != recorded {
				t.Fatalf("unexpected check verdict: %+v", result)
			}
			remaining, ok := result.Remaining.(map[string]any)
			if !ok || remaining["recorded"] != recorded {
				t.Fatalf("unexpected remaining items: %#v", result.Remaining)
			}
			prompt := (workspaceStateChecker{engine}).currentTaskStateBlock("discord:200:user")
			for name, text := range map[string]string{"message": result.Message, "prompt": prompt} {
				for _, want := range []string{"2986", "closed", "验收", "未完成项"} {
					if !strings.Contains(text, want) {
						t.Errorf("%s omits %q: %s", name, want, text)
					}
				}
				if recorded {
					for _, want := range []string{"needs_regression", "follow_up_2986"} {
						if !strings.Contains(text, want) {
							t.Errorf("%s omits recorded detail %q: %s", name, want, text)
						}
					}
				} else if !strings.Contains(text, "未记录") {
					t.Errorf("%s omits unrecorded marker: %s", name, text)
				}
			}
			server := &APIServer{engines: map[string]*Engine{engine.name: engine}}
			recorder := httptest.NewRecorder()
			server.handleTeamWorkspaceCheck(recorder, httptest.NewRequest(http.MethodPost, "/team/workspace/check", strings.NewReader(`{"board":2986,"action":"take","project":"lead","session_key":"discord:200:user"}`)))
			var response TeamWorkspaceCheckResult
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusOK || response.Allowed || response.State != "closed" || response.Message != result.Message {
				t.Fatalf("HTTP check lost authoritative state: status=%d body=%s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestCurrentTaskStateBlock_DeduplicatesFieldsAndSkipsUnreferencedBacklog(t *testing.T) {
	rows := []map[string]any{
		{"id": 2986, "chat": "discord:200", "review_result": "needs_regression", "remaining": []string{"follow_up_2986"}},
		{"id": 2987, "chat": "discord:200", "backlog": "later"},
	}
	engine := workspaceCheckFixture2986(t, teamWorkspaceState{Tasks: map[int]TeamTask{
		2986: {ID: 2986, State: TeamTaskClosed, Chat: "discord:200"},
		2987: {ID: 2987, State: TeamTaskWorking, Chat: "discord:200"},
	}}, rows, nil)

	prompt := (workspaceStateChecker{engine}).currentTaskStateBlock("discord:200:user")
	if strings.Contains(prompt, `"verdict":`) || strings.Contains(prompt, `"remaining":`) {
		t.Fatalf("redundant verdict/remaining JSON fields present:\n%s", prompt)
	}
	if !strings.Contains(prompt, "needs_regression") || !strings.Contains(prompt, "follow_up_2986") {
		t.Fatalf("message lost verdict/remaining details:\n%s", prompt)
	}
	if strings.Contains(prompt, `"board":2987`) {
		t.Fatalf("unreferenced backlog board leaked into snapshot:\n%s", prompt)
	}

	withRef := (workspaceStateChecker{engine}).currentTaskStateBlock("discord:200:user", "check #2987")
	if !strings.Contains(withRef, `"board":2987`) {
		t.Fatalf("explicitly referenced backlog board missing:\n%s", withRef)
	}
}

func TestTeamWorkspaceCheckExplicitResumeExecutor(t *testing.T) {
	for _, entry := range []struct {
		name, session, dispatcher, executor, handoff string
		state                                        TeamTaskState
		known, lead, archived, allowed               bool
	}{
		{"own_chat_executor_closed", "discord:200:user", "dispatcher-a", "lead", "", TeamTaskClosed, true, false, true, true},
		{"own_chat_executor_paused", "discord:200:user", "dispatcher-a", "lead", "", TeamTaskPaused, true, false, false, true},
		{"own_chat_executor_trimmed", "discord:200:user", "dispatcher-a", " lead ", "", TeamTaskPaused, true, false, false, true},
		{"own_chat_dispatcher_preserved", "discord:200:user", "lead", "worker-b", "", TeamTaskPaused, true, false, false, true},
		{"own_chat_lead_preserved", "discord:200:user", "dispatcher-a", "worker-b", "", TeamTaskPaused, true, true, false, true},
		{"own_chat_third_party_denied", "discord:200:user", "dispatcher-a", "worker-b", "", TeamTaskPaused, true, false, false, false},
		{"own_chat_empty_executor_denied", "discord:200:user", "dispatcher-a", "", "", TeamTaskPaused, true, false, false, false},
		{"other_chat_executor_denied", "discord:100:user", "dispatcher-a", "lead", "", TeamTaskPaused, true, false, false, false},
		{"workspace_channel_executor_denied", "discord:201:user", "dispatcher-a", "lead", "", TeamTaskPaused, true, false, false, false},
		{"handoff_flag_executor_denied", "discord:200:user", "dispatcher-a", "lead", "12345", TeamTaskPaused, true, false, false, false},
		{"unknown_state_executor_denied", "discord:200:user", "dispatcher-a", "lead", "", "", false, false, false, false},
	} {
		t.Run(entry.name, func(t *testing.T) {
			row := map[string]any{
				"id":         410,
				"chat":       "discord:200",
				"dispatcher": entry.dispatcher,
				"executor":   entry.executor,
			}
			var active, done []map[string]any
			if entry.archived {
				done = []map[string]any{row}
			} else {
				active = []map[string]any{row}
			}
			tasks := map[int]TeamTask{}
			if entry.known {
				tasks[410] = TeamTask{ID: 410, State: entry.state, Chat: "discord:200", SessionWS: "discord:201"}
			}
			engine := workspaceCheckFixture2986(t, teamWorkspaceState{
				Tasks:    tasks,
				Handoffs: map[string][]TeamHandoff{"discord:201": {{Board: 410, Chat: "discord:200", Owner: "lead"}}},
			}, active, done)
			engine.SetTeam(engine.team.dir, "exec", entry.lead)
			res := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
				Board:      410,
				Action:     "resume",
				Project:    engine.name,
				SessionKey: entry.session,
				Handoff:    entry.handoff,
			})
			if res.Allowed != entry.allowed {
				t.Fatalf("explicit resume executor (%s) = %+v, want allowed=%v", entry.name, res, entry.allowed)
			}
		})
	}
}

func TestWorkspaceMovedTaskUsesBoardOwner(t *testing.T) {
	engine := workspaceCheckFixture2986(t, teamWorkspaceState{
		Tasks: map[int]TeamTask{1: {ID: 1, State: TeamTaskPaused, Chat: "discord:old"}},
	}, []map[string]any{{"id": 1, "chat": "discord:new", "sk": "discord:old", "executor": "lead"}}, nil)
	engine.SetTeam(engine.team.dir, "exec", false)
	for _, action := range []string{"resume", "take"} {
		for session, allowed := range map[string]bool{"discord:old": false, "discord:new": true} {
			res := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
				Board: 1, Project: engine.name, SessionKey: session, Action: action,
			})
			if res.Allowed != allowed {
				t.Errorf("%s from %s: allowed=%v, want %v", action, session, res.Allowed, allowed)
			}
		}
	}
}

func TestTeamWorkspaceCheckExplicitResumeExecutorIsolationAndSwapGuard(t *testing.T) {
	t.Run("isolated_channel_denies_executor_resume", func(t *testing.T) {
		engine := workspaceCheckFixture2986(t, teamWorkspaceState{
			Tasks: map[int]TeamTask{411: {ID: 411, State: TeamTaskPaused, Chat: "discord:200"}},
		}, []map[string]any{{
			"id": 411, "chat": "discord:200", "dispatcher": "dispatcher-a", "executor": "lead",
		}}, nil)
		engine.SetTeam(engine.team.dir, "exec", false)
		engine.SetChannelIsolationEnabled(true)
		isoFile := filepath.Join(engine.dataDir, "channel_isolation.json")
		if err := os.WriteFile(isoFile, []byte(`{"channels":{"discord:200":{"deny_bots":["lead"]}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"resume", "take"} {
			res := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
				Board: 411, Action: action, Project: engine.name, SessionKey: "discord:200:user",
			})
			if res.Allowed || !strings.Contains(res.Message, "隔离") {
				t.Errorf("isolated executor %s: %+v", action, res)
			}
		}
	})

	t.Run("executor_resume_does_not_weaken_swap_anti_self_review", func(t *testing.T) {
		engine := workspaceCheckFixture2986(t, teamWorkspaceState{
			Tasks: map[int]TeamTask{412: {ID: 412, State: TeamTaskPaused, Chat: "discord:200"}},
		}, []map[string]any{{
			"id":              412,
			"chat":            "discord:200",
			"dispatcher":      "dispatcher-a",
			"executor":        "lead",
			"swap_state":      "awaiting_author_verify",
			"fix_author":      "lead",
			"fix_commit":      "abc1234",
			"original_author": "author-orig",
			"reviewer":        "author-orig",
		}}, nil)
		engine.SetTeam(engine.team.dir, "exec", false)
		res := (workspaceStateChecker{engine}).CheckTeamWorkspace(TeamWorkspaceCheckRequest{
			Board: 412, Action: "resume", Project: engine.name, SessionKey: "discord:200:user",
		})
		if !res.Allowed {
			t.Fatalf("executor resume denied on swap card: %+v", res)
		}
		if err := checkSwapVerifyPass(engine, nil, 412, "lead", "abc1234"); err == nil {
			t.Fatal("fix_author/executor unexpectedly bypassed anti-self-review pass check")
		}
		if err := checkSwapVerifyPass(engine, nil, 412, "author-orig", "abc1234"); err != nil {
			t.Fatalf("registered verifier unexpectedly rejected: %v", err)
		}
	})
}
