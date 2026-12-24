package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// HeartbeatConfig holds runtime heartbeat settings for a single project.
type HeartbeatConfig struct {
	Enabled      bool
	IntervalMins int
	OnlyWhenIdle bool
	SessionKey   string
	Prompt       string // explicit prompt; empty = read HEARTBEAT.md
	Silent       bool   // suppress "💓" notification
	TimeoutMins  int
	// Check is an opt-in shell probe for scheduled beats. Empty stdout means no work;
	// non-empty output means work, errors mean run the heartbeat, and identical output is not deduplicated.
	Check string
}

// HeartbeatStatus is returned by the /heartbeat command.
type HeartbeatStatus struct {
	Enabled      bool
	Paused       bool
	IntervalMins int
	OnlyWhenIdle bool
	SessionKey   string
	Silent       bool
	RunCount     int
	ErrorCount   int
	SkippedBusy  int
	LastRun      time.Time
	LastError    string
	// Problem says why a heartbeat that is on does not run: "member_paused", "channel_gone" or "".
	Problem string
}

// heartbeatPersisted is the JSON-serialisable per-project state.
type heartbeatPersisted struct {
	Paused       bool `json:"paused"`
	IntervalMins int  `json:"interval_mins,omitempty"`
	// SessionKey: switched on in the UI, for this chat (config.toml has no heartbeat, or another chat).
	SessionKey string `json:"session_key,omitempty"`
	// Since: the last beat (or the last change), so a restart does not start the interval over.
	Since time.Time `json:"since,omitzero"`
}

// heartbeatHost is a registered project, heartbeat or not: what Set needs to start one.
type heartbeatHost struct {
	config  HeartbeatConfig // as in config.toml, defaults filled in
	engine  *Engine
	workDir string
}

// HeartbeatScheduler manages periodic heartbeat execution across projects.
type HeartbeatScheduler struct {
	mu        sync.Mutex
	entries   map[string]*heartbeatEntry // project name → entry
	hosts     map[string]heartbeatHost   // every registered project
	started   bool
	stopCh    chan struct{}
	stopped   bool
	stateFile string // path to heartbeat_state.json; empty = no persistence
}

type heartbeatEntry struct {
	project string
	config  HeartbeatConfig
	engine  *Engine
	workDir string
	ticker  *time.Ticker
	stopCh  chan struct{}
	paused  bool

	origIntervalMins int    // interval from config, for detecting overrides
	origSessionKey   string // session key from config ("" = not on in config)
	since            time.Time

	// Runtime stats
	runCount    int
	errorCount  int
	skippedBusy int
	lastRun     time.Time
	lastError   string
}

func NewHeartbeatScheduler(dataDir string) *HeartbeatScheduler {
	hs := &HeartbeatScheduler{
		entries: make(map[string]*heartbeatEntry),
		hosts:   make(map[string]heartbeatHost),
		stopCh:  make(chan struct{}),
	}
	if dataDir != "" {
		hs.stateFile = filepath.Join(dataDir, "heartbeat_state.json")
	}
	return hs
}

// Register adds a heartbeat entry for a project. Call before Start().
func (hs *HeartbeatScheduler) Register(project string, cfg HeartbeatConfig, engine *Engine, workDir string) {
	hs.register(project, cfg, engine, workDir, false)
}

// RegisterAndStart adds a heartbeat entry for a project loaded while the scheduler is already
// running (hot loading) and starts only that entry; Start would start every entry again.
func (hs *HeartbeatScheduler) RegisterAndStart(project string, cfg HeartbeatConfig, engine *Engine, workDir string) {
	hs.register(project, cfg, engine, workDir, true)
}

