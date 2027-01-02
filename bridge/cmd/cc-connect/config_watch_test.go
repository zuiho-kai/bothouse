package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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

type watchNamedPlatform struct {
	watchTestPlatform
	platType  string
	startOpts map[string]any
}

func (p *watchNamedPlatform) PlatformType() string         { return p.platType }
func (p *watchNamedPlatform) StartOptions() map[string]any { return p.startOpts }

func TestToPlatformReloadEntries_PreservesCustomNamesAndSkipsDisabled(t *testing.T) {
	deskA := &watchNamedPlatform{
		watchTestPlatform: watchTestPlatform{name: "deskA", allowFrom: "u0"},
		platType:          "cloud_web",
		startOpts:         map[string]any{"name": "deskA", "allow_from": "u0"},
	}
	deskB := &watchNamedPlatform{
		watchTestPlatform: watchTestPlatform{name: "deskB", allowFrom: "u0"},
		platType:          "cloud_web",
		startOpts:         map[string]any{"name": "deskB", "allow_from": "u0"},
	}
	tg := &watchTestPlatform{name: "telegram", allowFrom: "tg0"}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{deskA, deskB, tg}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })

	ps := []config.PlatformConfig{
		{Type: "cloud_web", Options: map[string]any{"name": "deskA", "allow_from": "u1"}},
		{Type: "cloud_web", Options: map[string]any{"name": "deskB", "allow_from": "u2"}},
		{Type: "cloud_web", Disabled: true, Options: map[string]any{"name": "deskB", "allow_from": "disabled-shadow"}},
		{Type: "telegram", Options: map[string]any{"allow_from": "tg1"}},
	}
	core.ReloadPlatformEntries(eng, toPlatformReloadEntries(ps), nil)
	if deskA.getAllowFrom() != "u1" {
		t.Fatalf("deskA allow_from = %q, want u1", deskA.getAllowFrom())
	}
	if deskB.getAllowFrom() != "u2" {
		t.Fatalf("deskB allow_from = %q, want u2 (disabled entry must not shadow)", deskB.getAllowFrom())
	}
	if tg.getAllowFrom() != "tg1" {
		t.Fatalf("telegram allow_from = %q, want tg1", tg.getAllowFrom())
	}

	// Same-type instances without custom names must not overwrite each other.
	d1 := &watchNamedPlatform{
		watchTestPlatform: watchTestPlatform{name: "discord", allowFrom: "old1"},
		platType:          "discord",
		startOpts:         map[string]any{"token": "tok-a", "allow_from": "old1"},
	}
	d2 := &watchNamedPlatform{
		watchTestPlatform: watchTestPlatform{name: "discord", allowFrom: "old2"},
		platType:          "discord",
		startOpts:         map[string]any{"token": "tok-b", "allow_from": "old2"},
	}
	engMulti := core.NewEngine("multi", &stubMainAgent{}, []core.Platform{d1, d2}, "", core.LangEnglish)
	t.Cleanup(func() { _ = engMulti.Stop() })
	multi := []config.PlatformConfig{
		{Type: "discord", Options: map[string]any{"token": "tok-a", "allow_from": "u1"}},
		{Type: "discord", Options: map[string]any{"token": "tok-b", "allow_from": "u2"}},
	}
	core.ReloadPlatformEntries(engMulti, toPlatformReloadEntries(multi), nil)
	if d1.getAllowFrom() != "u1" || d2.getAllowFrom() != "u2" {
		t.Fatalf("multi-instance allow_from mismatch: d1=%q d2=%q", d1.getAllowFrom(), d2.getAllowFrom())
	}
}

