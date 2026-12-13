package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

// A delayed, badly formatted report for the previous task must not be presented
// to the lead as the task that subsequently occupied the same workspace.
func TestWorkspaceLegacyReportKeepsNamedTask(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.markPlatformReady(p)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 65, What: "旧预算核验", WSWas: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T01:00:00Z"},
		teamTaskBoardItem{ID: 60, What: "新稳定性任务", WS: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T02:00:00Z"},
	)
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	t.Cleanup(ts.Stop)
	e.SetTimerScheduler(ts)
	e.teamExit.bounces = map[string]int{exitWSKey: team.ExitRules.Bounce.WakeLimit}
	e.forwardWorkspaceExit(p, exitWSKey, "[report] #65 背景：旧预算核验。\n做了什么：用量复算完成。")
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("expected one lead rewrite, got %d", len(jobs))
	}
	inputWait(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.jobs[0].Fired
	})
	if jobs[0].ReplyBoard != 65 || strings.Contains(jobs[0].Prompt, "#60") || !strings.Contains(jobs[0].Prompt, "交回了 #65") {
		t.Fatalf("old report attributed to another task: board=%d prompt=%s", jobs[0].ReplyBoard, jobs[0].Prompt)
	}
	if !strings.Contains(jobs[0].Prompt, "用户还没看到") {
		t.Fatal("a rewrite must not claim that the report was already posted")
	}
}

func TestWorkspaceLegacyReportFallbackRecordsDelivery(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "orange", true)
	e.markPlatformReady(p)
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "Research", 65); err != nil {
		t.Fatal(err)
	}
	writeReviewBoard(t, e, teamTaskBoardItem{ID: 65, What: "Research", WS: "discord:ws1", Chat: "discord:chat1"})
	e.teamExit.bounces = map[string]int{exitWSKey: team.ExitRules.Bounce.WakeLimit}
	const report = "[report] #65 背景：旧预算核验。\n做了什么：用量复算完成。\n\n细节：\n入口自验：https://example.com/brief"
	result, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, report)
	if err != nil || result.Board != 65 || result.State != string(TeamTaskReturned) {
		t.Fatalf("workspace exit = %+v, %v", result, err)
	}
	if rec := e.heldReportFor(65); rec == nil || !rec.Held || e.exitReportedBefore(65) {
		t.Fatalf("fallback was not held for its original task: %+v", rec)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("fallback posted before acceptance: %q", got)
	}
	if w := verdictCall(t, e, 65, "pass", "逐条：旧预算核验完成"); w.Code != 200 {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if !e.exitReportedBefore(65) {
		t.Fatal("the fallback reached chat without a delivery receipt for task 65")
	}
	if got := len(p.sentTo("discord:chat1")); got != 1 {
		t.Fatalf("fallback posts = %d, want one", got)
	}
}

func TestWorkspaceRewriteUnknownOrUnmarkedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		want        int
	}{
		// no task on the board, so no owner chat: the answer stays in the workspace (#2010)
		{"unknown explicit ID", "[report] #999 背景：旧任务。\n用量核完。", -1},
		{"no explicit ID", "[report] 背景：旧任务。\n用量核完。", -1},
		{"missing marker stays local", "#65 背景：旧任务。\n用量核完。", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
			e.SetTeam(t.TempDir(), "橘", true)
			e.markPlatformReady(p)
			if err := e.ClaimTeamWorkspaceFor("discord:chat1", "ws1", "工作区1", "", "新任务"); err != nil {
				t.Fatal(err)
			}
			writeReviewBoard(t, e,
				teamTaskBoardItem{ID: 65, What: "旧任务", WSWas: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T01:00:00Z"},
				teamTaskBoardItem{ID: 60, What: "新任务", WS: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T02:00:00Z"},
			)
			store, err := NewTimerStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ts := NewTimerScheduler(store)
			t.Cleanup(ts.Stop)
			e.SetTimerScheduler(ts)
			e.teamExit.bounces = map[string]int{exitWSKey: team.ExitRules.Bounce.WakeLimit}
			e.forwardWorkspaceExit(p, exitWSKey, tc.reply)
			jobs := store.List()
			if tc.want == -1 {
				if len(jobs) != 0 {
					t.Fatal("unmarked process reply was forwarded")
				}
				return
			}
			if len(jobs) != 1 {
				t.Fatalf("rewrite jobs=%d", len(jobs))
			}
			inputWait(t, func() bool { store.mu.Lock(); defer store.mu.Unlock(); return store.jobs[0].Fired })
			if jobs[0].ReplyBoard != tc.want || strings.Contains(jobs[0].Prompt, "任务板 #60") {
				t.Fatalf("wrong attribution: board=%d prompt=%s", jobs[0].ReplyBoard, jobs[0].Prompt)
			}
		})
	}
}

func TestWorkspaceLateReportDoesNotResetNewTask(t *testing.T) {
	e, _, _ := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 65, What: "旧任务", WSWas: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T01:00:00Z"},
		teamTaskBoardItem{ID: 60, What: "新任务", WS: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T02:00:00Z"},
	)
	current := e.sessions.GetOrCreateActive(exitWSKey)
	e.endWorkspaceTask("discord:chat1", exitWSKey, team.ExitKindReport, 65, "")
	if e.sessions.ActiveSessionID(exitWSKey) != current.ID {
		t.Fatal("late old report reset the newer task session")
	}
}