func (hs *HeartbeatScheduler) register(project string, cfg HeartbeatConfig, engine *Engine, workDir string, start bool) {
	if cfg.IntervalMins <= 0 {
		cfg.IntervalMins = 30
	}
	if cfg.TimeoutMins <= 0 {
		cfg.TimeoutMins = 30
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	hs.hosts[project] = heartbeatHost{config: cfg, engine: engine, workDir: workDir}

	saved := hs.loadStates()[project]
	if saved == nil {
		saved = &heartbeatPersisted{}
	}
	if !cfg.Enabled {
		cfg.SessionKey = ""
	}
	orig := cfg.SessionKey
	if saved.SessionKey != "" {
		cfg.SessionKey = saved.SessionKey
	}
	if cfg.SessionKey == "" {
		return
	}
	entry := hs.newEntryLocked(project, cfg.SessionKey)
	entry.origSessionKey = orig
	entry.paused = saved.Paused
	entry.since = saved.Since
	if saved.IntervalMins > 0 {
		entry.config.IntervalMins = saved.IntervalMins
	}
	if start && !hs.stopped {
		hs.startEntry(entry)
	}
}

// newEntryLocked adds the entry of a registered project. Caller holds hs.mu.
func (hs *HeartbeatScheduler) newEntryLocked(project, sessionKey string) *heartbeatEntry {
	host := hs.hosts[project]
	entry := &heartbeatEntry{
		project:          project,
		config:           host.config,
		engine:           host.engine,
		workDir:          host.workDir,
		stopCh:           make(chan struct{}),
		origIntervalMins: host.config.IntervalMins,
	}
	entry.config.Enabled = true
	entry.config.SessionKey = sessionKey
	hs.entries[project] = entry
	return entry
}

// Errors of Set.
var (
	ErrHeartbeatNoProject = errors.New("project is not running")
	ErrHeartbeatNoChannel = errors.New("no channel to wake up in")
)

// Set switches a project's heartbeat on (every mins minutes, in sessionKey) or off, from the UI. It takes effect at
// once and survives a restart. mins 0 and sessionKey "" keep what is set. An error means it is not on.
func (hs *HeartbeatScheduler) Set(project string, on bool, mins int, sessionKey string) error {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	host, ok := hs.hosts[project]
	if !ok {
		return ErrHeartbeatNoProject
	}
	entry := hs.entries[project]
	if !on {
		if entry == nil {
			return nil
		}
		entry.paused = true
		if entry.ticker != nil {
			entry.ticker.Stop()
		}
		return hs.persistLocked()
	}
	if sessionKey == "" && entry != nil {
		sessionKey = entry.config.SessionKey
	}
	if sessionKey == "" {
		return ErrHeartbeatNoChannel
	}
	if host.engine != nil {
		if err := heartbeatTarget(host.engine, sessionKey); err != nil {
			return err
		}
	}
	if entry == nil {
		entry = hs.newEntryLocked(project, sessionKey)
	}
	entry.config.SessionKey = sessionKey
	if mins > 0 {
		entry.config.IntervalMins = mins
	}
	entry.paused = false
	entry.since = time.Now()
	switch {
	case entry.ticker != nil:
		entry.ticker.Reset(time.Duration(entry.config.IntervalMins) * time.Minute)
	case hs.started && !hs.stopped:
		hs.startEntry(entry)
	}
	slog.Info("heartbeat: set", "project", project, "interval_mins", entry.config.IntervalMins, "session_key", sessionKey)
	return hs.persistLocked()
}

// heartbeatTarget reports whether a heartbeat could post to sessionKey.
func heartbeatTarget(e *Engine, sessionKey string) error {
	p, name, key := e.sessionKeyPlatform(sessionKey)
	if p == nil {
		return fmt.Errorf("platform %q not found for session %q", name, sessionKey)
	}
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q does not support proactive messaging (heartbeat)", name)
	}
	_, err := rc.ReconstructReplyCtx(key)
	return err
}

// lastUserChat is the chat a person last spoke in, "" when nobody has: where a heartbeat set outside a chat goes.
func lastUserChat(e *Engine) string {
	best, at := "", time.Time{}
	for _, key := range e.sessions.UserKeys() {
		if heartbeatTarget(e, key) != nil {
			continue
		}
		for _, s := range e.sessions.ListSessions(key) {
			s.mu.Lock()
			t := s.LastUserActivity
			s.mu.Unlock()
			if t.After(at) {
				best, at = key, t
			}
		}
	}
	return best
}

// Start begins all registered heartbeat tickers.
func (hs *HeartbeatScheduler) Start() {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	hs.started = true
	for _, entry := range hs.entries {
		hs.startEntry(entry)
	}
	if len(hs.entries) > 0 {
		slog.Info("heartbeat: scheduler started", "entries", len(hs.entries))
	}
}

func (hs *HeartbeatScheduler) startEntry(entry *heartbeatEntry) {
	interval := time.Duration(entry.config.IntervalMins) * time.Minute
	first := interval
	if !entry.since.IsZero() {
		// A beat that came due while the bridge was down comes a minute after the start.
		left := interval - time.Since(entry.since)
		if left < time.Minute {
			left = time.Minute
		}
		if left < first {
			first = left
		}
	}
	entry.ticker = time.NewTicker(first)
	go hs.run(entry)
	state := "running"
	if entry.paused {
		state = "paused"
	}
	slog.Info("heartbeat: started",
		"project", entry.project,
		"interval", interval,
		"state", state,
		"session_key", entry.config.SessionKey,
		"only_when_idle", entry.config.OnlyWhenIdle,
	)
}

