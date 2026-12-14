package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

// Drive real engine turns, reset queuing, board files and parent forwarding;
// only the external agent transport and platform transport are substituted.
func TestWorkspaceMissingReportRecoversBeforeReset(t *testing.T) {
	for _, tc := range []struct {
		platform string
		handoff  bool
	}{{"discord", false}, {"cloud_web", false}, {"discord", true}} {
		platform := tc.platform
		for _, mode := range []string{"reset", "reset_waiting", "waiting", "done"} {
			t.Run(fmt.Sprintf("%s/handoff=%t/%s", platform, tc.handoff, mode), func(t *testing.T) {
				e, a, p := exitFixture(t, nil)
				p.n = platform
				key, parent := platform+":ws1", platform+":chat1"
				dir := t.TempDir()
				e.SetTeam(dir, "橘", false)
				teamWorkspaceStore.mu.Lock()
				err := saveTeamWorkspacesLocked(teamWorkspacePath(e.dataDir), &teamWorkspaceState{
					Parents: map[string][]TeamWorkspace{parent: {{ID: "ws1", Name: "工作区1"}}},
					Version: teamWorkspaceStateVersion,
				})
				teamWorkspaceStore.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				if tc.handoff {
					if err := e.ClaimTeamWorkspaceFor(parent, "ws1", "工作区1", "", "deliver draft"); err != nil {
						t.Fatal(err)
					}
				}
				row := func(status, done string) string {
					if tc.handoff {
						return fmt.Sprintf("{\"id\":666,\"what\":\"deliver draft\",\"who\":\"工作区1橘\",\"ch\":\"chat1\",\"chat\":%q,\"status\":%q,\"done_at\":%q}\n", parent, status, done)
					}
					return fmt.Sprintf("{\"id\":666,\"what\":\"deliver draft\",\"who\":\"工作区1橘\",\"sk\":%q,\"chat\":%q,\"status\":%q,\"done_at\":%q}\n", key, parent, status, done)
				}
				writeTaskBoard(t, dir, team.TaskBoardFile, row("在做", ""))
				e.ReceiveMessage(p, &Message{SessionKey: key, Platform: platform, ChannelID: "ws1", UserID: "u", Content: "finish the draft", Mentioned: true, ReplyCtx: key})
				inputPrompt(t, a)
				old := e.sessions.ActiveSessionID(key)
				if strings.HasPrefix(mode, "reset") {
					if r, err := e.QueueSessionReset(key); err != nil || !r.Queued {
						t.Fatalf("reset not queued: %+v, %v", r, err)
					}
					if mode == "reset_waiting" {
						writeTaskBoard(t, dir, team.TaskBoardFile, row("等用户[看片]", ""))
					}
				} else if mode == "waiting" {
					writeTaskBoard(t, dir, team.TaskBoardFile, row("等用户[看片]", ""))
				} else {
					writeTaskBoard(t, dir, team.TaskBoardFile, "")
					writeTaskBoard(t, dir, team.TaskBoardDoneFile, row("在做", "10-27 19:52"))
				}
				// An open handoff must not turn arbitrary text into evidence
				// that the result was delivered before a requested reset.
				reply := "NO_REPLY"
				if tc.handoff {
					reply = "仍缺验收样本，继续回查。"
				}
				inputDone(a, reply)
				prompt := inputPrompt(t, a)
				if !strings.Contains(prompt, "但没交 [report]") {
					t.Fatalf("missing recovery instruction: %s", prompt)
				}
				if got := e.sessions.ActiveSessionID(key); got != old {
					t.Fatalf("reset lost original context: %s -> %s", old, got)
				}
				if got := p.sentTo(parent); len(got) != 0 {
					t.Fatalf("unmarked reply was forwarded: %v", got)
				}
				// #1802: the handback is the command run during the turn, not the reply text.
				exitByCommand(t, e, key, "[report] #666 背景：你让我做这件事。\nDraft delivered with verification evidence.\n要你做的：没有。\n给你的：无\n我加的：无")
				inputDone(a, "[report] #666 背景：你让我做这件事。\nDraft delivered with verification evidence.\n要你做的：没有。\n给你的：无\n我加的：无")
				if rec := e.heldReportFor(666); rec == nil || !rec.Held || rec.Chat != "chat1" || rec.Platform != platform {
					t.Fatalf("recovered report was not held for its parent: %+v", rec)
				}
				if got := p.sentTo(parent); len(got) != 0 {
					t.Fatalf("recovered report posted before acceptance: %q", got)
				}
				if response := verdictCall(t, e, 666, "pass", "逐条：草稿和验证证据已核实"); response.Code != 200 {
					t.Fatalf("pass: %d %s", response.Code, response.Body.String())
				}
				inputWait(t, func() bool { return len(p.sentTo(parent)) == 1 })
				t.Logf("recovery prompt received in retained session %s; parent %s received %q", old, parent, p.sentTo(parent)[0])
				if strings.HasPrefix(mode, "reset") {
					inputWait(t, func() bool { return e.sessions.ActiveSessionID(key) != old })
				} else {
					inputWait(t, func() bool { return !e.sessions.GetOrCreateActive(key).Busy() })
					if e.sessions.ActiveSessionID(key) != old {
						t.Fatal("board-only recovery reset a session without a reset request")
					}
				}
			})
		}
	}
}

