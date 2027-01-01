package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// projectRuntime holds the running projects and the process-wide services each project engine is
// registered with. Startup fills it; HotLoad uses it to start projects added to config.toml later
// without a restart. A service that is not enabled stays nil and is skipped.
type projectRuntime struct {
	next           core.NextRuntime
	mu             sync.Mutex
	ready          bool // startup finished and shutdown not begun: HotLoad may run
	configPath     string
	rootOpts       rootCLIOptions
	engines        map[string]*core.Engine
	startedEntries map[*core.Engine][]core.PlatformReloadEntry
	all            []*core.Engine // every started engine in start order (shutdown stops them all)

	cronSched  *core.CronScheduler
	timerSched *core.TimerScheduler
	hbSched    *core.HeartbeatScheduler
	bridgeSrv  *core.BridgeServer
	webhookSrv *core.WebhookServer
	mgmtSrv    *core.ManagementServer
	apiSrv     *core.APIServer
	relayMgr   *core.RelayManager
	dirHistory *core.DirHistory

	// seams for tests
	loadConfig   func(path string) (*config.Config, error)
	build        func(cfg *config.Config, configPath string, rootOpts rootCLIOptions, proj config.ProjectConfig) (builtProject, error)
	readyTimeout func() time.Duration
}

func newProjectRuntime(configPath string, rootOpts rootCLIOptions) *projectRuntime {
	return &projectRuntime{
		configPath:     configPath,
		rootOpts:       rootOpts,
		engines:        map[string]*core.Engine{},
		startedEntries: map[*core.Engine][]core.PlatformReloadEntry{},
		loadConfig:     config.Load,
		build:          buildProject,
		readyTimeout:   core.PlatformReadyTimeout,
	}
}

// addRunning records an engine built at startup.
func (rt *projectRuntime) addRunning(name string, e *core.Engine) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.all = append(rt.all, e)
	rt.engines[name] = e
}

func (rt *projectRuntime) setEngineStartedPlatforms(e *core.Engine, ps []config.PlatformConfig) {
	rt.mu.Lock()
	if rt.startedEntries == nil {
		rt.startedEntries = map[*core.Engine][]core.PlatformReloadEntry{}
	}
	rt.startedEntries[e] = clonePlatformEntries(ps)
	rt.mu.Unlock()
}

func (rt *projectRuntime) startedEntriesForEngine(e *core.Engine) []core.PlatformReloadEntry {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.startedEntries[e]
}

func (rt *projectRuntime) setReady(ready bool) {
	rt.mu.Lock()
	rt.ready = ready
	rt.mu.Unlock()
}

// runningEngines returns every running engine without changing the runtime's state.
func (rt *projectRuntime) runningEngines() []*core.Engine {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]*core.Engine(nil), rt.all...)
}

func (rt *projectRuntime) runningEnginesByName() map[string]*core.Engine {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make(map[string]*core.Engine, len(rt.engines))
	for k, v := range rt.engines {
		out[k] = v
	}
	return out
}

// stopAccepting ends hot loading (shutdown) and returns every running engine, hot-loaded ones included.
func (rt *projectRuntime) stopAccepting() []*core.Engine {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.ready = false
	return append([]*core.Engine(nil), rt.all...)
}

// ── per-service registration, shared by startup and HotLoad ─────

func (rt *projectRuntime) registerCron(name string, e *core.Engine) {
	if rt.cronSched == nil {
		return
	}
	rt.cronSched.RegisterEngine(name, e)
	e.SetCronScheduler(rt.cronSched)
}

func (rt *projectRuntime) registerTimer(name string, e *core.Engine) {
	if rt.timerSched == nil {
		return
	}
	rt.timerSched.RegisterEngine(name, e)
	e.SetTimerScheduler(rt.timerSched)
}

// registerHeartbeat: running = the scheduler already started (hot loading), so the entry starts now.
func (rt *projectRuntime) registerHeartbeat(proj config.ProjectConfig, e *core.Engine, workDir string, running bool) error {
	if rt.hbSched == nil {
		return nil
	}
	hbCfg := buildHeartbeatConfig(proj.Heartbeat)
	if running {
		if err := rt.hbSched.RegisterAndStart(proj.Name, hbCfg, e, workDir); err != nil {
			return err
		}
	} else {
		rt.hbSched.Register(proj.Name, hbCfg, e, workDir)
	}
	e.SetHeartbeatScheduler(rt.hbSched)
	return nil
}

func (rt *projectRuntime) registerBridge(name string, e *core.Engine) {
	if rt.bridgeSrv == nil {
		return
	}
	bp := rt.bridgeSrv.NewPlatform(name)
	rt.bridgeSrv.RegisterEngine(name, e, bp)
	e.AddPlatform(bp)
}

func (rt *projectRuntime) registerWebhook(name string, e *core.Engine) {
	if rt.webhookSrv == nil {
		return
	}
	rt.webhookSrv.RegisterEngine(name, e)
}

func (rt *projectRuntime) registerManagement(name string, e *core.Engine) {
	if rt.mgmtSrv == nil {
		return
	}
	rt.mgmtSrv.RegisterEngine(name, e)
}

func (rt *projectRuntime) registerAPI(name string, e *core.Engine, workDir string) {
	if rt.apiSrv == nil {
		return
	}
	rt.apiSrv.RegisterEngine(name, e)
	e.SetRelayManager(rt.relayMgr)
	e.SetDirHistory(rt.dirHistory)

	// Ensure initial work_dir is in history
	if workDir != "" {
		if !rt.dirHistory.Contains(name, workDir) {
			rt.dirHistory.Add(name, workDir)
		}
	}
}

