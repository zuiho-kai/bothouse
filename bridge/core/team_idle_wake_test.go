package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #1972: a retry that fails on config (th exit 3: the recorded model is not in the list)
// stops the retries once — board wait-stop — instead of trying again every ten minutes.
func TestResumeWaitingExternalStopsOnConfigError(t *testing.T) {
	// Any other failure is tried again a minute later.
	for _, tc := range []struct {
		exit    string
		stopped bool
	}{{strconv.Itoa(thExitConfig), true}, {"1", false}} {
		e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
		t.Cleanup(e.cancel)
		e.SetDataDir(t.TempDir())
		lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
		if err := os.MkdirAll(lead, 0o700); err != nil {
			t.Fatal(err)
		}
		args := filepath.Join(t.TempDir(), "board-args")
		ws := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + ".th; done\necho 'th: 已附聊天原文' >&2\necho 'th: #5 的模型 保持现状 不能用：不在本项目的模型列表里' >&2\nexit " + tc.exit + "\n"
		board := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + args + "; done\n"
		if err := os.WriteFile(filepath.Join(lead, "th"), []byte(ws), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lead, "board"), []byte(board), 0o700); err != nil {
			t.Fatal(err)
		}
		e.SetTeam(t.TempDir(), "lead", true)
		it := teamTaskBoardItem{ID: 5, Chat: "room:main", Paused: "11-24 08:00", PauseWhy: team.WaitExternalWhy + "等 CI"}
		e.resumeWaitingExternal(it)
		argv, _ := os.ReadFile(args + ".th")
		if !strings.HasPrefix(string(argv), "again\n5\n到点重试：上次卡在「等 CI」") {
			t.Fatalf("th args = %q", argv)
		}
		waitExternalTried.Lock()
		fails := waitExternalTried.fails[waitExternalKey(e, it)]
		waitExternalTried.Unlock()
		if want := map[bool]int{true: 0, false: 1}[tc.stopped]; fails != want {
			t.Fatalf("exit %s: %d quick retries booked, want %d", tc.exit, fails, want)
		}
		raw, _ := os.ReadFile(args)
		got := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if !tc.stopped {
			if len(raw) != 0 {
				t.Fatalf("exit %s: board called %q, want no stop", tc.exit, got)
			}
			continue
		}
		if len(got) != 3 || got[0] != "wait-stop" || got[1] != "5" || got[2] != "#5 的模型 保持现状 不能用：不在本项目的模型列表里" {
			t.Fatalf("exit %s: board args = %q", tc.exit, got)
		}
	}
}

// #1972: the handback guard asks the bridge first. A workspace with a live background command is
// working (look again later); a paused or removed item needs no look; otherwise the lead is woken.
func TestGuardVerdict(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, What: "busy", Chat: "discord:chat", WS: "discord:ws1"},
		teamTaskBoardItem{ID: 2, What: "quiet", Chat: "discord:chat", WS: "discord:ws2"},
		teamTaskBoardItem{ID: 3, What: "paused", Chat: "discord:chat", Paused: "11-24 08:00", PauseWhy: "等主角色定"},
	)
	run := filepath.Join(e.backgroundRunsDir(), "1124-180000-build-1")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(run, "session"), []byte("discord:ws1\n"), 0o600)
	_ = os.WriteFile(filepath.Join(run, "pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	for id, want := range map[int]string{1: "busy", 2: "", 3: "done", 9: "done"} {
		job := &TimerJob{Guard: true, Description: "兜底 #" + strconv.Itoa(id) + "：工作区 30m 没交回就查"}
		if got := e.guardVerdict(job); got != want {
			t.Errorf("#%d: verdict %q, want %q", id, got, want)
		}
	}
	_ = time.Second
}

func TestGuardSkipsReturnedTaskWithStaleBoard(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	const chat, workspace = "cloud_web:room-1", "cloud_web:room-1000000"
	writeReviewBoard(t, e, teamTaskBoardItem{ID: 1, What: "Research", Chat: chat, WS: workspace})
	job := &TimerJob{Guard: true, SessionKey: chat, Description: "兜底 #1：工作区 30m 没交回就查"}
	for _, step := range []struct {
		state TeamTaskState
		want  string
	}{
		{TeamTaskDispatched, ""},
		{TeamTaskWorking, ""},
		{TeamTaskReturned, "done"},
		{TeamTaskClosed, "done"},
	} {
		teamWorkspaceStore.mu.Lock()
		_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: 1, To: step.state, WS: workspace, Chat: chat}, time.Now())
		teamWorkspaceStore.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if got := e.guardVerdict(job); got != step.want {
			t.Errorf("task %s with a stale board: verdict %q, want %q", step.state, got, step.want)
		}
	}
}
