package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetLineHealth(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		lineHealth.Lock()
		lineHealth.path, lineHealth.boot, lineHealth.good, lineHealth.goodVer = "", nil, nil, ""
		lineHealth.fatal, lineHealth.reverted, lineHealth.startNote = false, false, ""
		lineHealth.told = map[string]bool{}
		lineHealth.restartReq = requestRestart
		lineHealth.Unlock()
	})
}

func TestLineFatalReason_OnlyFailedTurns(t *testing.T) {
	failed := map[string]any{MetaResultIsError: true}
	if r := lineFatalReason(Event{Type: EventResult, Done: true, Content: "Not logged in · Please run /login", Metadata: failed}); r == "" {
		t.Fatal("failed result 'Not logged in' must be fatal")
	}
	if r := lineFatalReason(Event{Type: EventResult, Done: true, Content: "桥日志里有 Not logged in，已修好"}); r != "" {
		t.Fatalf("a successful reply that talks about logins is not a failure: %q", r)
	}
	if r := lineFatalReason(Event{Type: EventResult, Done: true, Content: "API Error: 529 overloaded", Metadata: failed}); r != "" {
		t.Fatalf("an overloaded turn is not a broken line: %q", r)
	}
	if r := lineFatalReason(Event{Type: EventError, Error: errors.New("exec: \"claude\": executable file not found in $PATH")}); r == "" {
		t.Fatal("agent binary missing must be fatal")
	}
}

// 12-04 19:19: config edit → every turn "Not logged in". The started config differs from the last
// good one, so the first fatal turn puts the good one back, keeps the bad copy and restarts once.
func TestLineHealth_FatalAfterConfigChangeRevertsOnce(t *testing.T) {
	resetLineHealth(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	good := []byte("# good\n")
	bad := []byte("# good\n[projects.agent.options.env]\nX = \"1\"\n")
	os.WriteFile(cfg+lineHealthGoodSuffix, good, 0o600)
	os.WriteFile(cfg, bad, 0o600)
	InitLineHealth(cfg)
	restarted := make(chan struct{}, 4)
	lineHealth.restartReq = func(RestartRequest) { restarted <- struct{}{} }

	e := newTestEngine()
	notLoggedIn := Event{Type: EventResult, Done: true, Content: "Not logged in · Please run /login", Metadata: map[string]any{MetaResultIsError: true}}
	observeLineHealth(e, notLoggedIn, "discord:1")
	observeLineHealth(e, notLoggedIn, "discord:2")

	if got, _ := os.ReadFile(cfg); string(got) != string(good) {
		t.Fatalf("config not put back: %q", got)
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("no restart after putting the good config back")
	}
	time.Sleep(200 * time.Millisecond)
	if len(restarted) != 0 {
		t.Fatal("restarted more than once")
	}
	m, _ := filepath.Glob(cfg + ".bad-*")
	if len(m) != 1 {
		t.Fatalf("bad copy kept: %v", m)
	}
	if b, _ := os.ReadFile(m[0]); string(b) != string(bad) {
		t.Fatalf("bad copy content: %q", b)
	}
	// A success after the fatal must not bless the failing config.
	observeLineHealth(e, Event{Type: EventResult, Done: true, Content: "ok"}, "discord:3")
	if g, _ := os.ReadFile(cfg + lineHealthGoodSuffix); string(g) != string(good) {
		t.Fatalf("last good overwritten after a fatal: %q", g)
	}
}

func TestLineHealth_SuccessRecordsLastGood(t *testing.T) {
	resetLineHealth(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("# v2\n"), 0o600)
	InitLineHealth(cfg)
	observeLineHealth(newTestEngine(), Event{Type: EventResult, Done: true, Content: "好了"}, "discord:1")
	if g, _ := os.ReadFile(cfg + lineHealthGoodSuffix); string(g) != "# v2\n" {
		t.Fatalf("last good = %q", g)
	}
}

// Same config as last good: nothing to put back, the owner is still told (no restart loop).
func TestLineHealth_SameConfigNoRevert(t *testing.T) {
	resetLineHealth(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("# same\n"), 0o600)
	os.WriteFile(cfg+lineHealthGoodSuffix, []byte("# same\n"), 0o600)
	InitLineHealth(cfg)
	restarts := make(chan struct{}, 1)
	lineHealth.restartReq = func(RestartRequest) { restarts <- struct{}{} }
	noteLineFatal(newTestEngine(), "discord:1", "Not logged in")
	time.Sleep(200 * time.Millisecond)
	if len(restarts) != 0 {
		t.Fatalf("restarted on an unchanged config")
	}
}

func TestLoadLastGoodConfigFallback(t *testing.T) {
	resetLineHealth(t)
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("broken [["), 0o600)
	os.WriteFile(cfg+lineHealthGoodSuffix, []byte("ok"), 0o600)
	load := func(p string) error {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "[[") {
			return errors.New("toml: bad")
		}
		return nil
	}
	if !LoadLastGoodConfigFallback(cfg, errors.New("toml: bad"), load) {
		t.Fatal("fallback not taken")
	}
	if b, _ := os.ReadFile(cfg); string(b) != "ok" {
		t.Fatalf("config = %q", b)
	}
	if lineHealth.startNote == "" {
		t.Fatal("owner notice not queued")
	}
}
