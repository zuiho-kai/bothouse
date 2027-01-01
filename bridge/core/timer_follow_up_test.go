package core

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFollowUpTimerDelivery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("later-fire uses a POSIX shell")
	}
	engine := newTestEngine()
	engine.i18n.SetLang(LangAuto)
	for _, test := range []struct {
		name    string
		command string
		want    string
	}{
		{"scheduled", "exit 0", ""},
		{"legacy", "echo 'Error: anti-spin guard: private details' >&2; exit 0", "排得太密"},
		{"limited", "exit 75", "排得太密"},
		{"failure", "echo 'private details' >&2; exit 1", "检查提醒"},
	} {
		t.Run(test.name, func(t *testing.T) {
			platform := &stubPlatformEngine{n: "test"}
			job := &TimerJob{Description: "到点回来看 #42 private details", Exec: "helper=/internal/later-fire; " + test.command}
			err := engine.executeTimerShell(platform, "chat", job)
			sent := platform.getSent()
			if test.want == "" {
				if err != nil || len(sent) != 0 {
					t.Fatalf("scheduled: err=%v sent=%q", err, sent)
				}
				return
			}
			if err == nil || len(sent) != 1 || !strings.Contains(sent[0], "#42") || !strings.Contains(sent[0], test.want) {
				t.Fatalf("failed follow-up: err=%v sent=%q", err, sent)
			}
			for _, forbidden := range []string{"✅", "private", "later-fire", "anti-spin", "exit code"} {
				if strings.Contains(sent[0], forbidden) {
					t.Fatalf("unexpected output: %q", sent[0])
				}
			}
		})
	}
}

func TestExecuteTimerShellPassesDataDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell")
	}
	t.Setenv("BOTHOUSE_DATA_DIR", "/stale/bothouse")
	t.Setenv("CC_DATA_DIR", "/stale/cc")
	dir := t.TempDir()
	engine := newTestEngine()
	engine.SetDataDir(dir)
	platform := &stubPlatformEngine{n: "test"}
	job := &TimerJob{
		ID:         "timer-env",
		SessionKey: "test:chat",
		Exec:       `printf '%s|%s' "$BOTHOUSE_DATA_DIR" "$CC_DATA_DIR"`,
	}
	if err := engine.executeTimerShell(platform, "chat", job); err != nil {
		t.Fatalf("executeTimerShell: %v", err)
	}
	sent := platform.getSent()
	want := dir + "|" + dir
	if len(sent) != 1 || !strings.Contains(sent[0], want) {
		t.Fatalf("sent = %q, want substring %q", sent, want)
	}
}

func TestFollowUpTimerFailureLogsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("later-fire uses a POSIX shell")
	}
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	engine := newTestEngine()
	engine.i18n.SetLang(LangAuto)
	platform := &stubPlatformEngine{n: "test"}
	job := &TimerJob{
		ID:          "timer-log",
		Description: "到点回来看 #42",
		Exec:        "helper=/internal/later-fire; echo 'socket not found detail' >&2; exit 1",
	}
	err := engine.executeTimerShell(platform, "chat", job)
	if err == nil {
		t.Fatal("expected error")
	}
	sent := platform.getSent()
	if len(sent) != 1 || strings.Contains(sent[0], "socket not found detail") {
		t.Fatalf("chat notice leaked failure detail: %q", sent)
	}
	if !strings.Contains(logBuf.String(), "socket not found detail") {
		t.Fatalf("bridge log missing failure output: %s", logBuf.String())
	}
}

type e2eFollowUpPlatform struct {
	*stubPlatformEngine
}

func (p *e2eFollowUpPlatform) ReconstructReplyCtx(sessionKey string) (any, error) {
	return sessionKey, nil
}

type e2eFollowUpSession struct {
	*teamRelaySession
	prompts chan string
}

func (s *e2eFollowUpSession) Send(prompt, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.prompts <- prompt
	return nil
}

func TestFollowUpLaterFireEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("later-fire uses a POSIX shell")
	}
	bin := os.Getenv("BOTHOUSE_E2E_BIN")
	if bin == "" {
		t.Skip("set BOTHOUSE_E2E_BIN to a built bothouse binary to run end-to-end follow-up check")
	}
	dataDir, err := os.MkdirTemp("/tmp", "bh-e2e-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	boardDir := t.TempDir()
	home := t.TempDir()
	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatalf("NewTimerStore: %v", err)
	}
	ts := NewTimerScheduler(store)
	if err := ts.Start(); err != nil {
		t.Fatalf("ts.Start: %v", err)
	}
	t.Cleanup(ts.Stop)

	api, err := NewAPIServer(dataDir)
	if err != nil {
		t.Fatalf("NewAPIServer: %v", err)
	}
	go api.Start()
	t.Cleanup(api.Stop)

	platform := &e2eFollowUpPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}}
	session := &e2eFollowUpSession{teamRelaySession: newTeamRelaySession(), prompts: make(chan string, 4)}
	agent := &controllableAgent{nextSession: session}
	engine := NewEngine("proj", agent, []Platform{platform}, "", LangAuto)
	engine.SetDataDir(dataDir)
	engine.timerScheduler = ts
	engine.markPlatformReady(platform)
	t.Cleanup(engine.cancel)
	ts.RegisterEngine("proj", engine)
	api.RegisterEngine("proj", engine)
	api.SetTimerScheduler(ts)

	leadDir, err := filepath.Abs(filepath.Join("..", "contrib", "lead"))
	if err != nil {
		t.Fatal(err)
	}
	baseEnv := []string{
		"PATH=/usr/bin:/bin",
		"HOME=" + home,
		"BOTHOUSE_DATA_DIR=" + dataDir,
		"CC_DATA_DIR=" + dataDir,
		"GATE_SETUP_DIR=" + dataDir,
		"BOARD_DIR=" + boardDir,
		"CC_BIN=" + bin,
		"CC_PROJECT=proj",
		"CC_SESSION_KEY=test:chat",
	}
	addItem := exec.Command("sh", filepath.Join(leadDir, "board"), "add", "verify wake", "-", "doing", "worker", "--short", "verify wake")
	addItem.Env = baseEnv
	if out, err := addItem.CombinedOutput(); err != nil {
		t.Fatalf("board add: %v: %s", err, out)
	}
	// Backdate the board entry so later-fire treats the check window as quiet.
	boardFile := filepath.Join(boardDir, "board.jsonl")
	rawBoard, err := os.ReadFile(boardFile)
	if err != nil {
		t.Fatal(err)
	}
	oldAt := time.Now().Add(-time.Hour).Format("01-02 15:04")
	rawBoard = regexp.MustCompile(`"at":\s*"[^"]+"`).ReplaceAll(rawBoard, []byte(`"at": "`+oldAt+`"`))
	if err := os.WriteFile(boardFile, rawBoard, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(boardDir, "board-events.jsonl"), nil, 0o600)

	arm := exec.Command("sh", filepath.Join(leadDir, "later"), "1", "1m", "check wake")
	arm.Env = baseEnv
	if out, err := arm.CombinedOutput(); err != nil {
		t.Fatalf("later: %v: %s", err, out)
	}
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("jobs after later = %d, want 1", len(jobs))
	}
	followUp := jobs[0]
	// Rewind the start epoch so later-fire treats the follow-up as due now.
	sinceRe := regexp.MustCompile(` (\d{9,}) `)
	followUp.Exec = sinceRe.ReplaceAllStringFunc(followUp.Exec, func(m string) string {
		n, _ := strconv.ParseInt(strings.TrimSpace(m), 10, 64)
		return " " + strconv.FormatInt(n-120, 10) + " "
	})
	// Clear data dir env vars from parent process to prove executeTimerShell injects them.
	t.Setenv("BOTHOUSE_DATA_DIR", "")
	t.Setenv("CC_DATA_DIR", "")

	if err := engine.executeTimerShell(platform, "chat", followUp); err != nil {
		t.Fatalf("executeTimerShell(later-fire): %v", err)
	}
	var wakeJob *TimerJob
	for _, j := range store.List() {
		if strings.Contains(j.Prompt, "【later 到点】任务板 #1：check wake") {
			wakeJob = j
			break
		}
	}
	if wakeJob == nil {
		t.Fatalf("later-fire did not register wake prompt job; jobs=%+v", store.List())
	}
	select {
	case got := <-session.prompts:
		if !strings.Contains(got, "【later 到点】任务板 #1：check wake") {
			t.Fatalf("woken prompt = %q, want follow-up text", got)
		}
		close(session.events)
	case <-time.After(5 * time.Second):
		close(session.events)
		t.Fatalf("target session was not woken by follow-up prompt job %+v", wakeJob)
	}
}
