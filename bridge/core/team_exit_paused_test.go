package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

// A task the user stopped (board pause) sends nothing more to the chat channel: the turn that
// was already running when it was paused ends with an [ask] or [report], which stays in the
// workspace (user 2026-10-28 「我都说不做了，你还问我」). th ask's own pause
// (「等待用户答复」) and a task still in work forward as before.
func TestPausedTaskExitNotForwarded(t *testing.T) {
	for _, c := range []struct {
		name, item string
		forward    bool
	}{
		{"user stopped", `{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws_was": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00", "paused": "10-28 14:12", "pause_why": "用户叫停：先讨论不做"}`, false},
		{"stopped without reason", `{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws_was": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00", "paused": "10-28 14:12"}`, false},
		{"waiting on the user's answer", `{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws_was": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00", "paused": "10-28 14:12", "pause_why": "等待用户答复"}`, true},
		{"in work", `{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00"}`, true},
		{"older stopped item, newer one in work", `{"id": 3, "what": "旧活", "chat": "discord:chat1", "ws_was": "discord:ws1", "bound": "2026-10-28T01:00:00+00:00", "paused": "10-28 10:12", "pause_why": "用户叫停"}` + "\n" +
			`{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00"}`, true},
		{"another workspace's stopped item", `{"id": 3, "what": "旧活", "chat": "discord:chat1", "ws_was": "discord:ws2", "bound": "2026-10-28T06:05:47+00:00", "paused": "10-28 14:12", "pause_why": "用户叫停"}` + "\n" +
			`{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00"}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
			dir := t.TempDir()
			e.SetTeam(dir, "橘", false)
			if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(c.item+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.forwardWorkspaceExit(p, exitWSKey, "[ask] #4 背景：你让我做这件事。\n能不能开子任务\n要你做的：没有。\n我加的：无\n自验：设计稿已写好\n类别：权限确认")
			asks := len(p.sentTo("discord:chat1"))
			if c.forward && asks != 1 || !c.forward && asks != 0 {
				t.Fatalf("active ask forwarding = %d, forward=%v: %+v", asks, c.forward, p.out)
			}
			e.forwardWorkspaceExit(p, exitWSKey, "[report] #4 背景：你让我做这件事。\n已停手\n要你做的：没有。\n给你的：无\n我加的：无")
			if got := len(p.sentTo("discord:chat1")); got != asks {
				t.Fatalf("report posted before acceptance: %+v", p.out)
			}
			rec := e.heldReportFor(4)
			if c.forward {
				if rec == nil || !rec.Held {
					t.Fatalf("active report was not held: %+v", rec)
				}
				if response := verdictCall(t, e, 4, "pass", "逐条：已核实停手结果"); response.Code != 200 {
					t.Fatalf("pass: %d %s", response.Code, response.Body.String())
				}
			} else if rec != nil {
				t.Fatalf("stopped report was held: %+v", rec)
			}
			got := 0
			for _, s := range p.sentTo("discord:chat1") {
				if strings.HasPrefix(s, "📬「守卫」") || strings.HasPrefix(s, "③做完【守卫】") { // #1965: a released report reads ③做完
					got++
				}
			}
			if c.forward && got != 2 {
				t.Fatalf("forwarded %d of 2: %+v", got, p.out)
			}
			if !c.forward && got != 0 {
				t.Fatalf("stopped task still forwarded: %+v", p.out)
			}
		})
	}
}

func TestStoppedTaskCannotBeReleasedFromAnotherWorkspace(t *testing.T) {
	engine, _, platform := exitFixture(t, mapParent{"ws1": "chat1"})
	dir := t.TempDir()
	engine.SetTeam(dir, "橘", false)
	row := `{"id":4,"what":"守卫","chat":"discord:chat1","ws_was":"discord:ws2","bound":"2026-10-28T05:05:47+00:00","paused":"10-28 14:12","pause_why":"用户叫停"}`
	if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(row+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	engine.forwardWorkspaceExit(platform, exitWSKey, "[report] #4 背景：你让我做这件事。\n已停手\n要你做的：没有。\n给你的：无\n我加的：无")
	response := verdictCall(t, engine, 4, "pass", "逐条：已核实停手结果")
	if response.Code != 409 || !strings.Contains(response.Body.String(), "旧结果不能放行") || len(platform.sentTo("discord:chat1")) != 0 {
		t.Fatalf("stopped task release: %d %s, sent: %+v", response.Code, response.Body.String(), platform.out)
	}
}

// The first line's #id decides which task is judged (#775): the item bound to the workspace
// last was stopped by the user, while the reply is for another of its items, still in work.
func TestStoppedJudgedByHeadlineID(t *testing.T) {
	board := `{"id": 3, "what": "旧活", "chat": "discord:chat1", "ws": "discord:ws1", "bound": "2026-10-28T01:00:00+00:00"}` + "\n" +
		`{"id": 4, "what": "守卫", "chat": "discord:chat1", "ws_was": "discord:ws1", "bound": "2026-10-28T05:05:47+00:00", "paused": "10-28 14:12", "pause_why": "用户叫停"}`
	for _, c := range []struct {
		name, reply, head string
		forward           bool
	}{
		{"other task in work", "[report] #3 背景：你让我做这件事。\n旧活做完了\n要你做的：没有。\n给你的：无\n我加的：无", "③做完【旧活】", true},
		{"stopped task named", "[report] #4 背景：你让我做这件事。\n已停手\n要你做的：没有。\n给你的：无\n我加的：无", "③做完【守卫】", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
			dir := t.TempDir()
			e.SetTeam(dir, "橘", false)
			if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(board+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.forwardWorkspaceExit(p, exitWSKey, c.reply)
			if sent := p.sentTo("discord:chat1"); len(sent) != 0 {
				t.Fatalf("report posted before acceptance: %q", sent)
			}
			if c.forward {
				if rec := e.heldReportFor(3); rec == nil || !rec.Held {
					t.Fatalf("active report was not held: %+v", rec)
				}
				if response := verdictCall(t, e, 3, "pass", "逐条：旧活交付已核实"); response.Code != 200 {
					t.Fatalf("pass: %d %s", response.Code, response.Body.String())
				}
			} else if rec := e.heldReportFor(4); rec != nil {
				t.Fatalf("stopped report was held: %+v", rec)
			}
			got := 0
			for _, s := range p.sentTo("discord:chat1") {
				if strings.HasPrefix(s, c.head) {
					got++
				}
			}
			if c.forward != (got == 1) {
				t.Fatalf("forward=%v, got %d: %+v", c.forward, got, p.out)
			}
		})
	}
}