// Register the heartbeat first: the clock can reject it. A failed hot load
// must not leave the engine reachable through any other service.
func (rt *projectRuntime) wireProject(proj config.ProjectConfig, e *core.Engine, workDir string) error {
	if err := rt.registerHeartbeat(proj, e, workDir, true); err != nil {
		return err
	}
	rt.registerCron(proj.Name, e)
	rt.registerTimer(proj.Name, e)
	rt.registerBridge(proj.Name, e)
	rt.registerWebhook(proj.Name, e)
	rt.registerManagement(proj.Name, e)
	rt.registerAPI(proj.Name, e, workDir)
	return nil
}

// ── hot loading ─────

// HotLoad re-reads config.toml and starts every project that is in it but not running. A project
// that is already running is left as it is (same name = skipped, even if its settings changed).
// Each new project is built, started and connected first and only then registered with the
// services, so a failure leaves nothing of it behind and does not touch the others.
func (rt *projectRuntime) HotLoad() core.HotLoadResult {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	res := core.HotLoadResult{Added: []string{}}
	if !rt.ready {
		res.Error = "the service is starting or stopping"
		return res
	}
	cfg, err := rt.loadConfig(rt.configPath)
	if err != nil {
		res.Error = fmt.Sprintf("load config: %v", err)
		return res
	}
	if err := syncConfiguredGateTeam(cfg); err != nil {
		res.Error = fmt.Sprintf("sync gate team: %v", err)
		return res
	}
	for _, proj := range cfg.Projects {
		if _, running := rt.engines[proj.Name]; running {
			continue
		}
		if len(proj.ActivePlatforms()) == 0 { // disabled with `module disable`: not a failure
			continue
		}
		if err := rt.startProject(cfg, proj); err != nil {
			slog.Error("hot load: project not started", "project", proj.Name, "error", err)
			if res.Failed == nil {
				res.Failed = map[string]string{}
			}
			res.Failed[proj.Name] = err.Error()
			var store *core.CronStore
			if rt.cronSched != nil {
				store = rt.cronSched.Store()
			}
			core.NotifyProjectStartFailure(rt.all, store, core.ProjectStartFailure{
				Project: proj.Name,
				Reason:  err.Error(),
			})
			continue
		}
		slog.Info("hot load: project started", "project", proj.Name)
		core.ClearProjectStartFailure(proj.Name)
		res.Added = append(res.Added, proj.Name)
	}
	return res
}

// startProject: caller holds rt.mu.
func (rt *projectRuntime) startProject(cfg *config.Config, proj config.ProjectConfig) error {
	if proj.RunAsUser != "" {
		one := *cfg
		one.Projects = []config.ProjectConfig{proj}
		if err := runRunAsUserStartupChecks(context.Background(), &one); err != nil {
			return fmt.Errorf("run_as_user: %w", err)
		}
	}
	b, err := rt.build(cfg, rt.configPath, rt.rootOpts, proj)
	if err != nil {
		switch {
		case b.engine != nil:
			_ = b.engine.Stop()
		case b.agent != nil:
			_ = b.agent.Stop()
		}
		if errors.Is(err, errSkipProject) {
			return errors.New(skipProjectReason(err))
		}
		return err
	}
	core.BindNextRuntime(b.engine, rt.next)
	if err := b.engine.Start(); err != nil {
		_ = b.engine.Stop()
		return err
	}
	if err := b.engine.WaitPlatformsReady(rt.readyTimeout()); err != nil {
		_ = b.engine.Stop()
		return err
	}
	if err := rt.wireProject(proj, b.engine, b.workDir); err != nil {
		_ = b.engine.Stop()
		return err
	}
	rt.engines[proj.Name] = b.engine
	if rt.startedEntries == nil {
		rt.startedEntries = map[*core.Engine][]core.PlatformReloadEntry{}
	}
	rt.startedEntries[b.engine] = clonePlatformEntries(proj.Platforms)
	rt.all = append(rt.all, b.engine)
	return nil
}

// ── hot removal ─────

// unwireProject is wireProject in reverse: every running service forgets the project.
func (rt *projectRuntime) unwireProject(name string) {
	if rt.apiSrv != nil {
		rt.apiSrv.UnregisterEngine(name)
	}
	if rt.mgmtSrv != nil {
		rt.mgmtSrv.UnregisterEngine(name)
	}
	if rt.webhookSrv != nil {
		rt.webhookSrv.UnregisterEngine(name)
	}
	if rt.bridgeSrv != nil {
		rt.bridgeSrv.UnregisterEngine(name)
	}
	if rt.hbSched != nil {
		rt.hbSched.Unregister(name)
	}
	if rt.timerSched != nil {
		rt.timerSched.UnregisterEngine(name)
	}
	if rt.cronSched != nil {
		rt.cronSched.UnregisterEngine(name)
	}
}

// HotRemove stops a running project that was taken out of config.toml, without a restart: the
// services forget it first (no new messages, jobs or API calls reach it), then its engine stops
// (platforms disconnect, agent sessions close). The other projects are not touched. The error
// says why it is still running (or may not have stopped cleanly); a restart then finishes it.
func (rt *projectRuntime) HotRemove(name string) error {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.ready {
		return errors.New("the service is starting or stopping")
	}
	e, ok := rt.engines[name]
	if !ok {
		return fmt.Errorf("project %q is not running", name)
	}
	rt.unwireProject(name)
	delete(rt.engines, name)
	delete(rt.startedEntries, e)
	for i, x := range rt.all {
		if x == e {
			rt.all = append(rt.all[:i:i], rt.all[i+1:]...)
			break
		}
	}
	if err := e.Stop(); err != nil {
		slog.Error("hot remove: project did not stop cleanly", "project", name, "error", err)
		return fmt.Errorf("stop: %w", err)
	}
	slog.Info("hot remove: project stopped", "project", name)
	return nil
}
