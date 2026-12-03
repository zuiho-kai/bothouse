package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

// Run the installed CLI with the exact role env, then read it through the watcher.
func TestBackgroundRunUsesRoleDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bgrun is a POSIX collaboration helper")
	}
	if _, err := testutil.LookPathReal("python3"); err != nil {
		t.Skip("no real python3")
	}
	e := NewEngine("isolated", &stubAgent{}, nil, "", LangEnglish)
	data, _ := roleEnvFixture(t, e)
	cmd := exec.Command(filepath.Join(data, "collaboration", "runtime", "lead", "bgrun"), "watch-path", "5",
		"/bin/sh", "-c", "sleep 1; echo watcher-visible")
	cmd.Env = MergeEnv(os.Environ(), e.roleSessionEnv("test:workspace"))
	cmd.Env = MergeEnv(cmd.Env, []string{"HOME=" + t.TempDir(), "CC_BIN=/usr/bin/true"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bgrun: %v: %s", err, out)
	}
	run := e.watchBackgroundRun("test:workspace")
	if run == "" {
		t.Fatalf("watcher cannot see CLI run: %s", out)
	}
	dir := filepath.Join(e.backgroundRunsDir(), run)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if raw, err := os.ReadFile(filepath.Join(dir, "wake")); err == nil && strings.Contains(string(raw), "叫醒成功") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing wake receipt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "exit")); err != nil || strings.TrimSpace(string(raw)) != "0" {
		t.Fatalf("exit = %q, err = %v", raw, err)
	}
	if got := e.watchBackgroundRun("test:workspace"); got != "" {
		t.Fatalf("completed run still blocks watcher: %s", got)
	}
}

// Use the installed runner and its real role environment; only the external
// completion notification is replaced. Exercise both watch entries on its files.
func TestBackgroundRunWatchEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bgrun is a POSIX collaboration helper")
	}
	python, err := testutil.LookPathReal("python3")
	if err != nil {
		t.Skip("no real python3")
	}
	previous := watchCheckAfter()
	SetTeamWatchCheckAfter(time.Second)
	defer SetTeamWatchCheckAfter(previous)
	// #1972: a live run is running work however quiet; only the run its timeout ended lets the watch nudge.
	for _, tc := range []struct {
		name, timeout string
		output, idle  bool
	}{
		{"silent-unlimited", "0", false, false},
		{"output-long", "5", true, false},
		{"silent-timeout", "1", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _, p := exitFixture(t, nil)
			data, _ := roleEnvFixture(t, e)
			e.SetTeam(data, "isolated", true)
			e.markPlatformReady(p)
			e.handoffWatchOn.Store(true)
			if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", tc.name, 0); err != nil {
				t.Fatal(err)
			}
			stop := filepath.Join(data, "stop")
			program := "import os,sys,time\nwhile not os.path.exists(sys.argv[1]):\n if sys.argv[2] == 'true': print('progress', flush=True)\n time.sleep(0.05)\n"
			cmd := exec.Command(filepath.Join(data, "collaboration", "runtime", "lead", "bgrun"), tc.name, tc.timeout,
				python, "-u", "-c", program, stop, strconv.FormatBool(tc.output))
			cmd.Env = MergeEnv(os.Environ(), e.roleSessionEnv("discord:ws1"))
			cmd.Env = MergeEnv(cmd.Env, []string{"CC_BIN=/usr/bin/true"})
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("bgrun: %v: %s", err, out)
			}
			runs, err := os.ReadDir(e.backgroundRunsDir())
			if err != nil || len(runs) != 1 {
				t.Fatalf("run receipt: %v, %v", runs, err)
			}
			dir := filepath.Join(e.backgroundRunsDir(), runs[0].Name())
			defer func() {
				if err := os.WriteFile(stop, nil, 0o600); err != nil {
					t.Error(err)
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					if raw, err := os.ReadFile(filepath.Join(dir, "wake")); err == nil && strings.Count(string(raw), "叫醒成功") == 1 {
						break
					}
					if time.Now().After(deadline) {
						t.Error("missing single completion wake receipt")
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if e.watchBackgroundRun("discord:ws1") != "" {
					t.Error("completed command still suppresses watch")
				}
			}()
			// Cross the real configured progress window without faking log timestamps.
			time.Sleep(watchCheckAfter() + 200*time.Millisecond)
			w := newHandoffWatch(e)
			w.tick(time.Now())
			got := handoffsOf(e, "discord:ws1")[0]
			if got.Nudged != tc.idle {
				t.Fatalf("%s: nudged=%v", tc.name, got.Nudged)
			}
			wantNudges := 0
			if tc.idle {
				wantNudges = 1
			}
			if sent := p.sentTo("discord:ws1"); len(sent) != wantNudges {
				t.Fatalf("output=%v: workspace messages=%v", tc.output, sent)
			}
			got.Idle.Ended = time.Now()
			e.updateIdle(idleAssignment{"discord:ws1", got, false}, func(row *TeamHandoff) { row.Idle = got.Idle })
			e.fireIdleWake(idleAssignment{"discord:ws1", got, false})
			idle := handoffsOf(e, "discord:ws1")[0].Idle
			if (idle.Wakes == 0) == tc.idle {
				t.Fatalf("%s: idle=%+v", tc.name, idle)
			}
			if tc.name == "silent-timeout" {
				if raw, err := os.ReadFile(filepath.Join(dir, "exit")); err != nil || strings.TrimSpace(string(raw)) != "142" {
					t.Fatalf("timeout receipt: %q, %v", raw, err)
				}
			}
			t.Logf("installed bgrun %s: periodic nudge=%v idle wakes=%d", tc.name, got.Nudged, idle.Wakes)
		})
	}
}