func TestWorkspaceCurrentReportAfterOlderBoardWriteFailure(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, nil, "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	e.productPyBin.Store(t.TempDir())
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "worker", "old", 65); err != nil {
		t.Fatal(err)
	}
	e.sessions.GetOrCreateActive(exitWSKey)
	old := teamTaskBoardItem{ID: 65, What: "old", WS: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T01:00:00Z"}
	writeReviewBoard(t, e, old)
	// Missing board scripts inject a real write failure. The session is released
	// while the old board record still claims this workspace.
	e.endWorkspaceTask("discord:chat1", exitWSKey, team.ExitKindReport, 65, "")
	if it := e.boardItemByID(65); it == nil || it.WS == "" || !it.ReturnedAt.IsZero() {
		t.Fatalf("board failure not reproduced: %+v", it)
	}
	if _, ok := e.WorkspaceParent("ws1"); ok {
		t.Fatal("failed board write did not release workspace")
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "worker", "new", 60); err != nil {
		t.Fatal(err)
	}
	writeReviewBoard(t, e, old, teamTaskBoardItem{ID: 60, What: "new", WS: "discord:ws1", Chat: "discord:chat1", Bound: "2026-11-02T02:00:00Z"})
	gate, err := filepath.Abs(filepath.Join("..", "contrib", "gate"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gate, filepath.Join(e.dataDir, "gate")); err != nil {
		t.Fatal(err)
	}
	e.sessions.GetOrCreateActive(exitWSKey)
	e.beginResetTurn(exitWSKey)
	defer e.endResetTurn(exitWSKey)
	endTurn := beginTeamTurn(teamTurnFact{Chat: exitWSKey, Session: exitWSKey, Engine: e.name}) // the turn running th back
	defer endTurn()
	e.endWorkspaceTask("discord:chat1", exitWSKey, team.ExitKindReport, 60, "")
	if it := e.boardItemByID(60); it == nil || it.ReturnedAt.IsZero() || it.WS != "" {
		t.Fatalf("old failed write blocked current handback: %+v", it)
	}
	e.pendingResetMu.Lock()
	reset := e.pendingReset[exitWSKey]
	e.pendingResetMu.Unlock()
	if !reset {
		t.Fatal("current handback did not queue its session reset")
	}
}

func TestWorkspaceLateReportDeliveryAndReplayAcrossPlatforms(t *testing.T) {
	for _, platform := range []string{"discord", "feishu", "cloud_web", "qq"} {
		t.Run(platform, func(t *testing.T) {
			e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
			p.n = platform
			e.SetTeam(t.TempDir(), "橘", true)
			ws, chat := platform+":ws1:u1", platform+":chat1"
			writeReviewBoard(t, e,
				teamTaskBoardItem{ID: 65, What: "旧预算核验", WSWas: platform + ":ws1", Chat: chat, Bound: "2026-11-02T01:00:00Z"},
				teamTaskBoardItem{ID: 60, What: "新稳定性任务", WS: platform + ":ws1", Chat: chat, Bound: "2026-11-02T02:00:00Z"},
			)
			current := e.sessions.GetOrCreateActive(ws)
			report := "[report] #65 背景：旧预算核验。\n做了什么：用量复算完成。\n要你做的：没有。\n给你的：无\n我加的：无。"
			e.forwardWorkspaceExit(p, ws, report)
			if rec := e.heldReportFor(65); rec == nil || !rec.Held || e.heldReportFor(60) != nil {
				t.Fatalf("late report held under wrong task: %+v", rec)
			}
			if sent := p.sentTo(chat); len(sent) != 0 || e.exitReportedBefore(65) {
				t.Fatalf("late report posted before acceptance: %v", sent)
			}
			if w := verdictCall(t, e, 65, "pass", "逐条：旧预算核验完成"); w.Code != 200 {
				t.Fatalf("pass = %d %s", w.Code, w.Body)
			}
			sent := p.sentTo(chat)
			if len(sent) != 1 || !strings.Contains(sent[0], "旧预算核验") || strings.Contains(sent[0], "新稳定性任务") {
				t.Fatalf("wrong public result: %v", sent)
			}
			if e.sessions.ActiveSessionID(ws) != current.ID || !e.exitReportedBefore(65) || e.exitReportedBefore(60) {
				t.Fatal("late report changed new session or wrong receipt")
			}
			// A new engine reads the persisted delivery journal after restart.
			restarted, _, p2 := exitFixture(t, mapParent{"ws1": "chat1"})
			p2.n = platform
			restarted.dataDir = e.dataDir
			restarted.SetTeam(e.teamStatusDir(), "橘", true)
			restarted.forwardWorkspaceExit(p2, ws, report)
			if len(p2.sentTo(chat)) != 0 {
				t.Fatal("restart replay posted a duplicate report")
			}
		})
	}
}
