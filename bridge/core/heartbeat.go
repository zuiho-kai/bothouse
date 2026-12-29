package core

import (
	"context"
	"crypto/rand"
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
	clock     *NextClock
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

	// Next dispatches asynchronously. Ignore replaced registrations and coalesce
	// overlapping beats into one, as the legacy ticker did while a turn ran.
	revision   uint64
	running    bool
	pending    bool
	cancelWait context.CancelFunc // only the automatic beat waiting for its session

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

// UseNextClock selects the shared clock before the scheduler starts.
func (hs *HeartbeatScheduler) UseNextClock(clock *NextClock) { hs.clock = clock }

// Register adds a heartbeat entry for a project. Call before Start().
func (hs *HeartbeatScheduler) Register(project string, cfg HeartbeatConfig, engine *Engine, workDir string) {
	hs.register(project, cfg, engine, workDir, false)
}

// RegisterAndStart adds a heartbeat entry for a project loaded while the scheduler is already
// running (hot loading) and starts only that entry; Start would start every entry again.
func (hs *HeartbeatScheduler) RegisterAndStart(project string, cfg HeartbeatConfig, engine *Engine, workDir string) error {
	return hs.register(project, cfg, engine, workDir, true)
}

func (hs *HeartbeatScheduler) register(project string, cfg HeartbeatConfig, engine *Engine, workDir string, start bool) error {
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
		return nil
	}
	entry := hs.newEntryLocked(project, cfg.SessionKey)
	entry.origSessionKey = orig
	entry.paused = saved.Paused
	entry.since = saved.Since
	if saved.IntervalMins > 0 {
		entry.config.IntervalMins = saved.IntervalMins
	}
	if start && !hs.stopped {
		if err := hs.startEntry(entry); err != nil {
			delete(hs.entries, project)
			delete(hs.hosts, project)
			return err
		}
	}
	return nil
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
		hs.stopEntry(entry)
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
	newEntry := entry == nil
	if newEntry {
		entry = hs.newEntryLocked(project, sessionKey)
	}
	interval := entry.config.IntervalMins
	if mins > 0 {
		interval = mins
	}
	if hs.started && !hs.stopped {
		d := time.Duration(interval) * time.Minute
		if err := hs.scheduleEntry(entry, d, d); err != nil {
			if newEntry {
				delete(hs.entries, project)
			}
			return err
		}
	}
	entry.config.SessionKey = sessionKey
	entry.config.IntervalMins = interval
	entry.paused = false
	entry.since = time.Now()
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
func (hs *HeartbeatScheduler) Start() error {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	hs.started = true
	var startErr error
	for _, entry := range hs.entries {
		startErr = errors.Join(startErr, hs.startEntry(entry))
	}
	if len(hs.entries) > 0 {
		slog.Info("heartbeat: scheduler started", "entries", len(hs.entries))
	}
	return startErr
}

func (hs *HeartbeatScheduler) startEntry(entry *heartbeatEntry) error {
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
	state := "running"
	if entry.paused {
		state = "paused"
	} else if err := hs.scheduleEntry(entry, first, interval); err != nil {
		entry.paused = true
		return err
	}
	slog.Info("heartbeat: started",
		"project", entry.project,
		"interval", interval,
		"state", state,
		"session_key", entry.config.SessionKey,
		"only_when_idle", entry.config.OnlyWhenIdle,
	)
	return nil
}

// scheduleEntry and stopEntry are called with hs.mu held. The first interval
// can be shorter when restoring the last beat from disk.
func (hs *HeartbeatScheduler) scheduleEntry(entry *heartbeatEntry, first, interval time.Duration) error {
	if hs.clock == nil {
		if entry.ticker == nil {
			entry.ticker = time.NewTicker(first)
			go hs.run(entry)
		} else {
			entry.ticker.Reset(first)
		}
		return nil
	}
	revision := entry.revision + 1
	err := hs.clock.Set("heartbeat:"+entry.project, time.Now().Add(first), func(at time.Time) time.Time {
		return at.Add(interval)
	}, func(time.Time) { hs.tick(entry, revision) })
	if err != nil {
		return fmt.Errorf("heartbeat: schedule %q: %w", entry.project, err)
	}
	entry.revision = revision
	entry.pending = false
	return nil
}

func (hs *HeartbeatScheduler) stopEntry(entry *heartbeatEntry) {
	if entry.cancelWait != nil {
		entry.cancelWait()
	}
	if hs.clock != nil {
		hs.clock.Remove("heartbeat:" + entry.project)
		entry.pending = false
	} else if entry.ticker != nil {
		entry.ticker.Stop()
	}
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
		hs.stopEntry(entry)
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
	hs.stopEntry(entry)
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
	interval := time.Duration(entry.config.IntervalMins) * time.Minute
	if hs.started && !hs.stopped {
		if err := hs.scheduleEntry(entry, interval, interval); err != nil {
			slog.Error("heartbeat: cannot resume", "project", project, "error", err)
			return false
		}
	}
	entry.paused = false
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
	interval := time.Duration(mins) * time.Minute
	if hs.started && !hs.stopped && !entry.paused {
		if err := hs.scheduleEntry(entry, interval, interval); err != nil {
			slog.Error("heartbeat: cannot change interval", "project", project, "error", err)
			return false
		}
	}
	entry.config.IntervalMins = mins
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
			hs.tick(entry, 0)
		}
	}
}

