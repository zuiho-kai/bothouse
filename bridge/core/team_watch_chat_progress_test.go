package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWatchChatProgressText(t *testing.T) {
	at := time.Date(2026, 12, 7, 17, 3, 0, 0, time.Local)
	now := at.Add(45 * time.Minute)
	h := TeamHandoff{Board: 2452, Name: "工作区5", Title: "昇腾真机合测", At: at}
	got := watchChatProgressText(h, "后台在跑 fin2452，日志末行：ok 12/40", now.Add(-2*time.Minute), watchProgressReal, false, now.Add(-10*time.Minute), now)
	for _, want := range []string{"#2452", "工作区5", "已做 45 分钟", "做到哪：后台在跑 fin2452，日志末行：ok 12/40（2 分钟前）", "卡在哪：没卡"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if got := watchChatProgressText(h, "x", now, watchProgressReal, true, now, now); !strings.Contains(got, "在等后台命令跑完") {
		t.Fatalf("background: %q", got)
	}
}

// 修法第 5 条: 做到哪 comes from a background command (name + last log line), else the task post's
// newest line, else a branch push — never from the turn's last words; none → nothing to post.
func TestWorkspaceNewsSources(t *testing.T) {
	e := newTestEngine()
	e.dataDir = t.TempDir()
	w := newHandoffWatch(e)
	key := "discord:ws-news-2524"
	since := time.Now().Add(-10 * time.Minute)
	h := TeamHandoff{Board: 92524}

	if text, _ := w.workspaceNews(key, h, since); text != "" {
		t.Fatalf("nothing happened, got %q", text)
	}

	noteTaskPost(taskPostBoardKey(92524), "\n已合 PR 2813，正在装线上\n第二行")
	if text, _ := w.workspaceNews(key, h, since); text != "任务帖最新一条：已合 PR 2813，正在装线上" {
		t.Fatalf("task post: %q", text)
	}
	if text, _ := w.workspaceNews(key, h, time.Now().Add(time.Minute)); text != "" {
		t.Fatalf("a post before the window is old news: %q", text)
	}

	run := filepath.Join(e.backgroundRunsDir(), "1207-200835-fin2524-"+strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"session": key + ":u1", "pid": strconv.Itoa(os.Getpid()), "cmd": "go test ./core", "log": "=== RUN A\n--- PASS: A (0.1s)\n\n"} {
		if err := os.WriteFile(filepath.Join(run, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if text, _ := w.workspaceNews(key, h, since); text != "后台在跑 fin2524，日志末行：--- PASS: A (0.1s)" {
		t.Fatalf("background run: %q", text)
	}
}

func TestBgrunName(t *testing.T) {
	for run, want := range map[string]string{"1207-200835-sidecar-t1b-12944": "sidecar-t1b", "odd": "odd"} {
		if got := bgrunName(run); got != want {
			t.Fatalf("%s: %q", run, got)
		}
	}
}

// 修法第 1 条: the progress post obeys the switch and the chat's level even while [proactive]
// enabled is off (live 12-07: level 关 and the posts went on).
func TestHoldProgressSwitchAndLevel(t *testing.T) {
	e := newTestEngine()
	o := newProactiveOutbox()
	o.levelsPath = filepath.Join(t.TempDir(), "levels.json")
	e.proactive = o
	chat := "discord:1183801673097957449"
	if why := e.holdProgress(chat); why == "" {
		t.Fatal("off by default")
	}
	e.SetProactiveProgress(true)
	if why := e.holdProgress(chat); why != "" {
		t.Fatalf("on, level 正常: %q", why)
	}
	for _, lv := range []string{proactiveLevelOff, proactiveLevelLow} {
		if _, err := o.setLevel(chat, lv); err != nil {
			t.Fatal(err)
		}
		if why := e.holdProgress(chat); why == "" {
			t.Fatalf("level %s must hold the post", lv)
		}
	}
	if _, err := o.setLevel(chat, proactiveLevelNormal); err != nil {
		t.Fatal(err)
	}
	e.SetProactiveOutbox(true, true) // control on: the chat budget counts too
	for i := 0; i < proactiveCapBurst; i++ {
		if why := e.holdProgress(chat); why != "" {
			t.Fatalf("post %d: %q", i+1, why)
		}
	}
	if why := e.holdProgress(chat); why == "" {
		t.Fatal("budget spent: the next post is held")
	}
}

// 修法第 1 条兜底: a post the bridge sends to a task's chat on its own (sendOwner) goes through the
// door, except the one-off event notices listed here. A new timed post that calls sendOwner directly
// fails this test (on 12-07 the progress line did, and nothing could stop it but a deploy).
func TestTimedChatPostsGoThroughDoor(t *testing.T) {
	events := map[string]string{
		"sendProgress":       "the door itself (holdProgress before send)",
		"check":              "parked / park failed: once per handoff",
		"escalateIdle":       "idle escalation: once per handoff",
		"autoResume":         "auto resumed: once per event",
		"reassignFailedWork": "failed work reassigned: once per event",
	}
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	sawDoor := false
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "sendOwner":
					if _, ok := events[fn.Name.Name]; !ok {
						t.Errorf("%s: %s posts to the task's chat with sendOwner, not through sendProgress (the proactive door)", fset.Position(call.Pos()), fn.Name.Name)
					}
				case "holdProgress":
					if fn.Name.Name == "sendProgress" {
						sawDoor = true
					}
				}
				return true
			})
		}
	}
	if !sawDoor {
		t.Error("sendProgress no longer asks holdProgress")
	}
}

func TestProgressNewWords(t *testing.T) {
	dir := t.TempDir()
	if !progressNewWords(dir, 2503, true, "新版已上线") {
		t.Fatal("first words are new")
	}
	if progressNewWords(dir, 2503, true, "新版已上线") {
		t.Fatal("the same words again must be skipped")
	}
	if !progressNewWords(dir, 2503, true, "在看日志") || !progressNewWords(dir, 2515, true, "新版已上线") {
		t.Fatal("changed words, or another board, are new")
	}
	if !progressNewWords(dir, 2503, false, "在看日志") {
		t.Fatal("held lines are tracked apart from posted ones")
	}
}
