package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #2619 fan-out → fan-in: C depends on A and B. Closing only A wakes nobody; closing B too wakes
// the chat's lead once for C at once, though another task still runs in the chat; a rescan or a
// restart (state reloaded from disk) does not wake it again; an auto-pruned prerequisite is not done.
func TestDepsReadyWakesLeadOnce(t *testing.T) {
	calls := captureLeadAutowake(t)
	dir := t.TempDir()
	e := &Engine{team: &teamState{dir: dir, name: "lead", seen: map[string]*teamSession{}}}
	chat := "discord:c1"
	now := time.Date(2026, 12, 5, 18, 0, 0, 0, time.Local)
	c := teamTaskBoardItem{ID: 63, Short: "合并审计报告", DependsOn: []int{61, 62}, own: chat}
	other := teamTaskBoardItem{ID: 64, Short: "无关的活", own: chat}
	pruned := teamTaskBoardItem{ID: 70, Short: "等被收起的", DependsOn: []int{65}, own: chat}
	done := func(lines ...string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "board-done.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st := &teamChatState{}
	done(`{"id":61}`, `{"id":65,"auto_pruned":"闲置 24 小时"}`)
	wakeDepsReady(e, st, []teamTaskBoardItem{c, other, pruned}, now)
	if len(*calls) != 0 {
		t.Fatalf("only #61 closed (and #65 pruned): no wake, got %+v", *calls)
	}
	done(`{"id":61}`, `{"id":62}`, `{"id":65,"auto_pruned":"闲置 24 小时"}`)
	if !wakeDepsReady(e, st, []teamTaskBoardItem{c, other, pruned}, now) {
		t.Fatal("state changed on the wake")
	}
	if len(*calls) != 1 || (*calls)[0].chat != chat || (*calls)[0].board != 63 || !strings.Contains((*calls)[0].prompt, "#61、#62") {
		t.Fatalf("one wake for #63, got %+v", *calls)
	}
	wakeDepsReady(e, st, []teamTaskBoardItem{c, other, pruned}, now.Add(time.Minute))
	path := filepath.Join(dir, "lead"+teamChatStateExt)
	st.Since = now
	if b, err := json.MarshalIndent(st, "", "  "); err != nil || os.WriteFile(path, b, 0o600) != nil {
		t.Fatal(err)
	}
	wakeDepsReady(e, loadTeamChatState(path), []teamTaskBoardItem{c, other, pruned}, now.Add(time.Hour))
	if len(*calls) != 1 {
		t.Fatalf("rescan and restart do not wake again, got %d", len(*calls))
	}
}

// #2619 isolated instance: real engine + the real contrib/gate/board.py on a temp board, the way a
// lead uses it: board add --depends-on, then board accepted on each prerequisite, then the board pass.
func TestDependsOnIsolatedInstance2619(t *testing.T) {
	calls := captureLeadAutowake(t)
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
		teamTaskBoardItem{ID: 61, What: "审计 A", Short: "审计A", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 62, What: "审计 B", Short: "审计B", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
		teamTaskBoardItem{ID: 64, What: "无关的活", Short: "无关的活", Status: "在做", Chat: "room:main", Dispatcher: "lead"},
	)
	run := func(args ...string) string {
		t.Helper()
		out, err := e.runLeadScript("room:main", "board", args...)
		if err != nil {
			t.Fatalf("board %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	bad := func(want string, args ...string) {
		t.Helper()
		out, err := e.runLeadScript("room:main", "board", args...)
		if err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("board %v: want refusal %q, got %v %s", args, want, err, out)
		}
	}
	got := run("add", "合并 A/B 审计报告", "-", "待前置", "lead", "--short", "报告合稿", "--depends-on", "61,62")
	if got != "#65" {
		t.Fatalf("add printed %q", got)
	}
	if it := boardItemOf(t, boardDir, 65); len(it.DependsOn) != 2 || it.DependsOn[0] != 61 || it.DependsOn[1] != 62 {
		t.Fatalf("depends_on not stored: %s", readBoardLine(t, boardDir, 65))
	}
	bad("不能依赖自己", "depends", "65", "65")
	bad("成环", "depends", "61", "65")
	bad("没有这些编号", "depends", "65", "61,999")
	if out := run("list"); !strings.Contains(out, "前置 #61、#62") {
		t.Fatalf("list does not show the prerequisites:\n%s", out)
	}
	t.Logf("board list:\n%s", run("list"))

	run("accepted", "61")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 0 {
		t.Fatalf("only #61 accepted: no wake, got %+v", *calls)
	}
	run("accepted", "62")
	e.updateTeamChatStates(time.Now())
	if len(*calls) != 1 || (*calls)[0].board != 65 || (*calls)[0].chat != "room:main" {
		t.Fatalf("#61 and #62 accepted, #64 still running: want one wake for #65, got %+v", *calls)
	}
	t.Logf("wake: %s → %s", (*calls)[0].desc, (*calls)[0].prompt)
	e.updateTeamChatStates(time.Now()) // rescan; state is reread from disk each pass
	if len(*calls) != 1 {
		t.Fatalf("rescan woke again: %+v", *calls)
	}
	run("depends", "65", "none")
	if it := boardItemOf(t, boardDir, 65); it.DependsOn != nil {
		t.Fatalf("depends none did not clear: %s", readBoardLine(t, boardDir, 65))
	}
}
