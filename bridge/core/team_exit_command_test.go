package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestWorkspaceExitAPIKeepsDraftTaskIdentity(t *testing.T) {
	for _, tracked := range []bool{true, false} {
		t.Run(fmt.Sprintf("old_task_tracked=%t", tracked), func(t *testing.T) {
			e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
			e.SetTeam(t.TempDir(), "橘", true)
			e.markPlatformReady(p)
			exitBoardItem(t, e, 765, "旧任务")
			exitBoardItem(t, e, 771, "新任务")
			oldHandoff := "old-claim"
			if tracked {
				if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "旧任务", 765); err != nil {
					t.Fatal(err)
				}
				oldHandoff = teamHandoffID(handoffsOf(e, "discord:ws1")[0])
				if _, err := e.ParkTeamWorkspace("discord:ws1"); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "新任务", 771); err != nil {
				t.Fatal(err)
			}
			current, _, _ := e.TeamTask(771)
			old, oldKnown, err := e.TeamTask(765)
			if err != nil {
				t.Fatal(err)
			}
			rows := handoffsOf(e, "discord:ws1")
			currentHandoff := teamHandoffID(rows[len(rows)-1])
			s := &APIServer{engines: map[string]*Engine{e.name: e}}
			call := func(id int, handoff string, wantCode int) WorkspaceExitResult {
				t.Helper()
				report := fmt.Sprintf("[report] #%d 背景：你让我做这件事。\n已经完成。\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：\n```\nsent ok\n```", id)
				body, err := json.Marshal(map[string]string{"session_key": exitWSKey, "project": e.name, "handoff": handoff, "kind": team.ExitKindReport, "text": report})
				if err != nil {
					t.Fatal(err)
				}
				rec := httptest.NewRecorder()
				s.handleTeamWorkspaceExit(rec, httptest.NewRequest(http.MethodPost, "/team/workspace/exit", strings.NewReader(string(body))))
				if rec.Code != wantCode {
					t.Fatalf("exit #%d: HTTP %d: %s, want %d", id, rec.Code, rec.Body.String(), wantCode)
				}
				var res WorkspaceExitResult
				if wantCode != http.StatusOK {
					return res
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
					t.Fatal(err)
				}
				return res
			}
			call(765, oldHandoff, http.StatusConflict)
			call(765, currentHandoff, http.StatusConflict)
			call(771, "", http.StatusConflict)
			call(771, oldHandoff, http.StatusConflict)
			if got, _, err := e.TeamTask(771); err != nil || got != current {
				t.Fatalf("new task changed: before=%+v after=%+v err=%v", current, got, err)
			}
			if got, known, err := e.TeamTask(765); err != nil || known != oldKnown || known != tracked || got != old {
				t.Fatalf("old task changed: before=%+v after=%+v known=%t err=%v", old, got, known, err)
			}
			if e.heldReportFor(765) != nil || e.heldReportFor(771) != nil || len(p.sentTo("discord:chat1")) != 0 {
				t.Fatal("refused report was forwarded or held for acceptance")
			}
			if res := call(771, currentHandoff, http.StatusOK); res.Board != 771 || res.State != string(TeamTaskReturned) {
				t.Fatalf("new task could not hand back: %+v", res)
			}
		})
	}
}

func TestExitCommandDoesNotReturnAnotherWorkspaceTask(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1", "ws2": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.markPlatformReady(p)
	for id, ws := range map[int]string{765: "ws2", 771: "ws1"} {
		if err := e.ClaimTeamWorkspaceTask("discord:chat1", ws, "工作区"+strings.TrimPrefix(ws, "ws"), "", "任务", id); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, "[report] #765 背景：另一工作区的任务。\n已经完成。\n要你做的：没有。\n给你的：无\n我加的：无")
	if !errors.Is(err, ErrWorkspaceExitNoTask) {
		t.Fatalf("another workspace's task accepted: %v", err)
	}
	for id, ws := range map[int]string{765: "discord:ws2", 771: "discord:ws1"} {
		if task, _, err := e.TeamTask(id); err != nil || task.State != TeamTaskDispatched || task.WS != ws {
			t.Fatalf("task #%d changed: %+v err=%v", id, task, err)
		}
	}
}

// exitByCommand hands the workspace's task back the only way there is since #699 C: the command
// (th back → POST /team/workspace/exit → WorkspaceExit).
func exitByCommand(t *testing.T, e *Engine, key, text string) WorkspaceExitResult {
	t.Helper()
	res, err := e.WorkspaceExit(e.ctx, key, team.ExitKindReport, text)
	if err != nil {
		t.Fatalf("workspace exit: %v", err)
	}
	return res
}

