package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

type watchTestPlatform struct {
	name      string
	mu        sync.RWMutex
	allowFrom string
	reloads   int
}

func (p *watchTestPlatform) Name() string                    { return p.name }
func (p *watchTestPlatform) Start(core.MessageHandler) error { return nil }
func (p *watchTestPlatform) Reply(context.Context, any, string) error {
	return nil
}
func (p *watchTestPlatform) Send(context.Context, any, string) error {
	return nil
}
func (p *watchTestPlatform) Stop() error { return nil }
func (p *watchTestPlatform) ReloadOptions(opts map[string]any) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reloads++
	p.allowFrom, _ = opts["allow_from"].(string)
	return nil
}
func (p *watchTestPlatform) getAllowFrom() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.allowFrom
}
func (p *watchTestPlatform) reloadCount() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.reloads
}

func TestConfigAccessWatcher_ReloadsAllowlistsOnChange(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	initialTOML := `
[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1"
`
	if err := os.WriteFile(cfgPath, []byte(initialTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	plat := &watchTestPlatform{name: "telegram", allowFrom: "u1"}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{plat}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetAdminFrom("a1")

	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)

	// First step reads config.toml (catches edits during startup); unchanged disk produces 1 initial reconcile.
	w.step()
	if plat.getAllowFrom() != "u1" {
		t.Fatalf("allowFrom = %q, want u1", plat.getAllowFrom())
	}
	beforeCalls := plat.reloadCount()

	// Subsequent step with unchanged file must not re-read/re-apply.
	w.step()
	if plat.reloadCount() != beforeCalls {
		t.Fatalf("unexpected reload on unchanged file: got %d want %d", plat.reloadCount(), beforeCalls)
	}

	// Unrelated change (agent option) reconciles platform options cleanly without touching allow_from.
	unrelatedTOML := `
[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"
[projects.agent.options]
model = "sonnet"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1"
`
	writeUpdatedConfig(t, cfgPath, unrelatedTOML)
	w.step()
	if plat.getAllowFrom() != "u1" {
		t.Fatalf("allowFrom changed on unrelated edit: %q", plat.getAllowFrom())
	}

	// Invalid TOML must be skipped without clearing existing allow_from, AND must not consume metadata.
	writeUpdatedConfig(t, cfgPath, "[[projects\nbroken = [")
	w.step()
	if plat.getAllowFrom() != "u1" {
		t.Fatalf("allowFrom mutated on invalid config: %q", plat.getAllowFrom())
	}

	// Whitelist update on disk takes effect immediately on next step.
	updatedTOML := `
[[projects]]
name = "demo"
admin_from = "a1,a2"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1,u2"
`
	writeUpdatedConfig(t, cfgPath, updatedTOML)
	w.step()
	if plat.getAllowFrom() != "u1,u2" {
		t.Fatalf("allowFrom = %q, want u1,u2", plat.getAllowFrom())
	}

	// Transient loadCfg failure must retry even when file metadata stays identical.
	origLoad := w.loadCfg
	failOnce := true
	w.loadCfg = func(p string) (*config.Config, error) {
		if failOnce {
			failOnce = false
			return nil, os.ErrPermission
		}
		return origLoad(p)
	}
	revokedTOML := strings.ReplaceAll(updatedTOML, `allow_from = "u1,u2"`, `allow_from = "u2"`)
	writeUpdatedConfig(t, cfgPath, revokedTOML)
	w.step()
	if plat.getAllowFrom() != "u1,u2" {
		t.Fatalf("allowFrom changed on failed read: %q", plat.getAllowFrom())
	}
	w.step()
	if plat.getAllowFrom() != "u2" {
		t.Fatalf("allowFrom = %q after transient error recovery, want u2", plat.getAllowFrom())
	}

	// Check background ticker loop exits cleanly when context is cancelled.
	orig := configWatchInterval
	configWatchInterval = 5 * time.Millisecond
	t.Cleanup(func() { configWatchInterval = orig })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchConfigAccess(ctx, cfgPath, func() map[string]*core.Engine {
			return map[string]*core.Engine{"demo": eng}
		}, cfg)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watchConfigAccess did not exit on cancel")
	}
}

func TestPlatformOptsForReload_PreservesCustomNamesAndSkipsDisabled(t *testing.T) {
	ps := []config.PlatformConfig{
		{Type: "cloud_web", Options: map[string]any{"name": "deskA", "allow_from": "u1"}},
		{Type: "cloud_web", Options: map[string]any{"name": "deskB", "allow_from": "u2"}},
		{Type: "cloud_web", Disabled: true, Options: map[string]any{"name": "deskB", "allow_from": "disabled-shadow"}},
		{Type: "telegram", Options: map[string]any{"allow_from": "tg1"}},
	}
	got := platformOptsForReload(ps)
	if got["deskA"]["allow_from"] != "u1" {
		t.Fatalf("deskA allow_from = %v, want u1", got["deskA"]["allow_from"])
	}
	if got["deskB"]["allow_from"] != "u2" {
		t.Fatalf("deskB allow_from = %v, want u2 (disabled entry must not shadow)", got["deskB"]["allow_from"])
	}
	if got["telegram"]["allow_from"] != "tg1" {
		t.Fatalf("telegram allow_from = %v, want tg1", got["telegram"]["allow_from"])
	}
}

func writeUpdatedConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ensure mtime advances on filesystems with coarse timestamp resolution.
	now := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, now, now)
}
