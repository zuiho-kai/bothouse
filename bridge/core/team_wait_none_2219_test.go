package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #2219 isolated instance: real engine + the real contrib/gate/board.py on a temp board. Three
// workspace reports end their turns: 「等外部：无。」 done (#2217's) goes to 已交回待验收, not paused;
// 「等外部：#2179」 is paused waiting on #2179 and woken when #2179 is closed; 「等外部：无；再看：1h」
// (#2011's, not done) is paused and handed to a new session at that time.
func TestWaitNoneIsolatedInstance2219(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	gateSrc, err := filepath.Abs(filepath.Join("..", "contrib", "gate"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gateSrc, filepath.Join(e.dataDir, "gate")); err != nil {
		t.Fatal(err)
	}
	e.productPyBin.Store(t.TempDir())
	boardDir := t.TempDir()
	e.SetTeam(boardDir, "lead", true)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 2217, What: "done", Status: "已交接", Chat: "room:main", WS: "room:ws1", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 2220, What: "waits on 2179", Status: "已交接", Chat: "room:main", WS: "room:ws2", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 2011, What: "not done", Status: "已交接", Chat: "room:main", WS: "room:ws3", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 2179, What: "the other one", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
	)
	for i, ws := range []string{"ws1", "ws2", "ws3"} {
		if err := e.ClaimTeamWorkspaceFor("room:main", ws, "工作区"+string(rune('1'+i)), "worker", "x"); err != nil {
			t.Fatal(err)
		}
	}
	reports := map[int]string{
		2217: "[report] #2217 背景：修好了\n已合已装。\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n- 等外部：无。\n入口自验：\n```\nok\n```",
		2220: "[report] #2220 背景：等那件\n细节：\n等外部：#2179 盘前真跑的结果",
		2011: "[report] #2011 背景：做了一半\n细节：\n等外部：无；再看：接着由新会话按 PROGRESS.md 第 1 步做，约 1h",
	}
	wsOf := map[int]string{2217: "room:ws1", 2220: "room:ws2", 2011: "room:ws3"}
	for _, id := range []int{2217, 2220, 2011} {
		e.endWorkspaceTask("room:main", wsOf[id], team.ExitKindReport, id, reports[id])
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("隔离实例：等不到%s\n%s\n%s\n%s", what, readBoardLine(t, boardDir, 2217), readBoardLine(t, boardDir, 2220), readBoardLine(t, boardDir, 2011))
	}
	waitFor("#2217 记成已交回", func() bool { return !boardItemOf(t, boardDir, 2217).ReturnedAt.IsZero() })
	waitFor("#2220 暂停等 #2179", func() bool { return boardItemOf(t, boardDir, 2220).waitingExternal() })
	waitFor("#2011 暂停到点接着做", func() bool { return boardItemOf(t, boardDir, 2011).waitingExternal() })

	if it := boardItemOf(t, boardDir, 2217); it.Paused != "" || it.WaitUntil != 0 {
		t.Fatalf("#2217 做完了还被暂停或排了重试：%s", readBoardLine(t, boardDir, 2217))
	}
	if it := boardItemOf(t, boardDir, 2220); it.WaitUntil != 0 || len(it.WaitTask) != 1 || it.WaitTask[0] != 2179 {
		t.Fatalf("#2220 应只等 #2179 的事件：%s", readBoardLine(t, boardDir, 2220))
	}
	it := boardItemOf(t, boardDir, 2011)
	if left := time.Until(time.Unix(it.WaitUntil, 0)); left < 50*time.Minute || left > 70*time.Minute {
		t.Fatalf("#2011 应约 1h 后换会话接着做，wait_until 在 %v 后：%s", left, readBoardLine(t, boardDir, 2011))
	}
	t.Logf("#2217 行：%s", readBoardLine(t, boardDir, 2217))
	t.Logf("#2220 行：%s", readBoardLine(t, boardDir, 2220))
	t.Logf("#2011 行：%s", readBoardLine(t, boardDir, 2011))

	// #2179 收口：等它的 #2220 当场到点（桥下一轮 retryWaitingExternal 就交给空工作区）。
	if out, err := e.runLeadScript("room:main", "board", "done", "2179", "0"); err != nil {
		t.Fatalf("board done 2179: %v %s", err, out)
	}
	if it := boardItemOf(t, boardDir, 2220); it.WaitUntil == 0 || it.WaitUntil > time.Now().Unix() {
		t.Fatalf("#2179 收口后 #2220 没被叫醒：%s", readBoardLine(t, boardDir, 2220))
	}
	t.Logf("#2179 收口后 #2220 行：%s", readBoardLine(t, boardDir, 2220))
	if strings.Contains(readBoardLine(t, boardDir, 2217), team.WaitExternalWhy) {
		t.Fatal("#2217 带上了等外部")
	}
}