// #699 C: a [report] written in a reply is shown in the workspace and nothing more: not forwarded,
// not a handback. The command hands the task back and moves its state to returned.
func TestReplyMarkerIsNotAHandback(t *testing.T) {
	e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	exitBoardItem(t, e, 7, "第一阶段")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#7 第一阶段", 7); err != nil {
		t.Fatal(err)
	}
	report := "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：在聊天频道发了一条\n```\nsent ok\n```"
	exitSay(e, p, exitWSKey, "ws1", "开工")
	inputPrompt(t, a)
	inputDone(a, report)
	inputWait(t, func() bool { return len(p.sentTo(exitWSKey)) >= 1 })
	time.Sleep(50 * time.Millisecond)
	if e.heldReportFor(7) != nil || len(p.sentTo("discord:chat1")) != 0 {
		t.Fatal("a [report] in a reply was taken as the handback")
	}
	if task, _, _ := e.TeamTask(7); task.State != TeamTaskWorking {
		t.Fatalf("#7 after a reply with [report] = %+v, want still working", task)
	}
	if got := e.workspaceTaskStateAt("discord:ws1"); got != TeamTaskWorking {
		t.Fatalf("idle watch reads %q, want working", got)
	}

	res := exitByCommand(t, e, exitWSKey, report)
	if res.Board != 7 || res.State != string(TeamTaskReturned) {
		t.Fatalf("exit = %+v, want #7 returned", res)
	}
	inputWait(t, func() bool { return e.heldReportFor(7) != nil || len(p.sentTo("discord:chat1")) >= 1 })
	if got := e.workspaceTaskStateAt("discord:ws1"); got != TeamTaskReturned {
		t.Fatalf("idle watch reads %q, want returned", got)
	}
}

// --kind failed: the task's state is failed, the report still goes to the lead.
func TestExitCommandFailed(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	exitBoardItem(t, e, 8, "装不上")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#8", 8); err != nil {
		t.Fatal(err)
	}
	res, err := e.WorkspaceExit(e.ctx, exitWSKey, exitKindFailed, "[report] #8 背景：你让我装 X。\n装不上：上游没发包\n要你做的：没有。\n给你的：无\n我加的：无")
	if err != nil || res.State != string(TeamTaskFailed) {
		t.Fatalf("failed exit = %+v, %v", res, err)
	}
	if _, err := e.WorkspaceExit(e.ctx, exitWSKey, "ask", "x"); err == nil {
		t.Fatal("kind ask accepted; asking is th ask")
	}
}

// #1500: a handback by command inside the turn is the report. The turn's end must not ask for a
// missing [report] (11-12 工作区6 was nagged 13–30 s after each th back), and the reset the
// handback queued runs instead of staying blocked.
func TestExitCommandInTurnIsNotNagged(t *testing.T) {
	e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	exitBoardItem(t, e, 9, "命令交回")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#9 命令交回", 9); err != nil {
		t.Fatal(err)
	}
	exitSay(e, p, exitWSKey, "ws1", "开工")
	inputPrompt(t, a)
	old := e.sessions.ActiveSessionID(exitWSKey)
	if r, err := e.QueueSessionReset(exitWSKey); err != nil || !r.Queued {
		t.Fatalf("reset not queued: %+v, %v", r, err)
	}
	report := "[report] #9 背景：你让我做这件事。\n做完了\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：在聊天频道发了一条\n```\nsent ok\n```"
	if res := exitByCommand(t, e, exitWSKey, report); res.State != string(TeamTaskReturned) {
		t.Fatalf("exit = %+v, want returned", res)
	}
	inputDone(a, "交回了。")
	inputWait(t, func() bool { return e.sessions.ActiveSessionID(exitWSKey) != old })
	select {
	case got := <-a.session.prompts:
		t.Fatalf("woken after a handback by command: %q", got)
	case <-time.After(300 * time.Millisecond):
	}
}

// #1712: a report that names another known task is not the handback of the task in work here.
// 11-16 19:41 a workspace doing #1711 sent a report of #1705 (a task it held before); the bridge
// returned #1711, and #1711's own report was then refused as already returned.
func TestExitCommandNamingAnotherTaskLeavesTheTaskInWork(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	exitBoardItem(t, e, 1705, "换活起点")
	exitBoardItem(t, e, 1711, "出样片")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#1705", 1705); err != nil {
		t.Fatal(err)
	}
	exitByCommand(t, e, exitWSKey, "[report] #1705 背景：你让我查换活起点。\n查完了\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：看了日志\n```\nok\n```")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#1711", 1711); err != nil {
		t.Fatal(err)
	}
	_, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, "[report] #1705 背景：你让我查换活起点。\n又看了一遍\n要你做的：没有。\n给你的：无\n我加的：无")
	if !errors.Is(err, ErrTeamTaskTransition) {
		t.Fatalf("a report of #1705 from the workspace doing #1711: err = %v, want refused", err)
	}
	if task, _, _ := e.TeamTask(1711); !teamTaskInWork(task.State) {
		t.Fatalf("#1711 = %+v, want still in work", task)
	}
	res := exitByCommand(t, e, exitWSKey, "[report] #1711 背景：你让我出样片。\n样片出了\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：看了成片\n```\nok\n```")
	if res.Board != 1711 || res.State != string(TeamTaskReturned) {
		t.Fatalf("#1711's own report = %+v, want returned", res)
	}
}