func TestWorkspaceOldWaitingItemDoesNotWake(t *testing.T) {
	e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
	dir := t.TempDir()
	e.SetTeam(dir, "橘", false)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":666,"who":"橘","sk":"discord:ws1","status":"等用户[看片]"}`+"\n")
	e.beginWorkspaceReportTurn("discord:ws1")
	if e.finishWorkspaceReportTurn("discord:ws1", "NO_REPLY") {
		t.Fatal("old waiting item requested another report")
	}
	select {
	case prompt := <-a.session.prompts:
		t.Fatalf("unexpected recovery prompt: %s", prompt)
	default:
	}
	if len(p.sentTo("discord:chat1")) != 0 {
		t.Fatal("unexpected parent message")
	}
}

func TestWorkspaceReportLegacyHandoffOwnership(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	dir := t.TempDir()
	e.SetTeam(dir, "橘", false)
	teamWorkspaceStore.mu.Lock()
	err := saveTeamWorkspacesLocked(teamWorkspacePath(e.dataDir), &teamWorkspaceState{
		Parents: map[string][]TeamWorkspace{"discord:chat1": {{ID: "ws1", Name: "工作区1"}}},
		Version: teamWorkspaceStateVersion,
	})
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, fields string
		want         bool
	}{
		{"legacy handoff", `"ch":"chat1","who":"工作区1橘"`, true},
		{"other chat", `"ch":"chat2","who":"工作区1橘"`, false},
		{"other workspace", `"ch":"chat1","who":"工作区2橘"`, false},
		{"workspace name prefix", `"ch":"chat1","who":"工作区11橘"`, false},
		{"other role", `"ch":"chat1","who":"工作区1鲸鱼娘"`, false},
		{"parent role", `"ch":"chat1","who":"橘"`, false},
		{"explicit session wins", `"ch":"chat1","who":"工作区1橘","sk":"discord:ws2"`, false},
		{"explicit workspace wins", `"ch":"chat1","who":"工作区1橘","ws":"discord:ws2"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTaskBoard(t, dir, team.TaskBoardFile, fmt.Sprintf("{\"id\":677,\"status\":\"等用户[看片]\",%s}\n", tc.fields))
			_, got := e.workspaceReportBoard("discord:ws1")[677]
			if got != tc.want {
				t.Fatalf("workspace owns row = %t, want %t: %s", got, tc.want, tc.fields)
			}
		})
	}
}

// 2026-11-27 00:34: #2052 was sent back and claimed by another workspace; the old workspace was
// still asked for its [report], then released, and the stray wake opened a fresh session there on
// the long-closed #2048. A workspace whose last task went on elsewhere owes no report.
func TestWorkspaceReportNotAskedAfterTaskMovedAway(t *testing.T) {
	for _, tc := range []struct {
		name, taskWS string
		want         bool
	}{{"moved to ws2", "discord:ws2", false}, {"still here", "discord:ws1", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, _ := exitFixture(t, mapParent{"ws1": "chat1"})
			dir := t.TempDir()
			e.SetTeam(dir, "橘", false)
			teamWorkspaceStore.mu.Lock()
			err := saveTeamWorkspacesLocked(teamWorkspacePath(e.dataDir), &teamWorkspaceState{
				Parents:  map[string][]TeamWorkspace{"discord:chat1": {{ID: "ws1", Name: "工作区1"}}},
				Handoffs: map[string][]TeamHandoff{"discord:ws1": {{Chat: "discord:chat1", Board: 2052}}},
				Tasks:    map[int]TeamTask{2052: {ID: 2052, State: TeamTaskDispatched, WS: tc.taskWS}},
				Version:  teamWorkspaceStateVersion,
			})
			teamWorkspaceStore.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":2052,"who":"工作区1橘","sk":"discord:ws1","status":"在做"}`+"\n")
			e.beginWorkspaceReportTurn("discord:ws1")
			e.pendingResetMu.Lock()
			if e.pendingReset == nil {
				e.pendingReset = map[string]bool{}
			}
			e.pendingReset["discord:ws1"] = true // the handback before the rework queued a reset
			e.pendingResetMu.Unlock()
			if got := e.finishWorkspaceReportTurn("discord:ws1", "NO_REPLY"); got != tc.want {
				t.Fatalf("report requested = %v, want %v", got, tc.want)
			}
		})
	}
}

