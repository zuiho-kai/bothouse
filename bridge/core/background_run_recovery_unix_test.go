//go:build !windows

package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestRecoverBackgroundRuns_EndToEndWithRealBgrun(t *testing.T) {
	if _, err := testutil.LookPathReal("python3"); err != nil {
		t.Skip("no real python3")
	}

	e, ag, p := exitFixture(t, nil)
	data, _ := roleEnvFixture(t, e)
	e.markPlatformReady(p)

	// Simulate a bridge binary whose timer call blocks waiting on api.sock during restart.
	fakeBridge := filepath.Join(t.TempDir(), "bothouse-blocking")
	if err := os.WriteFile(fakeBridge, []byte("#!/bin/sh\necho 'bothouse is not answering on /tmp/api.sock (restarting?); waiting up to 30s for it' >&2\nexec /bin/sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(filepath.Join(data, "collaboration", "runtime", "lead", "bgrun"), "e2e-kill", "30",
		"/bin/sh", "-c", "echo started; exec /bin/sleep 30")
	cmd.Env = MergeEnv(os.Environ(), e.roleSessionEnv("discord:ws-e2e"))
	cmd.Env = MergeEnv(cmd.Env, []string{"HOME=" + t.TempDir(), "CC_BIN=" + fakeBridge})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bgrun: %v: %s", err, out)
	}

	run := e.watchBackgroundRun("discord:ws-e2e")
	if run == "" {
		t.Fatalf("watcher did not see live bgrun: %s", out)
	}
	runDir := filepath.Join(e.backgroundRunsDir(), run)
	pidRaw, err := os.ReadFile(filepath.Join(runDir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	supPID, err := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	if err != nil || supPID <= 0 {
		t.Fatalf("invalid supervisor pid: %q", pidRaw)
	}

	// Deliver SIGTERM (bridge stopping), wait for exit=143 and blocking wake, then SIGKILL (launchd ExitTimeOut).
	if err := syscall.Kill(supPID, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		wakeBytes, _ := os.ReadFile(filepath.Join(runDir, "wake"))
		exitBytes, err := os.ReadFile(filepath.Join(runDir, "exit"))
		if err == nil && strings.TrimSpace(string(exitBytes)) == "143" && strings.Contains(string(wakeBytes), "waiting up to 30s") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for on_term exit/wake: exit=%q wake=%q", exitBytes, wakeBytes)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(-supPID, syscall.SIGKILL)
	_ = syscall.Kill(supPID, syscall.SIGKILL)
	for processAlive(supPID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	// Simulate bridge restart: TimerScheduler starts on the same dataDir and delivers the recovered wake.
	store, err := NewTimerStore(data)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine(e.name, e)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	select {
	case prompt := <-ag.session.prompts:
		if !strings.Contains(prompt, "运行号 "+run) || !strings.Contains(prompt, "退出码 143") {
			t.Fatalf("unexpected recovered prompt: %s", prompt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restarted bridge did not wake session with recovered bgrun result")
	}
}
