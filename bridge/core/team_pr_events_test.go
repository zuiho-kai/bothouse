package core

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #1855: a report that waits outside is parked with the pull requests it links.
func TestPullRequestLinksOfReport(t *testing.T) {
	body := "[report] 改好推了 https://github.com/InferMatrixLab/InferRSI/pull/544 。\n等外部：等审核人复审（https://github.com/InferMatrixLab/InferRSI/pull/544#issuecomment-1）\n再看：1h"
	if got, want := team.PullRequestLinks(body), []string{"https://github.com/InferMatrixLab/InferRSI/pull/544"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("links %v, want %v", got, want)
	}
	if got := team.PullRequestLinks("等外部：GPU 全占"); len(got) != 0 {
		t.Fatalf("links %v, want none", got)
	}
}

// #1855: the pull request check runs only for a board with a 「等外部」 item that watches one, and an item
// it woke (wait_until now, pr_news) is handed back with every new thing and its link.
func TestPREventsWakeWaitingTask(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	now := time.Now()
	calls := 0
	origCheck := prEventsFn
	prEventsFn = func(_ *Engine, _ string) ([]byte, error) { calls++; return nil, nil }
	t.Cleanup(func() { prEventsFn = origCheck })
	origRed := mainRedFn
	mainRedFn = func(_ *Engine) ([]byte, error) { return nil, nil }
	t.Cleanup(func() { mainRedFn = origRed })
	w := newHandoffWatch(e)
	w.engines = func() []*Engine { return []*Engine{e} }

	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, What: "gpu", Chat: "room:main", Paused: "11-21 18:00", PauseWhy: team.WaitExternalWhy + "GPU 全占", WaitUntil: now.Add(time.Hour).Unix()},
		teamTaskBoardItem{ID: 2, What: "running", Chat: "room:main", WS: "room:ws1", WatchPR: []string{"https://github.com/o/r/pull/7"}},
	)
	w.checkPREvents()
	if calls != 0 {
		t.Fatalf("checked GitHub %d times with nothing watching a pull request", calls)
	}

	news := []string{"新评论（amy）：https://github.com/o/r/pull/7#issuecomment-2"}
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 3, What: "pr", Chat: "room:main", Paused: "11-21 18:00", PausedAt: "a", PauseWhy: team.WaitExternalWhy + "等复审", WaitUntil: now.Add(time.Hour).Unix(), WatchPR: []string{"https://github.com/o/r/pull/7"}},
	)
	w.checkPREvents()
	if calls != 1 {
		t.Fatalf("checked GitHub %d times, want 1", calls)
	}
	var got []teamTaskBoardItem
	origResume := resumeWaitingExternalFn
	resumeWaitingExternalFn = func(_ *Engine, it teamTaskBoardItem) { got = append(got, it) }
	t.Cleanup(func() { resumeWaitingExternalFn = origResume })
	w.retryWaitingExternal(now)
	if len(got) != 0 {
		t.Fatalf("handed back before its time with no news: %+v", got)
	}
	// board.py pr-events found a comment: wait_until is now, pr_news has the line.
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 3, What: "pr", Chat: "room:main", Paused: "11-21 18:00", PausedAt: "a", PauseWhy: team.WaitExternalWhy + "等复审", WaitUntil: now.Unix(), WatchPR: []string{"https://github.com/o/r/pull/7"}, PRNews: news},
	)
	w.retryWaitingExternal(now)
	if len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("handed back %+v, want #3", got)
	}
	if note := prNewsNote(got[0].PRNews); !strings.Contains(note, news[0]) {
		t.Fatalf("hand-back note lacks the comment link: %s", note)
	}
	// parked again inside the retry gap of that hand-back, then woken again: a new pause is tried at once
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 3, What: "pr", Chat: "room:main", Paused: "11-21 18:05", PausedAt: "b", PauseWhy: team.WaitExternalWhy + "等复审", WaitUntil: now.Unix(), WatchPR: []string{"https://github.com/o/r/pull/7"}, PRNews: news},
	)
	w.retryWaitingExternal(now.Add(time.Minute))
	if len(got) != 2 {
		t.Fatalf("a second pause woken inside the retry gap was not handed back: %d", len(got))
	}
}

// #2527: `board main-red` names the task whose merge turned the main line red; the watch wakes it the way
// the line says (forward into a live workspace, resume a done one) and ignores everything else it prints.
func TestMainRedWakesTheBreakingTask(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	origRed, origWake := mainRedFn, mainRedWakeFn
	t.Cleanup(func() { mainRedFn, mainRedWakeFn = origRed, origWake })
	mainRedFn = func(_ *Engine) ([]byte, error) {
		return []byte("main-red: o/r develop 红了，这块板上没有对应的活，没叫人\n" +
			"wake\t2515\troom:main\tresume\t你合进 o/r 的 develop 的合并请求在主线上检查失败了\n" +
			"wake\t2503\troom:two\tforward\t另一件\n"), nil
	}
	type call struct {
		chat, how string
		id        int
		note      string
	}
	var got []call
	mainRedWakeFn = func(_ *Engine, chat, how string, id int, note string) ([]byte, error) {
		got = append(got, call{chat, how, id, note})
		return nil, nil
	}
	w := newHandoffWatch(e)
	w.engines = func() []*Engine { return []*Engine{e} }
	w.checkPREvents()
	if len(got) != 2 || got[0] != (call{"room:main", "resume", 2515, "你合进 o/r 的 develop 的合并请求在主线上检查失败了"}) ||
		got[1].how != "forward" || got[1].id != 2503 {
		t.Fatalf("woke %+v", got)
	}
}

// The command line the watch builds for a main-line-red wake: a task still at work gets the note through
// `th say <id> "<note>"`, one that left its workspace is resumed by ws-handoff --resume.
func TestMainRedWakeCommandLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stand-in")
	}
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
	if err := os.MkdirAll(lead, 0o700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(t.TempDir(), "args")
	for _, name := range []string{"th", "ws-handoff", "ws-forward"} {
		script := "#!/bin/sh\nprintf '%s\\n' " + name + " >> " + args + "\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + "; done\n"
		if err := os.WriteFile(filepath.Join(lead, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for how, want := range map[string]string{
		"forward": "th|say|2503|主线红了",
		"resume":  "ws-handoff|--resume|2503|主线红了",
	} {
		_ = os.Remove(args)
		if out, err := mainRedWakeFn(e, "room:two", how, 2503, "主线红了"); err != nil {
			t.Fatalf("%s: %v %s", how, err, out)
		}
		raw, _ := os.ReadFile(args)
		if got := strings.Join(strings.Split(strings.TrimSpace(string(raw)), "\n"), "|"); got != want {
			t.Errorf("%s: argv = %q, want %q", how, got, want)
		}
	}
}