// Stop halts all heartbeat tickers.
func (hs *HeartbeatScheduler) Stop() {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if hs.stopped {
		return
	}
	hs.stopped = true
	close(hs.stopCh)
	for _, entry := range hs.entries {
		if entry.ticker != nil {
			entry.ticker.Stop()
		}
		select {
		case <-entry.stopCh:
		default:
			close(entry.stopCh)
		}
	}
}

// Status returns the heartbeat status for a project.
func (hs *HeartbeatScheduler) Status(project string) *HeartbeatStatus {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	entry, ok := hs.entries[project]
	if !ok {
		return nil
	}
	problem := ""
	if entry.engine != nil && !entry.paused {
		if entry.engine.IsPaused() {
			problem = "member_paused"
		} else if heartbeatTarget(entry.engine, entry.config.SessionKey) != nil {
			problem = "channel_gone"
		}
	}
	return &HeartbeatStatus{
		Problem:      problem,
		Enabled:      entry.config.Enabled,
		Paused:       entry.paused,
		IntervalMins: entry.config.IntervalMins,
		OnlyWhenIdle: entry.config.OnlyWhenIdle,
		SessionKey:   entry.config.SessionKey,
		Silent:       entry.config.Silent,
		RunCount:     entry.runCount,
		ErrorCount:   entry.errorCount,
		SkippedBusy:  entry.skippedBusy,
		LastRun:      entry.lastRun,
		LastError:    entry.lastError,
	}
}

// Pause temporarily stops heartbeat for a project without removing it.
func (hs *HeartbeatScheduler) Pause(project string) bool {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	entry, ok := hs.entries[project]
	if !ok {
		return false
	}
	if entry.paused {
		return true
	}
	entry.paused = true
	if entry.ticker != nil {
		entry.ticker.Stop()
	}
	slog.Info("heartbeat: paused", "project", project)
	_ = hs.persistLocked()
	return true
}

// Resume resumes a paused heartbeat.
func (hs *HeartbeatScheduler) Resume(project string) bool {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	entry, ok := hs.entries[project]
	if !ok {
		return false
	}
	if !entry.paused {
		return true
	}
	entry.paused = false
	interval := time.Duration(entry.config.IntervalMins) * time.Minute
	if entry.ticker != nil {
		entry.ticker.Reset(interval)
	}
	slog.Info("heartbeat: resumed", "project", project, "interval", interval)
	_ = hs.persistLocked()
	return true
}

