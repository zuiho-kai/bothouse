package main

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// configWatchInterval polls config.toml metadata (os.Stat only; reads only on change).
// 沿用 bridge/core/observer.go 的 2s 轮询间隔。
var configWatchInterval = 2 * time.Second

type configAccessWatcher struct {
	path             string
	enginesFn        func() map[string]*core.Engine
	startedForEngine func(*core.Engine) []core.PlatformReloadEntry
	loadCfg          func(string) (*config.Config, error)
	initialized      bool
	lastInfo         os.FileInfo
	lastMod          time.Time
	lastSize         int64
	statErrLogged    bool
	lastLoadErr      string
	prevPlatEntries  map[string][]core.PlatformReloadEntry
	startedEntries   map[string][]core.PlatformReloadEntry
	onLoadError      func(error)
	onLoadOK         func()
}

func withStartedEntriesLookup(fn func(*core.Engine) []core.PlatformReloadEntry) func(*configAccessWatcher) {
	return func(w *configAccessWatcher) {
		w.startedForEngine = fn
	}
}

func withConfigWatchCallbacks(onLoadError func(error), onLoadOK func()) func(*configAccessWatcher) {
	return func(w *configAccessWatcher) {
		w.onLoadError = onLoadError
		w.onLoadOK = onLoadOK
	}
}

func newConfigAccessWatcher(path string, enginesFn func() map[string]*core.Engine, initial *config.Config, opts ...func(*configAccessWatcher)) *configAccessWatcher {
	w := &configAccessWatcher{
		path:            path,
		enginesFn:       enginesFn,
		loadCfg:         config.Load,
		prevPlatEntries: make(map[string][]core.PlatformReloadEntry),
		startedEntries:  make(map[string][]core.PlatformReloadEntry),
	}
	if initial != nil {
		for _, proj := range initial.Projects {
			w.prevPlatEntries[proj.Name] = clonePlatformEntries(proj.Platforms)
			w.startedEntries[proj.Name] = clonePlatformEntries(proj.Platforms)
		}
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	return w
}

func clonePlatformEntries(ps []config.PlatformConfig) []core.PlatformReloadEntry {
	entries := toPlatformReloadEntries(ps)
	for i := range entries {
		entries[i].Options = maps.Clone(entries[i].Options)
	}
	return entries
}

func (w *configAccessWatcher) step() {
	core.WithAccessReloadLock(w.stepLocked)
}

func (w *configAccessWatcher) stepLocked() {
	st, err := os.Stat(w.path)
	if err != nil {
		if !w.statErrLogged {
			slog.Warn("config watch: stat config failed", "path", w.path, "error", err)
			w.statErrLogged = true
		}
		return
	}
	w.statErrLogged = false
	if st.Size() == 0 {
		return
	}
	if w.initialized && w.lastInfo != nil && os.SameFile(w.lastInfo, st) && st.ModTime().Equal(w.lastMod) && st.Size() == w.lastSize {
		return
	}

	cfg, err := w.loadCfg(w.path)
	if err != nil {
		if err.Error() != w.lastLoadErr {
			slog.Warn("config watch: skipping invalid config", "path", w.path, "error", err)
			w.lastLoadErr = err.Error()
		}
		if w.onLoadError != nil {
			w.onLoadError(err)
		}
		return
	}
	wasInitialized := w.initialized
	w.lastLoadErr = ""
	if w.onLoadOK != nil {
		w.onLoadOK()
	}
	w.initialized = true
	w.lastInfo = st
	w.lastMod = st.ModTime()
	w.lastSize = st.Size()

	engines := w.enginesFn()
	if len(engines) == 0 {
		return
	}

	var isoChanged bool
	for _, e := range engines {
		if e == nil {
			continue
		}
		if wasInitialized && e.ChannelIsolationEnabled() != cfg.ChannelIsolation.Enabled {
			isoChanged = true
		}
		e.SetChannelIsolationEnabled(cfg.ChannelIsolation.Enabled)
	}
	if isoChanged {
		slog.Info("config watch: reloaded channel isolation", "enabled", cfg.ChannelIsolation.Enabled)
	}

	for _, proj := range cfg.Projects {
		e, ok := engines[proj.Name]
		if !ok || e == nil {
			continue
		}
		curPlatEntries := clonePlatformEntries(proj.Platforms)
		prevPlatEntries, seen := w.prevPlatEntries[proj.Name]

		// Compare against the live engine state rather than prev alone so an out-of-band
		// management PATCH or explicit /reload followed by a disk revert is never skipped.
		adminChanged := core.EngineAdminFrom(e) != strings.TrimSpace(proj.AdminFrom)
		if adminChanged {
			e.SetAdminFrom(proj.AdminFrom)
		}

		var desiredUsers map[string]any
		var defaultRole string
		var roleInputs []core.RoleInput
		if proj.Users != nil {
			defaultRole, roleInputs = buildRoleInputs(proj.Users)
			desiredUsers = core.SnapshotRoleInputs(defaultRole, roleInputs)
		} else {
			desiredUsers = map[string]any{"configured": false}
		}
		usersChanged := !reflect.DeepEqual(core.EngineUserRolesSnapshot(e), desiredUsers)
		if usersChanged {
			if proj.Users != nil {
				urm := core.NewUserRoleManager()
				urm.Configure(defaultRole, roleInputs)
				e.SetUserRoles(urm)
			} else {
				e.SetUserRoles(nil)
			}
		}

		// Always reconcile platform live options on disk edits so a management PATCH
		// followed by a manual revert within one poll interval is never skipped.
		started := w.startedEntries[proj.Name]
		if w.startedForEngine != nil {
			if engStarted := w.startedForEngine(e); engStarted != nil {
				started = engStarted
			}
		}
		core.ReloadPlatformEntries(e, toPlatformReloadEntries(proj.Platforms), started)

		platChanged := seen && !reflect.DeepEqual(prevPlatEntries, curPlatEntries)
		w.prevPlatEntries[proj.Name] = curPlatEntries
		if seen && (adminChanged || usersChanged || platChanged) {
			slog.Info("config watch: reloaded access allowlists", "project", proj.Name)
		}
	}
}

func watchConfigAccess(ctx context.Context, path string, enginesFn func() map[string]*core.Engine, initial *config.Config, opts ...func(*configAccessWatcher)) {
	if path == "" || enginesFn == nil {
		return
	}
	w := newConfigAccessWatcher(path, enginesFn, initial, opts...)
	tick := time.NewTicker(configWatchInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			w.step()
		}
	}
}