func TestConfigAccessWatcher_ReconcilesAdminAndUsersAfterOutOfBandUpdate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	initialTOML := `
[[projects]]
name = "demo"
admin_from = "a1"

[projects.agent]
type = "claudecode"

[projects.users]
default_role = "guest"
[projects.users.roles.guest]
user_ids = ["u1"]
disabled_commands = ["shell"]

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1"
`
	writeUpdatedConfig(t, cfgPath, initialTOML)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	plat := &watchTestPlatform{name: "telegram", allowFrom: "u1"}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{plat}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetAdminFrom("a1")
	eng.SetUserRoles(buildUserRoleManager(cfg.Projects[0].Users))

	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)
	w.step()

	// 1. Out-of-band management save + live apply followed by disk revert before next tick.
	prevPath := config.ConfigPath
	config.ConfigPath = cfgPath
	t.Cleanup(func() { config.ConfigPath = prevPath })

	added := "a1,a2"
	core.WithAccessReloadLock(func() {
		if err := config.SaveProjectSettings("demo", config.ProjectSettingsUpdate{AdminFrom: &added}); err != nil {
			t.Fatal(err)
		}
		eng.SetAdminFrom(added)
		urm := core.NewUserRoleManager()
		urm.Configure("guest", []core.RoleInput{
			{Name: "guest", UserIDs: []string{"u1", "u2"}, DisabledCommands: []string{"shell"}},
		})
		eng.SetUserRoles(urm)
	})

	writeUpdatedConfig(t, cfgPath, initialTOML)
	w.step()

	if got := core.EngineAdminFrom(eng); got != "a1" {
		t.Fatalf("admin_from after management revert = %q, want a1", got)
	}
	wantInitialUsers := core.SnapshotRoleInputs("guest", []core.RoleInput{
		{Name: "guest", UserIDs: []string{"u1"}, DisabledCommands: []string{"shell"}},
	})
	if !reflect.DeepEqual(core.EngineUserRolesSnapshot(eng), wantInitialUsers) {
		t.Fatalf("users after management revert = %v, want %v", core.EngineUserRolesSnapshot(eng), wantInitialUsers)
	}

	// 2. Explicit reloadConfigEntries applies an intermediate disk state without touching watcher prev,
	// then disk reverts back to initial before the next watcher step.
	intermediateTOML := strings.ReplaceAll(initialTOML, `admin_from = "a1"`, `admin_from = "a1,a3"`)
	intermediateTOML = strings.ReplaceAll(intermediateTOML, `user_ids = ["u1"]`, `user_ids = ["u1", "u3"]`)
	writeUpdatedConfig(t, cfgPath, intermediateTOML)
	core.WithAccessReloadLock(func() {
		if _, err := reloadConfigEntries(cfgPath, "demo", eng, toPlatformReloadEntries(cfg.Projects[0].Platforms)); err != nil {
			t.Fatal(err)
		}
	})
	if got := core.EngineAdminFrom(eng); got != "a1,a3" {
		t.Fatalf("admin_from after explicit reload = %q, want a1,a3", got)
	}

	writeUpdatedConfig(t, cfgPath, initialTOML)
	w.step()

	if got := core.EngineAdminFrom(eng); got != "a1" {
		t.Fatalf("admin_from after reload+revert = %q, want a1", got)
	}
	if !reflect.DeepEqual(core.EngineUserRolesSnapshot(eng), wantInitialUsers) {
		t.Fatalf("users after reload+revert = %v, want %v", core.EngineUserRolesSnapshot(eng), wantInitialUsers)
	}

	// Removing [projects.users] on disk clears runtime user roles on next step.
	noUsersTOML := `
[[projects]]
name = "demo"
admin_from = ""

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1"
`
	writeUpdatedConfig(t, cfgPath, noUsersTOML)
	w.step()
	if got := core.EngineAdminFrom(eng); got != "" {
		t.Fatalf("admin_from after clearing = %q, want empty", got)
	}
	if got := core.EngineUserRolesSnapshot(eng); got["configured"] != false {
		t.Fatalf("users after removal = %v, want configured=false", got)
	}
}