// SetInterval changes the heartbeat interval for a project.
func (hs *HeartbeatScheduler) SetInterval(project string, mins int) bool {
	if mins <= 0 {
		return false
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	entry, ok := hs.entries[project]
	if !ok {
		return false
	}
	entry.config.IntervalMins = mins
	interval := time.Duration(mins) * time.Minute
	if entry.ticker != nil && !entry.paused {
		entry.ticker.Reset(interval)
	}
	slog.Info("heartbeat: interval changed", "project", project, "interval", interval)
	_ = hs.persistLocked()
	return true
}

// TriggerNow executes a heartbeat immediately (async).
func (hs *HeartbeatScheduler) TriggerNow(project string) bool {
	hs.mu.Lock()
	entry, ok := hs.entries[project]
	hs.mu.Unlock()
	if !ok {
		return false
	}
	go hs.execute(entry, true)
	return true
}

// ── persistence ──────────────────────────────────────────────

// loadStates reads the saved overrides of every project.
func (hs *HeartbeatScheduler) loadStates() map[string]*heartbeatPersisted {
	states := map[string]*heartbeatPersisted{}
	if hs.stateFile == "" {
		return states
	}
	data, err := os.ReadFile(hs.stateFile)
	if err != nil {
		return states
	}
	if err := json.Unmarshal(data, &states); err != nil || states == nil {
		return map[string]*heartbeatPersisted{}
	}
	return states
}

// persistLocked saves all project overrides to disk. Caller must hold hs.mu.
func (hs *HeartbeatScheduler) persistLocked() error {
	if hs.stateFile == "" {
		return nil
	}
	states := hs.loadStates() // a project that is not running now keeps its saved state
	for name, entry := range hs.entries {
		p := &heartbeatPersisted{Paused: entry.paused}
		if entry.config.IntervalMins != entry.origIntervalMins {
			p.IntervalMins = entry.config.IntervalMins
		}
		if entry.config.SessionKey != entry.origSessionKey {
			p.SessionKey = entry.config.SessionKey
			p.Since = entry.since
		}
		delete(states, name)
		if p.Paused || p.IntervalMins > 0 || p.SessionKey != "" {
			states[name] = p
		}
	}
	if len(states) == 0 {
		os.Remove(hs.stateFile)
		return nil
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		slog.Error("heartbeat: persist state failed", "error", err)
		return err
	}
	if err := AtomicWriteFile(hs.stateFile, data, 0o644); err != nil {
		slog.Error("heartbeat: write state file failed", "error", err)
		return err
	}
	return nil
}

// ── ticker loop ──────────────────────────────────────────────

func (hs *HeartbeatScheduler) run(entry *heartbeatEntry) {
	for {
		select {
		case <-hs.stopCh:
			return
		case <-entry.stopCh:
			return
		case <-entry.ticker.C:
			hs.mu.Lock()
			run := !entry.paused && (entry.engine == nil || !entry.engine.IsPaused())
			if !entry.paused {
				entry.ticker.Reset(time.Duration(entry.config.IntervalMins) * time.Minute)
			}
			if run {
				entry.since = time.Now()
				if entry.config.SessionKey != entry.origSessionKey {
					_ = hs.persistLocked()
				}
			}
			hs.mu.Unlock()
			if run {
				hs.execute(entry, false)
			}
		}
	}
}

func (hs *HeartbeatScheduler) execute(entry *heartbeatEntry, force bool) {
	hs.mu.Lock()
	cfg := entry.config
	hs.mu.Unlock()

	checkConfigured := strings.TrimSpace(cfg.Check) != ""
	if cfg.OnlyWhenIdle {
		sessions := folderOrOwnRoute(entry.engine, cfg.SessionKey).sessions
		var session *Session
		if checkConfigured {
			// A probe may end the beat before any turn exists, so do not create the main
			// session merely to ask whether it is busy.
			if id := sessions.ActiveSessionID(cfg.SessionKey); id != "" {
				session = sessions.FindByID(id)
			}
		} else {
			session = sessions.GetOrCreateActive(cfg.SessionKey)
		}
		if session != nil && !session.TryLock() {
			slog.Debug("heartbeat: session busy, skipping", "project", entry.project, "session_key", cfg.SessionKey)
			hs.mu.Lock()
			entry.skippedBusy++
			hs.mu.Unlock()
			return
		}
		if session != nil {
			session.Unlock()
		}
	}

	if checkConfigured && !force {
		out, err := entry.runCheck(cfg)
		switch {
		case err != nil:
			slog.Warn("heartbeat: check failed, running", "project", entry.project, "session_key", cfg.SessionKey, "error", err)
		case out == "":
			slog.Info("heartbeat: check reported no work, skipped", "project", entry.project, "session_key", cfg.SessionKey)
			return
		default:
			slog.Info("heartbeat: check reported work", "project", entry.project, "session_key", cfg.SessionKey, "output_len", len(out))
		}
	}

	prompt := cfg.Prompt
	if prompt == "" {
		prompt = readHeartbeatMD(entry.workDir)
	}
	if prompt == "" {
		prompt = entry.engine.i18n.T(MsgHeartbeatDefaultPrompt)
	}

	slog.Info("heartbeat: executing", "project", entry.project, "session_key", cfg.SessionKey, "prompt_len", len(prompt))

	timeout := time.Duration(cfg.TimeoutMins) * time.Minute
	done := make(chan error, 1)
	go func() {
		done <- entry.engine.ExecuteHeartbeat(cfg.SessionKey, prompt, cfg.Silent)
	}()

	var err error
	defer entry.engine.armScheduledTurnWarning(heartbeatRunID(cfg.SessionKey), timeout).Stop()
	select {
	case err = <-done:
	case <-time.After(timeout):
		err = fmt.Errorf("heartbeat timed out after %v", timeout)
		entry.engine.StopScheduledTurn(heartbeatRunID(cfg.SessionKey))
	}

	hs.mu.Lock()
	entry.runCount++
	entry.lastRun = time.Now()
	if err != nil {
		entry.errorCount++
		entry.lastError = err.Error()
		slog.Error("heartbeat: execution failed", "project", entry.project, "error", err)
	} else {
		entry.lastError = ""
		slog.Info("heartbeat: execution completed", "project", entry.project)
	}
	hs.mu.Unlock()
}

func readHeartbeatMD(workDir string) string {
	if workDir == "" {
		return ""
	}
	candidates := []string{
		filepath.Join(workDir, "HEARTBEAT.md"),
		filepath.Join(workDir, "heartbeat.md"),
	}
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err == nil {
			content := strings.TrimSpace(string(data))
			if content != "" {
				slog.Debug("heartbeat: loaded prompt from file", "path", path)
				return content
			}
		}
	}
	return ""
}
