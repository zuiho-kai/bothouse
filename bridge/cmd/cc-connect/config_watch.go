package main

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// configWatchInterval polls config.toml metadata (os.Stat only; reads only on change).
// 沿用 bridge/core/observer.go 的 2s 轮询间隔。
var configWatchInterval = 2 * time.Second

type accessSnapshot struct {
	adminFrom string
	users     *config.UsersConfig
	platOpts  map[string]map[string]any
}

type configAccessWatcher struct {
	path          string
	enginesFn     func() map[string]*core.Engine
	loadCfg       func(string) (*config.Config, error)
	initialized   bool
	lastMod       time.Time
	lastSize      int64
	statErrLogged bool
	lastLoadErr   string
	prev          map[string]accessSnapshot
}

func newConfigAccessWatcher(path string, enginesFn func() map[string]*core.Engine, initial *config.Config) *configAccessWatcher {
	w := &configAccessWatcher{
		path:      path,
		enginesFn: enginesFn,
		loadCfg:   config.Load,
		prev:      make(map[string]accessSnapshot),
	}
	if initial != nil {
		for _, proj := range initial.Projects {
			w.prev[proj.Name] = snapshotProjectAccess(proj)
		}
	}
	return w
}

func snapshotProjectAccess(proj config.ProjectConfig) accessSnapshot {
	opts := platformOptsForReload(proj.Platforms)
	for k, v := range opts {
		opts[k] = maps.Clone(v)
	}
	return accessSnapshot{
		adminFrom: proj.AdminFrom,
		users:     cloneUsersConfig(proj.Users),
		platOpts:  opts,
	}
}

func cloneUsersConfig(uc *config.UsersConfig) *config.UsersConfig {
	if uc == nil {
		return nil
	}
	cp := &config.UsersConfig{
		DefaultRole: uc.DefaultRole,
		Roles:       make(map[string]config.RoleConfig, len(uc.Roles)),
	}
	for k, v := range uc.Roles {
		rc := config.RoleConfig{
			UserIDs:          append([]string(nil), v.UserIDs...),
			DisabledCommands: append([]string(nil), v.DisabledCommands...),
		}
		if v.RateLimit != nil {
			rl := *v.RateLimit
			rc.RateLimit = &rl
		}
		cp.Roles[k] = rc
	}
	return cp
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
	if w.initialized && st.ModTime().Equal(w.lastMod) && st.Size() == w.lastSize {
		return
	}

	cfg, err := w.loadCfg(w.path)
	if err != nil {
		if err.Error() != w.lastLoadErr {
			slog.Warn("config watch: skipping invalid config", "path", w.path, "error", err)
			w.lastLoadErr = err.Error()
		}
		return
	}
	w.lastLoadErr = ""
	w.initialized = true
	w.lastMod = st.ModTime()
	w.lastSize = st.Size()

	engines := w.enginesFn()
	if len(engines) == 0 {
		return
	}

	for _, proj := range cfg.Projects {
		e, ok := engines[proj.Name]
		if !ok || e == nil {
			continue
		}
		cur := snapshotProjectAccess(proj)
		prev, seen := w.prev[proj.Name]
		accessChanged := !seen || prev.adminFrom != cur.adminFrom ||
			!reflect.DeepEqual(prev.users, cur.users) ||
			!reflect.DeepEqual(prev.platOpts, cur.platOpts)

		if (!seen && cur.adminFrom != "") || (seen && prev.adminFrom != cur.adminFrom) {
			e.SetAdminFrom(cur.adminFrom)
		}
		if !seen || !reflect.DeepEqual(prev.users, cur.users) {
			if proj.Users != nil {
				e.SetUserRoles(buildUserRoleManager(proj.Users))
			} else if seen {
				e.SetUserRoles(nil)
			}
		}
		// Always reconcile platform live options on disk edits so a management PATCH
		// followed by a manual revert within one poll interval is never skipped.
		e.ReloadPlatformOptions(platformOptsForReload(proj.Platforms), nil)

		w.prev[proj.Name] = cur
		if seen && accessChanged {
			slog.Info("config watch: reloaded access allowlists", "project", proj.Name)
		}
	}
}

func watchConfigAccess(ctx context.Context, path string, enginesFn func() map[string]*core.Engine, initial *config.Config) {
	if path == "" || enginesFn == nil {
		return
	}
	w := newConfigAccessWatcher(path, enginesFn, initial)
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