func TestConfigAccessWatcher_PreservesPatchedUsersAcrossSubsequentConfigWrite(t *testing.T) {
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
	writeUpdatedConfig(t, cfgPath, initialTOML)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	prevPath := config.ConfigPath
	config.ConfigPath = cfgPath
	t.Cleanup(func() { config.ConfigPath = prevPath })

	plat := &watchTestPlatform{name: "telegram", allowFrom: "u1"}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{plat}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetAdminFrom("a1")

	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)
	w.step()

	// Simulate PATCH /projects/demo/users through ManagementServer + production saveProjectSettingsFunc.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	srv := core.NewManagementServer(port, "tok", nil)
	srv.SetHost("127.0.0.1")
	srv.SetSaveProjectSettings(saveProjectSettingsFunc)
	srv.RegisterEngine("demo", eng)
	srv.Start()
	t.Cleanup(srv.Stop)

	patchBody := `{"default_role":"guest","roles":{"guest":{"user_ids":["u1"],"disabled_commands":["shell"]}}}`
	req, err := http.NewRequest(http.MethodPatch, "http://127.0.0.1:"+strconvItoa(port)+"/api/v1/projects/demo/users", bytes.NewBufferString(patchBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	var resp *http.Response
	for i := 0; i < 20; i++ {
		resp, err = (&http.Client{Timeout: time.Second}).Do(req)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("PATCH users request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH users status = %d, want 200", resp.StatusCode)
	}

	roles := []core.RoleInput{{Name: "guest", UserIDs: []string{"u1"}, DisabledCommands: []string{"shell"}}}

	// Next config.toml write (e.g. admin_from PATCH) + watcher step must NOT revert users.
	newAdmin := "a1,a2"
	if err := saveProjectSettingsFunc("demo", core.ProjectSettingsUpdate{AdminFrom: &newAdmin}); err != nil {
		t.Fatal(err)
	}
	w.step()

	want := core.SnapshotRoleInputs("guest", roles)
	if got := core.EngineUserRolesSnapshot(eng); !reflect.DeepEqual(got, want) {
		t.Fatalf("users reverted after subsequent config write: got %v, want %v", got, want)
	}

	// Atomic replacement with identical size and identical mtime must still reload.
	stBefore, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	sameLenTOML := strings.Replace(initialTOML, `allow_from = "u1"`, `allow_from = "u9"`, 1)
	tmpCfg := filepath.Join(dir, "config.toml.next")
	if err := os.WriteFile(tmpCfg, []byte(sameLenTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(tmpCfg, stBefore.ModTime(), stBefore.ModTime())
	// Pad/match length by reading current file size if SaveProjectSettings reformatted it.
	curBytes, _ := os.ReadFile(cfgPath)
	replacedBytes := bytes.Replace(curBytes, []byte(`allow_from = "u1"`), []byte(`allow_from = "u9"`), 1)
	if err := os.WriteFile(tmpCfg, replacedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(tmpCfg, stBefore.ModTime(), stBefore.ModTime())
	if err := os.Rename(tmpCfg, cfgPath); err != nil {
		t.Fatal(err)
	}
	w.step()
	if plat.getAllowFrom() != "u9" {
		t.Fatalf("atomic replace with same size/mtime not reloaded: allowFrom=%q, want u9", plat.getAllowFrom())
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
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

func TestConfigAccessWatcher_SyncsChannelIsolationOnChange(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CC_CONFIG_PATH", "")
	cfgPath := filepath.Join(dir, "config.toml")
	text := `[channel_isolation]
enabled = false

[[projects]]
name = "demo"
[projects.agent]
type = "claudecode"
[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "synthetic"
`
	if err := os.WriteFile(cfgPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	eng := core.NewEngine("demo", &stubMainAgent{}, nil, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetChannelIsolationEnabled(cfg.ChannelIsolation.Enabled)

	w := newConfigAccessWatcher(cfgPath, func() map[string]*core.Engine {
		return map[string]*core.Engine{"demo": eng}
	}, cfg)
	w.step()
	if eng.ChannelIsolationEnabled() {
		t.Fatal("expected isolation disabled initially")
	}

	var out bytes.Buffer
	if err := runIsolationToggle(&out, true, []string{"--config", cfgPath}); err != nil {
		t.Fatal(err)
	}
	// Ensure mtime advances if toggle completed within the same filesystem timestamp tick.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	w.step()
	if !eng.ChannelIsolationEnabled() {
		t.Fatal("expected config watcher to enable runtime channel isolation")
	}

	out.Reset()
	if err := runIsolationToggle(&out, false, []string{"--config", cfgPath}); err != nil {
		t.Fatal(err)
	}
	future = future.Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	w.step()
	if eng.ChannelIsolationEnabled() {
		t.Fatal("expected config watcher to disable runtime channel isolation")
	}
}


func TestConfigAccessWatcher_InvalidConfigReportsErrorAndKeepsHealthyState(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	validTOML := `
language = "en"

[[projects]]
name = "demo"
admin_from = "admin1"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u1"
`
	writeUpdatedConfig(t, cfgPath, validTOML)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	plat := &watchTestPlatform{name: "telegram", allowFrom: "u1"}
	eng := core.NewEngine("demo", &stubMainAgent{}, []core.Platform{plat}, "", core.LangEnglish)
	t.Cleanup(func() { _ = eng.Stop() })
	eng.SetAdminFrom("admin1")

	mgmt := core.NewManagementServer(0, "tok", nil)
	mgmt.SetConfigFilePath(cfgPath)
	initialHash, err := core.ComputeConfigFileHash(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	mgmt.SetAppliedConfigHash(initialHash)

	w := newConfigAccessWatcher(
		cfgPath,
		func() map[string]*core.Engine { return map[string]*core.Engine{"demo": eng} },
		cfg,
		withConfigWatchCallbacks(
			func(err error) { mgmt.RecordConfigReloadError(err.Error()) },
			func() { mgmt.ClearConfigReloadError() },
		),
	)
	w.step()

	// Write an invalid schema config to disk (bad language + bad port).
	badTOML := `
language = "bad-lang"

[management]
port = 99999

[[projects]]
name = "demo"
admin_from = "admin2"

[projects.agent]
type = "claudecode"

[[projects.platforms]]
type = "telegram"
[projects.platforms.options]
token = "tok"
allow_from = "u2"
`
	writeUpdatedConfig(t, cfgPath, badTOML)
	w.step()

	// Healthy state must remain completely untouched.
	if plat.getAllowFrom() != "u1" {
		t.Fatalf("allow_from mutated on invalid config: got %q, want u1", plat.getAllowFrom())
	}
	if core.EngineAdminFrom(eng) != "admin1" {
		t.Fatalf("admin_from mutated on invalid config: got %q, want admin1", core.EngineAdminFrom(eng))
	}
	snap := mgmt.ConfigStateSnapshot()
	if snap.AppliedConfigHash != initialHash {
		t.Fatalf("applied hash mutated on invalid config: got %q, want %q", snap.AppliedConfigHash, initialHash)
	}
	if !snap.ConfigDrift {
		t.Fatal("expected ConfigDrift = true on invalid config")
	}
	if snap.ConfigReloadError == "" {
		t.Fatal("expected ConfigReloadError to be populated on invalid config")
	}

	// Restore valid config -> watcher reloads allowlist and clears load error.
	fixedTOML := strings.ReplaceAll(validTOML, `allow_from = "u1"`, `allow_from = "u1,u3"`)
	writeUpdatedConfig(t, cfgPath, fixedTOML)
	w.step()
	if plat.getAllowFrom() != "u1,u3" {
		t.Fatalf("allow_from = %q after recovery, want u1,u3", plat.getAllowFrom())
	}
	snap = mgmt.ConfigStateSnapshot()
	if snap.ConfigReloadError != "" {
		t.Fatalf("expected ConfigReloadError to clear after valid reload, got %q", snap.ConfigReloadError)
	}
}