// The scheduler saw a busy session, but its recovery message reaches the queue
// after the original worker's final reset check. Only the late drain is left.
func TestLateWorkspaceRecoveryDrainAppliesReset(t *testing.T) {
	e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
	key := "discord:ws1"
	exitBoardItem(t, e, 666, "deliver draft")
	old := e.sessions.GetOrCreateActive(key)
	state := &interactiveState{agent: a, agentSession: a.session, platform: p, replyCtx: key}
	e.interactiveStates[key] = state
	e.platformReady = map[Platform]bool{p: true}
	e.beginResetTurn(key)
	if r, err := e.QueueSessionReset(key); err != nil || !r.Queued {
		t.Fatalf("expected a deferred reset: %+v, %v", r, err)
	}
	e.endResetTurn(key)
	if e.applyPendingReset(key) {
		t.Fatal("reset before the report was delivered")
	}
	msg := &Message{SessionKey: key, Platform: p.Name(), UserID: "handoff", ReplyCtx: key, Content: "recover the missing report"}
	if got := e.queueScheduledTurn(p, p, msg, old, e.sessions, key, a, ""); got != queueAccepted {
		t.Fatalf("late recovery was not queued: %v", got)
	}
	inputPrompt(t, a)
	if e.sessions.ActiveSessionID(key) != old.ID {
		t.Fatal("recovery lost the original session")
	}
	exitByCommand(t, e, key, "[report] #666 背景：你让我做这件事。\nDraft delivered with verification evidence.\n要你做的：没有。\n给你的：无\n我加的：无")
	inputDone(a, "report delivered")
	if rec := e.heldReportFor(666); rec == nil || !rec.Held {
		t.Fatalf("late recovered report was not held: %+v", rec)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("late recovered report posted before acceptance: %q", got)
	}
	if response := verdictCall(t, e, 666, "pass", "逐条：草稿和验证证据已核实"); response.Code != 200 {
		t.Fatalf("pass: %d %s", response.Code, response.Body.String())
	}
	if got := p.sentTo("discord:chat1"); len(got) != 1 || !strings.Contains(got[0], "Draft delivered") {
		t.Fatalf("parent deliveries: %q", got)
	}
	inputWait(t, func() bool { return e.sessions.ActiveSessionID(key) != old.ID })
}
