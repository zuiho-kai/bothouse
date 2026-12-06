package main

import (
	"context"
	"os"
	"path/filepath"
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

	// No change on disk: no reload.
	w.step()
	if plat.reloadCount() != 0 {
		t.Fatalf("unexpected reload on unchanged file: %d", plat.reloadCount())
	}

	// Unrelated change (agent option) must not trigger platform reload.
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
	if plat.reloadCount() != 0 {
		t.Fatalf("unexpected reload on unrelated change: %d", plat.reloadCount())
	}

	// Invalid TOML must be skipped without clearing existing allow_from.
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
	if plat.reloadCount() != 1 {
		t.Fatalf("reloads = %d, want 1", plat.reloadCount())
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

func writeUpdatedConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// Ensure mtime advances on filesystems with coarse timestamp resolution.
	now := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, now, now)
}