// #2231: a live run whose output stalled is not running work for the watch. The real bgrun marks
// it (window shortened to a second); from then the watcher no longer reports it.
// #2300: bgrun also wakes the session about the stall, and that wake is what separates a stall
// from a wait; the watcher keeps reporting the run only for watchStalledGrace after the marker.
func TestBackgroundRunStalledIsNotProgress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bgrun is a POSIX collaboration helper")
	}
	if _, err := testutil.LookPathReal("python3"); err != nil {
		t.Skip("no real python3")
	}
	e := NewEngine("isolated", &stubAgent{}, nil, "", LangEnglish)
	data, _ := roleEnvFixture(t, e)
	cmd := exec.Command(filepath.Join(data, "collaboration", "runtime", "lead", "bgrun"), "stall", "20",
		"/bin/sh", "-c", "echo start; sleep 8")
	cmd.Env = MergeEnv(os.Environ(), e.roleSessionEnv("test:workspace"))
	cmd.Env = MergeEnv(cmd.Env, []string{"HOME=" + t.TempDir(), "CC_BIN=/usr/bin/true", "BGRUN_STALL_SECS=1"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bgrun: %v: %s", err, out)
	}
	run := e.watchBackgroundRun("test:workspace")
	if run == "" {
		t.Fatalf("watcher cannot see the fresh run: %s", out)
	}
	t.Cleanup(func() {
		watchStalledGrace = 30 * time.Minute
	})
	t.Cleanup(func() {
		if raw, err := os.ReadFile(filepath.Join(e.backgroundRunsDir(), run, "pid")); err == nil {
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); pid > 0 {
				if p, err := os.FindProcess(pid); err == nil {
					_ = p.Kill() // the sleeping child ends on its own within seconds
				}
			}
		}
	})
	deadline := time.Now().Add(6 * time.Second)
	stalledPath := filepath.Join(e.backgroundRunsDir(), run, "stalled")
	wakePath := filepath.Join(e.backgroundRunsDir(), run, "wake")
	for {
		_, stalledErr := os.Stat(stalledPath)
		wake, _ := os.ReadFile(wakePath)
		if stalledErr == nil && strings.Contains(string(wake), "叫醒成功") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the run was never marked stalled and woken")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := e.watchBackgroundRun("test:workspace"); got != run {
		t.Fatalf("a stalled run bgrun already woke the session about is a wait, got %q", got)
	}
	watchStalledGrace = time.Second
	deadline = time.Now().Add(6 * time.Second)
	for e.watchBackgroundRun("test:workspace") != "" {
		if time.Now().After(deadline) {
			t.Fatal("a run with no output for the whole window still counts as progress")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(e.backgroundRunsDir(), run, "exit")); err == nil {
		t.Fatal("the run ended before the stall was observed")
	}
}

// #2300: a stalled run is a wait while its process is alive and bgrun's stall wake reached the
// session (the run ends with another wake); without that wake, once the grace is over, or with
// the process gone it stays a stall.
func TestBackgroundRunStalledWait(t *testing.T) {
	self := itoa(os.Getpid())
	now := time.Now()
	cases := []struct {
		name string
		pid  string
		wake string
		age  time.Duration
		live bool
	}{
		{"waiting", self, "Timer created: 1\n叫醒成功（第 1 次）\n", 5 * time.Minute, true},
		{"grace over", self, "Timer created: 1\n叫醒成功（第 1 次）\n", watchStalledGrace + time.Minute, false},
		{"nobody woken", self, "Timer created: 1\n叫醒失败 3 次\n", 5 * time.Minute, false},
		{"no wake record", self, "", 5 * time.Minute, false},
		{"process gone", deadTestPID, "Timer created: 1\n叫醒成功（第 1 次）\n", 5 * time.Minute, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine("isolated", &stubAgent{}, nil, "", LangEnglish)
			e.SetDataDir(t.TempDir())
			d := filepath.Join(e.backgroundRunsDir(), "run")
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			writeRunArtifact(t, d, "session", "test:workspace\n", now)
			writeRunArtifact(t, d, "pid", tc.pid+"\n", now)
			writeRunArtifact(t, d, "stalled", "log did not grow\n", now.Add(-tc.age))
			if tc.wake != "" {
				writeRunArtifact(t, d, "wake", tc.wake, now)
			}
			got := e.watchBackgroundRun("test:workspace")
			if tc.live && got != "run" {
				t.Fatalf("a woken, live, stalled run is a wait, got %q", got)
			}
			if !tc.live && got != "" {
				t.Fatalf("a stalled run must not count as progress, got %q", got)
			}
		})
	}
}
