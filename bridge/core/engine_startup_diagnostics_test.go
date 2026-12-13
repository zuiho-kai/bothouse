package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

type startupFailingAgent struct {
	stubAgent
	err error
}

func (a *startupFailingAgent) StartSession(context.Context, string) (AgentSession, error) {
	return nil, a.err
}

func TestAgentStartupFailureDiagnostics(t *testing.T) {
	const cause = "SYNTHETIC_CAUSE_3213: required executable is missing"
	const credential = "synthetic-placeholder"
	prefix := "could not initialize the member: " + strings.Repeat("synthetic-path/", 40)
	diagnostic := prefix + "\nhttps://relay.example.invalid/?token=" + credential + "\n" + cause
	channel, bridgeLog := runStartupFailure(t, errors.New(diagnostic), LangEnglish)
	t.Logf("channel reply: %s", channel)
	if !strings.Contains(channel, cause) || !strings.Contains(channel, "bothouse daemon logs") ||
		!strings.Contains(channel, "failed to start interactive session") {
		t.Errorf("channel omitted the startup cause or log location: %q", channel)
	}
	if strings.Contains(channel, credential) || strings.Contains(bridgeLog, credential) {
		t.Error("startup diagnostic exposed the synthetic URL credential")
	}
	wantLog := prefix + `\nhttps://relay.example.invalid/?token=***\n` + cause
	if !strings.Contains(bridgeLog, wantLog) || !strings.Contains(bridgeLog, "session_key=test:startup") {
		t.Fatalf("bridge log omitted the full diagnostic or session key: %s", bridgeLog)
	}
	t.Logf("bridge log kept the complete redacted diagnostic (%d runes)", len([]rune(strings.ReplaceAll(wantLog, `\n`, "\n"))))
}

func TestAgentStartupFailureWindowsSymlinkHint(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows symlink privilege error")
	}
	linkErr := &os.LinkError{
		Op: "symlink", Old: `C:\synthetic\codex-home\.personality_migration`,
		New: `C:\synthetic\channel-codex-home\.personality_migration`, Err: syscall.Errno(1314),
	}
	diagnostic := fmt.Errorf("codex: this member's bothouse hooks could not be carried into the channel folder, so it does not start without them: link .personality_migration into the channel codex home: %w", linkErr)
	channel, bridgeLog := runStartupFailure(t, diagnostic, LangChinese)
	t.Logf("channel reply: %s", channel)
	if !strings.Contains(channel, "开发人员模式") || !strings.Contains(channel, "管理员身份") || !strings.Contains(channel, "bothouse daemon logs") {
		t.Errorf("channel omitted the symlink remedy or log location: %q", channel)
	}
	if !strings.Contains(bridgeLog, strings.ReplaceAll(diagnostic.Error(), `\`, `\\`)) {
		t.Errorf("bridge log omitted the wrapped Windows error: %s", bridgeLog)
	}
}

func runStartupFailure(t *testing.T, startupErr error, lang Language) (channel, bridgeLog string) {
	t.Helper()
	dir := t.TempDir()
	logFile, err := os.Create(filepath.Join(dir, "bridge.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logFile.Close() })
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logFile, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &startupFailingAgent{err: startupErr}, []Platform{p}, filepath.Join(dir, "sessions.json"), lang)
	e.SetDataDir(dir)
	t.Cleanup(func() { _ = e.Stop() })
	e.ReceiveMessage(p, &Message{
		SessionKey: "test:startup", Platform: "test", MessageID: "m1",
		UserID: "test-user", Content: "hello", ReplyCtx: "ctx",
	})
	channel = waitForSentText(t, p)
	logs, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return channel, string(logs)
}
