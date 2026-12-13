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

	"github.com/chenhg5/cc-connect/core/team"
)

func TestWatchChatProgressText(t *testing.T) {
	at := time.Date(2026, 12, 7, 17, 3, 0, 0, time.Local)
	now := at.Add(45 * time.Minute)
	h := TeamHandoff{Board: 2452, Name: "工作区5", Title: "昇腾真机合测", At: at}
	got := watchChatProgressText(h, "后台在跑 fin2452，日志末行：ok 12/40", now.Add(-2*time.Minute), watchProgressReal, false, "", now.Add(-10*time.Minute), now)
	for _, want := range []string{"#2452", "工作区5", "已做 45 分钟", "做到哪：后台在跑 fin2452，日志末行：ok 12/40（2 分钟前）", "卡在哪：没卡"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if got := watchChatProgressText(h, "x", now, watchProgressReal, true, "", now, now); !strings.Contains(got, "在等后台命令跑完") {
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

	now := time.Now()
	if text, _, _ := w.workspaceNews(key, h, since, now); text != "" {
		t.Fatalf("nothing happened, got %q", text)
	}

	noteTaskPost(taskPostBoardKey(92524), "\n已合 PR 2813，正在装线上\n第二行")
	if text, _, _ := w.workspaceNews(key, h, since, now); text != "已合 PR 2813，正在装线上" {
		t.Fatalf("task post: %q", text)
	}
	if text, _, _ := w.workspaceNews(key, h, now.Add(time.Minute), now); text != "" {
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
	// the workspace's own words come first, the command after; the log line is never shown
	text, _, _ := w.workspaceNews(key, h, since, now)
	if !strings.HasPrefix(text, "已合 PR 2813，正在装线上（不到 1 分钟前）。后台在跑 fin2524") {
		t.Fatalf("background run: %q", text)
	}
	if strings.Contains(text, "PASS") {
		t.Fatalf("raw log line leaked: %q", text)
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
	sawInternalProgress := false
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
				case "Info":
					if fn.Name.Name == "sendProgress" {
						sawInternalProgress = true
					}
				}
				if fn.Name.Name == "sendProgress" || fn.Name.Name == "autoResume" || fn.Name.Name == "notifyResumeOwnerChat" {
					if sel.Sel.Name == "sendOwner" || sel.Sel.Name == "sendNotice" || sel.Sel.Name == "Send" {
						t.Errorf("%s: %s sends routine progress to chat", fset.Position(call.Pos()), fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	if !sawInternalProgress {
		t.Error("sendProgress must retain an internal progress record")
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

func writeBgRun(t *testing.T, e *Engine, key, name, cmdAge, log string) {
	t.Helper()
	run := filepath.Join(e.backgroundRunsDir(), "1207-200835-"+name+"-"+strconv.Itoa(os.Getpid()))
	if err := os.MkdirAll(run, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, body := range map[string]string{"session": key + ":u1", "pid": strconv.Itoa(os.Getpid()), "cmd": "x", "log": log} {
		if err := os.WriteFile(filepath.Join(run, n), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d, _ := time.ParseDuration(cmdAge)
	old := time.Now().Add(-d)
	if err := os.Chtimes(filepath.Join(run, "cmd"), old, old); err != nil {
		t.Fatal(err)
	}
}

// 修法 1: a live background command no longer puts its raw last log line into 做到哪. The workspace's
// own words first, then 「后台在跑 <名>（已跑 N 分钟）」; without words only the latter.
func TestBackgroundNewsHidesRawLog(t *testing.T) {
	e := newTestEngine()
	e.dataDir = t.TempDir()
	w := newHandoffWatch(e)
	key := "discord:ws-news-bg1"
	h := TeamHandoff{Board: 92601}
	now := time.Now()
	writeBgRun(t, e, key, "run-a3", "7m30s", "[chrome_driver +5.1m] DevEnv id=2129564011072655360 status=stopped\n")

	text, at, stuck := w.workspaceNews(key, h, now.Add(-10*time.Minute), now)
	if text != "后台在跑 run-a3（已跑 7 分钟）" || !at.IsZero() || stuck != "" {
		t.Fatalf("no words: %q %v %q", text, at, stuck)
	}

	taskPosts.Lock()
	taskPosts.m[taskPostBoardKey(92601)] = sessionWords{Text: "退出那半已复现，在查打开那半", At: now.Add(-3 * time.Minute)}
	taskPosts.Unlock()
	text, _, _ = w.workspaceNews(key, h, now.Add(-10*time.Minute), now)
	if want := "退出那半已复现，在查打开那半（3 分钟前）。后台在跑 run-a3（已跑 7 分钟）"; text != want {
		t.Fatalf("with words: %q", text)
	}
	if strings.Contains(text, "日志末行") || strings.Contains(text, "DevEnv") {
		t.Fatalf("raw log: %q", text)
	}
}

// 修法 1: a stalled command is said in 卡在哪 in plain words.
func TestBackgroundStalledSaidInStuck(t *testing.T) {
	e := newTestEngine()
	e.dataDir = t.TempDir()
	w := newHandoffWatch(e)
	key := "discord:ws-news-bg2"
	now := time.Now()
	writeBgRun(t, e, key, "wait2521d", "6m30s", "x\n[bgrun] 疑似卡住：已跑 5 分钟，最近 5 分钟日志一点没长，已叫醒发起的会话\n")
	text, at, stuck := w.workspaceNews(key, TeamHandoff{Board: 92602}, now.Add(-10*time.Minute), now)
	if stuck != "后台命令 wait2521d 5 分钟没有新输出" || strings.Contains(text, "疑似卡住") {
		t.Fatalf("%q / %q", text, stuck)
	}
	h := TeamHandoff{Board: 92602, Name: "工作区3", At: now.Add(-40 * time.Minute)}
	msg := watchChatProgressText(h, text, at, watchProgressReal, true, stuck, now.Add(-10*time.Minute), now)
	if !strings.Contains(msg, "卡在哪：后台命令 wait2521d 5 分钟没有新输出") || strings.Contains(msg, "在等后台命令跑完") {
		t.Fatalf("%q", msg)
	}
}

// 修法 3: words older than progressSaidMaxAge (30 minutes) are not shown; with no command and no
// newer words nothing is posted; a command alone still is.
func TestSaidNewsTooOld(t *testing.T) {
	e := newTestEngine()
	e.dataDir = t.TempDir()
	w := newHandoffWatch(e)
	key := "discord:ws-news-old"
	h := TeamHandoff{Board: 92603}
	now := time.Now()
	taskPosts.Lock()
	taskPosts.m[taskPostBoardKey(92603)] = sessionWords{Text: "旧话", At: now.Add(-31 * time.Minute)}
	taskPosts.Unlock()
	if text, _, _ := w.workspaceNews(key, h, now.Add(-2*time.Hour), now); text != "" {
		t.Fatalf("31 minutes old must not be posted: %q", text)
	}
	taskPosts.Lock()
	taskPosts.m[taskPostBoardKey(92603)] = sessionWords{Text: "新话", At: now.Add(-29 * time.Minute)}
	taskPosts.Unlock()
	if text, _, _ := w.workspaceNews(key, h, now.Add(-2*time.Hour), now); !strings.HasPrefix(text, "新话") {
		t.Fatalf("29 minutes old is fine: %q", text)
	}
	// old words + live command: the command alone
	taskPosts.Lock()
	taskPosts.m[taskPostBoardKey(92603)] = sessionWords{Text: "旧话", At: now.Add(-117 * time.Minute)}
	taskPosts.Unlock()
	writeBgRun(t, e, key, "jw2507e", "20m30s", "2026-12-07 21:57:47.011 INFO x\n")
	if text, _, _ := w.workspaceNews(key, h, now.Add(-2*time.Hour), now); text != "后台在跑 jw2507e（已跑 20 分钟）" {
		t.Fatalf("%q", text)
	}
}

// 修法 2: time numbers do not make new words.
func TestProgressWordsKeyIgnoresTimeNumbers(t *testing.T) {
	a := "在查（3 分钟前）。后台在跑 r8e（已跑 7 分钟）"
	b := "在查（13 分钟前）。后台在跑 r8e（已跑 1 小时 7 分钟）"
	c := "在查（不到 1 分钟前）。后台在跑 r8e（已跑 7 分钟）"
	if progressWordsKey(a) != progressWordsKey(b) || progressWordsKey(a) != progressWordsKey(c) {
		t.Fatalf("%q %q %q", progressWordsKey(a), progressWordsKey(b), progressWordsKey(c))
	}
	if progressWordsKey(a) == progressWordsKey("改好了。后台在跑 r8e（已跑 7 分钟）") {
		t.Fatal("different words must differ")
	}
	dir := t.TempDir()
	if !progressNewWords(dir, 1, true, progressWordsKey(a)) || progressNewWords(dir, 1, true, progressWordsKey(b)) {
		t.Fatal("second post with only the numbers changed must be held")
	}
}

// The 做到哪 words are the workspace's own: the bridge's restart notice is skipped for the earlier
// human line.
func TestTaskPostWordsSkipNotice(t *testing.T) {
	line := "停点 12-08 00:55（Claude二号）：已改成长期占卡"
	if got := taskPostWords(turnResumeNotice); got != "" {
		t.Fatalf("notice: %q", got)
	}
	if got := taskPostWords("📝 别的话没有标记"); got != "📝 别的话没有标记" {
		t.Fatalf("no mark: %q", got)
	}

	e := newTestEngine()
	e.dataDir = t.TempDir()
	w := newHandoffWatch(e)
	key := "discord:ws-news-2856b"
	h := TeamHandoff{Board: 92856}
	now := time.Now()
	since := now.Add(-10 * time.Minute)
	taskPosts.Lock()
	taskPosts.m[taskPostBoardKey(92856)] = sessionWords{Text: line, At: now.Add(-5 * time.Minute)}
	taskPosts.Unlock()
	noteTaskPost(taskPostBoardKey(92856), turnResumeNotice) // newer, but the bridge's own
	text, at, _ := w.workspaceNews(key, h, since, now)
	if text != line || at.IsZero() {
		t.Fatalf("earlier human line: %q %v", text, at)
	}
	msg := watchChatProgressText(h, text, at, watchProgressReal, false, "", since, now)
	if strings.Contains(msg, "任务帖最新一条") || strings.Contains(msg, "没报到聊天频道") || strings.Contains(msg, "重启打断") {
		t.Fatalf("%q", msg)
	}

	// only the notice: nothing to say
	taskPosts.Lock()
	delete(taskPosts.m, taskPostBoardKey(92857))
	taskPosts.Unlock()
	noteTaskPost(taskPostBoardKey(92857), turnResumeNotice)
	if text, _, _ := w.workspaceNews(key, TeamHandoff{Board: 92857}, since, now); text != "" {
		t.Fatalf("only the notice: %q", text)
	}
}

// 12-08 #2542: a live bgrun command kept the watch renewing after the task was handed back and
// accepted, and every renewal posted 「⏳ 进度 … 在往下做」. Only a task in work here gets the line.
func TestChatProgressOnlyWhileTaskInWork(t *testing.T) {
	e, _, p := exitFixture(t, nil)
	data, _ := roleEnvFixture(t, e)
	e.SetTeam(data, "isolated", true)
	e.markPlatformReady(p)
	e.SetProactiveProgress(true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "long build", 2542); err != nil {
		t.Fatal(err)
	}
	boardLine := `{"id":2542,"what":"long build","short":"long build","status":"进行中","who":"工作区1","chat":"discord:chatA","sk":"discord:chatA"}` + "\n"
	if err := os.WriteFile(filepath.Join(e.team.dir, team.TaskBoardFile), []byte(boardLine), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.backgroundRunsDir(), "guard2542-min")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRunArtifact(t, dir, "session", "discord:ws1\n", time.Time{})
	writeRunArtifact(t, dir, "pid", itoa(os.Getpid())+"\n", time.Time{})
	writeRunArtifact(t, dir, "cmd", "sleep 1000\n", time.Now())

	w := newHandoffWatch(e)
	h := handoffsOf(e, "discord:ws1")[0]
	now := time.Now()
	w.postChatProgress(p, "discord:ws1", h, watchProgressReal, true, now.Add(-10*time.Minute), now)
	if len(p.sentTo("discord:chatA")) != 0 {
		t.Fatalf("task in work: routine progress reached chat: %v", p.sentTo("discord:chatA"))
	}
	for i, to := range []TeamTaskState{TeamTaskReturned, TeamTaskClosed} {
		teamWorkspaceStore.mu.Lock()
		_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: 2542, To: to, WS: "discord:ws1", Chat: "discord:chatA", By: "test"}, now)
		teamWorkspaceStore.mu.Unlock()
		if err != nil {
			t.Fatalf("%s: %v", to, err)
		}
		// A new run name each round: the same words as the last line would be held anyway.
		d2 := filepath.Join(e.backgroundRunsDir(), "guard2542-"+string(to))
		if err := os.MkdirAll(d2, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRunArtifact(t, d2, "session", "discord:ws1\n", time.Time{})
		writeRunArtifact(t, d2, "pid", itoa(os.Getpid())+"\n", time.Time{})
		writeRunArtifact(t, d2, "cmd", "sleep 1000\n", time.Now().Add(time.Duration(i+1)*time.Hour))
		w.postChatProgress(p, "discord:ws1", h, watchProgressReal, true, now.Add(-10*time.Minute), now.Add(time.Duration(i+1)*time.Hour))
		if n := len(p.sentTo("discord:chatA")); n != 0 {
			t.Fatalf("task %s: progress still posted (%d posts)", to, n)
		}
	}
}