func (hs *HeartbeatScheduler) tick(entry *heartbeatEntry, revision uint64) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if hs.stopped || entry.paused || hs.entries[entry.project] != entry || revision != entry.revision {
		return
	}
	if entry.ticker != nil {
		entry.ticker.Reset(time.Duration(entry.config.IntervalMins) * time.Minute)
	}
	if entry.running {
		entry.pending = true
		return
	}
	for entry.engine == nil || !entry.engine.IsPaused() {
		entry.since = time.Now()
		if entry.config.SessionKey != entry.origSessionKey {
			_ = hs.persistLocked()
		}
		entry.running = true
		hs.mu.Unlock()
		hs.execute(entry, false)
		hs.mu.Lock()
		entry.cancelWait = nil
		entry.running = false
		if !entry.pending {
			return
		}
		entry.pending = false
	}
}

func (hs *HeartbeatScheduler) execute(entry *heartbeatEntry, manual bool) {
	wait, cancel := context.WithCancel(context.Background())
	defer cancel()
	hs.mu.Lock()
	if hs.stopped || hs.entries[entry.project] != entry || (!manual && entry.paused) {
		hs.mu.Unlock()
		return
	}
	if !manual {
		// Pause revokes only the reservation. An admitted turn keeps its own deadline.
		entry.cancelWait = cancel
	}
	cfg := entry.config
	hs.mu.Unlock()

	if cfg.OnlyWhenIdle {
		session := folderOrOwnRoute(entry.engine, cfg.SessionKey).sessions.GetOrCreateActive(cfg.SessionKey)
		if !session.TryLock() {
			slog.Debug("heartbeat: session busy, skipping", "project", entry.project, "session_key", cfg.SessionKey)
			hs.mu.Lock()
			entry.skippedBusy++
			hs.mu.Unlock()
			return
		}
		session.Unlock()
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
	runID := heartbeatRunID(cfg.SessionKey)
	if entry.engine.next != nil {
		// TriggerNow can overlap a scheduled beat on the same session.
		runID += ":" + rand.Text()
	}
	done := make(chan error, 1)
	go func() {
		done <- entry.engine.executeHeartbeatTurn(cfg.SessionKey, prompt, cfg.Silent, "", runID, wait.Done())
	}()

	var err error
	defer entry.engine.armScheduledTurnWarning(runID, timeout).Stop()
	select {
	case err = <-done:
		if wait.Err() != nil && errors.Is(err, context.Canceled) {
			return
		}
	case <-entry.stopCh:
		return
	case <-time.After(timeout):
		cancel()
		err = fmt.Errorf("heartbeat timed out after %v", timeout)
		entry.engine.StopScheduledTurn(runID)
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
