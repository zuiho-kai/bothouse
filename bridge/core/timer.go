package core

import (
	"crypto/rand"
	"encoding/hex"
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

// TimerJob represents a persisted one-shot timer.
type TimerJob struct {
	TaskReview  *taskReviewRef `json:"task_review,omitempty"`
	ID          string         `json:"id"`
	Project     string         `json:"project"`
	SessionKey  string         `json:"session_key"`
	ScheduledAt time.Time      `json:"scheduled_at"` // absolute fire time
	Prompt      string         `json:"prompt"`
	Exec        string         `json:"exec,omitempty"`     // shell command; mutually exclusive with Prompt
	WorkDir     string         `json:"work_dir,omitempty"` // working directory for exec; empty = agent work_dir
	Description string         `json:"description"`
	Silent      *bool          `json:"silent,omitempty"` // suppress start and ⏳ progress notifications; nil = use global default
	Mute        bool           `json:"mute,omitempty"`   // suppress ALL messages (start + result)
	// InjectIfBusy: when the target session is mid-turn, write the prompt into that turn
	// instead of queuing a new one after it. Falls back to queuing when injection fails.
	InjectIfBusy bool `json:"inject_if_busy,omitempty"`
	// Handoff: the job wakes a workspace for a handed-over task (th give). Its turn is
	// work, not a routine timer, so it runs as user "handoff" and gets the automatic card.
	Handoff bool `json:"handoff,omitempty"`
	// Forward: a one-shot notice the lead forwards into a workspace (th say: the user's
	// new words for work already handed over). It is a delivery, not a status poll, so the
	// anti-spin guard lets it through (anti_spin.go); unlike Handoff it changes nothing about
	// the turn's user, card or inject-if-busy behaviour, so --interrupt still folds in.
	Forward bool `json:"forward,omitempty"`
	// Guard: the task board's handback guard timer (board.py arm_guard): wakes the lead once when
	// a workspace has not handed back in time. Not a status poll, so the anti-spin guard passes it.
	Guard bool `json:"guard,omitempty"`
	// TaskHandoff: the workspace task the process that set the job was started for (its
	// CC_HANDOFF), when the job wakes that process's own session. The job is delivered where
	// that task is when it comes due, not to whoever has the workspace then (team_task_timer.go).
	TaskHandoff string `json:"task_handoff,omitempty"`
	// A numbered supplement belongs to this exact handoff; it cannot follow a task to a new one.
	SupplementBoard int `json:"supplement_board,omitempty"`
	// WaitsTask: the job came due while its task was in no workspace; it stays pending until
	// the next turn of this task-board item starts (releaseTaskTimers).
	WaitsTask int `json:"waits_task,omitempty"`
	// WaitUserQuiet: a wake that is not the user (workspace handback, dispatch receipt) waits
	// until the user has stopped talking in the session (holdForUser).
	WaitUserQuiet bool `json:"wait_user_quiet,omitempty"`
	// ReportID ties a workspace-handback wake to its pending-record entry (team_report_delivery.go).
	ReportID string `json:"report_id,omitempty"`
	// OwnerOnly: set on the failure wake of an owner-only cron job; it waits out its own
	// project's cooldown quietly instead of running on a teammate.
	OwnerOnly   bool   `json:"owner_only,omitempty"`
	SessionMode string `json:"session_mode,omitempty"` // "" or "reuse" = share active session; "new_per_run" = fresh session each run
	// Model: the agent model a new_per_run turn starts on instead of the session's ("" = as
	// usual). Set for a task review on a tier model ([team_review] simple_model/complex_model),
	// and for an acceptance wake (ReportID), whose shared session is switched to it (#2371).
	Model       string    `json:"model,omitempty"`
	Mode        string    `json:"mode,omitempty"`         // permission mode override; "" = use project default
	TimeoutMins *int      `json:"timeout_mins,omitempty"` // nil = default 30m; 0 = no limit; >0 = minutes
	CreatedAt   time.Time `json:"created_at"`
	Fired       bool      `json:"fired"`
	FiredAt     time.Time `json:"fired_at,omitempty"`
	LastError   string    `json:"last_error,omitempty"`

	// ReplyBoard: the task-board item a lead's turn on a workspace handback reports on; the
	// turn's posts are recorded under it (reply_task.go).
	ReplyBoard    int    `json:"reply_board,omitempty"`
	FollowVersion string `json:"follow_version,omitempty"`

	// resume: set (in memory only) when the job delivers a #624 K4 turn resume.
	resume *turnResumeDelivery
	// The running copy may wait for a busy session until deletion, timeout or handover.
	waitStop <-chan struct{}
	handover <-chan struct{} // scheduler exits, so an unstarted reservation can be replayed
}

// IsShellJob returns true if the job runs a shell command directly.
func (j *TimerJob) IsShellJob() bool {
	return j.Exec != ""
}

const defaultTimerJobTimeout = 30 * time.Minute

// acceptBusyRetry: how soon an acceptance wake that found its session busy tries again.
const acceptBusyRetry = 20 * time.Second

// ExecutionTimeout returns how long the scheduler waits for the job goroutine to finish.
func (j *TimerJob) ExecutionTimeout() time.Duration {
	if j.TimeoutMins == nil {
		return defaultTimerJobTimeout
	}
	if *j.TimeoutMins <= 0 {
		return 0
	}
	return time.Duration(*j.TimeoutMins) * time.Minute
}

// UsesNewSessionPerRun reports whether the timer should use a new engine session.
func (j *TimerJob) UsesNewSessionPerRun() bool {
	return NormalizeCronSessionMode(j.SessionMode) == "new_per_run"
}

func validateTimerJob(j *TimerJob) error {
	if strings.TrimSpace(j.SessionKey) == "" {
		return fmt.Errorf("session_key is required")
	}
	if j.ScheduledAt.IsZero() {
		return fmt.Errorf("scheduled_at is required")
	}
	if j.Prompt == "" && j.Exec == "" {
		return fmt.Errorf("either prompt or exec is required")
	}
	if j.Prompt != "" && j.Exec != "" {
		return fmt.Errorf("prompt and exec are mutually exclusive")
	}
	mode := NormalizeCronSessionMode(j.SessionMode)
	if mode != "" && mode != "reuse" && mode != "new_per_run" {
		return fmt.Errorf("invalid session_mode %q (want reuse, new_per_run, or new-per-run)", j.SessionMode)
	}
	if j.Mode != "" {
		switch j.Mode {
		case "default", "bypassPermissions", "acceptEdits", "plan", "auto", "dontAsk":
		default:
			return fmt.Errorf("invalid mode %q", j.Mode)
		}
	}
	if j.TimeoutMins != nil && *j.TimeoutMins < 0 {
		return fmt.Errorf("timeout_mins must be >= 0")
	}
	return nil
}

// TimerStore persists timer jobs to a JSON file.
type TimerStore struct {
	path string
	mu   sync.Mutex
	jobs []*TimerJob
}

func NewTimerStore(dataDir string) (*TimerStore, error) {
	dir := filepath.Join(dataDir, "timers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "jobs.json")
	s := &TimerStore{path: path}
	s.load()
	return s, nil
}

func (s *TimerStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	if err := json.Unmarshal(data, &s.jobs); err != nil {
		slog.Error("timer: failed to load jobs", "path", s.path, "error", err)
		return
	}
	changed, pruned := s.pruneJobsLocked(time.Now(), data, nil)
	if changed {
		if err := s.save(); err != nil {
			slog.Warn("timer: failed to save after startup prune", "error", err)
		} else {
			slog.Info("timer: pruned loaded jobs", "pruned", pruned, "remaining", len(s.jobs))
		}
	}
}

// firedTimerKeep is how long a fired job stays in the store. A fired job is only read as a
// receipt (the same wake is not queued twice: handback, quota takeover) and by the anti-spin
// guard (antiSpinWindow), both within hours; a week also leaves last week's errors to look at.
// The store used to keep every fired job for good and rewrote the whole file on each change.
const firedTimerKeep = 7 * 24 * time.Hour

// timerPruneBackupSuffix names the one-time backup kept beside jobs.json before existing fired
// records are first stripped or pruned.
const timerPruneBackupSuffix = ".pre-prune.bak"

// timerPruneInterval is how often TimerScheduler sweeps expired fired records.
// Source: 沿用每小时收口周期 teamWorkspaceReconcileEvery（1 小时），与 roundup 过期粒度一致。
var timerPruneInterval = teamWorkspaceReconcileEvery

// shouldStripFiredPrompt reports whether a fired job's Prompt should be cleared. Keeping Prompt
// for timerPruneInterval (1h, matching teamWorkspaceReconcileEvery) preserves it for in-flight or
// queued turns and immediate post-fire readers; records with a zero FiredAt are stripped at once.
func shouldStripFiredPrompt(j *TimerJob, now time.Time) bool {
	if j == nil || !j.Fired || j.Prompt == "" {
		return false
	}
	return j.FiredAt.IsZero() || now.Sub(j.FiredAt) > timerPruneInterval
}

func shouldPruneFiredJob(j *TimerJob, now time.Time, keepReview func(*TimerJob) bool) bool {
	if j == nil || !j.Fired {
		return false
	}
	if j.TaskReview == nil {
		return !j.FiredAt.IsZero() && now.Sub(j.FiredAt) > firedTimerKeep
	}
	if j.TaskReview.Stage == "roundup" {
		// Roundups expire by hour in prepareTaskReview (teamWorkspaceReconcileEvery), so after
		// firedTimerKeep they never deduplicate another run.
		firedAt := j.FiredAt
		if firedAt.IsZero() {
			firedAt = j.TaskReview.Hour
		}
		return !firedAt.IsZero() && now.Sub(firedAt) > firedTimerKeep
	}
	if j.FiredAt.IsZero() || now.Sub(j.FiredAt) <= firedTimerKeep {
		return false
	}
	if keepReview == nil {
		return false
	}
	return !keepReview(j)
}

func (s *TimerStore) ensurePruneBackupLocked(raw []byte) error {
	bak := s.path + timerPruneBackupSuffix
	if info, err := os.Stat(bak); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("timer backup path %s is not a regular file", bak)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat timer backup %s: %w", bak, err)
	}
	if raw == nil {
		var readErr error
		raw, readErr = os.ReadFile(s.path)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				return nil
			}
			return fmt.Errorf("read timer store for backup %s: %w", s.path, readErr)
		}
	}
	if err := AtomicWriteFile(bak, raw, 0o644); err != nil {
		return fmt.Errorf("write timer backup %s: %w", bak, err)
	}
	slog.Info("timer: backed up jobs before pruning", "path", bak)
	return nil
}

// pruneJobsLocked strips expired Prompts from fired jobs and drops expired fired receipts. If
// anything would change, it writes the one-time backup first and skips cleanup if the backup fails.
func (s *TimerStore) pruneJobsLocked(now time.Time, raw []byte, keepReview func(*TimerJob) bool) (changed bool, pruned int) {
	needsChange := false
	for _, j := range s.jobs {
		if shouldPruneFiredJob(j, now, keepReview) || shouldStripFiredPrompt(j, now) {
			needsChange = true
			break
		}
	}
	if !needsChange {
		return false, 0
	}
	if err := s.ensurePruneBackupLocked(raw); err != nil {
		slog.Error("timer: backup failed, skipping prune", "error", err)
		return false, 0
	}
	kept := s.jobs[:0]
	for _, j := range s.jobs {
		if shouldPruneFiredJob(j, now, keepReview) {
			pruned++
			continue
		}
		if shouldStripFiredPrompt(j, now) {
			cp := *j
			cp.Prompt = ""
			j = &cp
			changed = true
		}
		kept = append(kept, j)
	}
	if pruned > 0 {
		changed = true
	}
	clear(s.jobs[len(kept):])
	s.jobs = kept
	return changed, pruned
}

// Prune strips prompts from fired jobs, removes expired fired receipts (keeping TaskReview
// receipts still active on the task board per keepReview), and saves only when something changed.
func (s *TimerStore) Prune(now time.Time, keepReview func(*TimerJob) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed, pruned := s.pruneJobsLocked(now, nil, keepReview)
	if !changed {
		return 0
	}
	if err := s.save(); err != nil {
		slog.Warn("timer: failed to save after prune", "error", err)
	}
	return pruned
}

func (s *TimerStore) save() error {
	data, err := json.MarshalIndent(s.jobs, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(s.path, data, 0o644)
}

func (s *TimerStore) Add(job *TimerJob) error {
	_, err := s.add(job, false)
	return err
}

// add can transfer a durable handback wake once by ID. Failed writes must not
// leave a memory-only job that a later retry mistakes for durable acceptance.
func (s *TimerStore) add(job *TimerJob, once bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if once {
		for _, existing := range s.jobs {
			if existing.ID == job.ID {
				return false, nil
			}
		}
	}
	s.jobs = append(s.jobs, job)
	if err := s.save(); err != nil {
		s.jobs = s.jobs[:len(s.jobs)-1]
		return false, err
	}
	return true, nil
}

// addKeepUnsaved is add for a wake that must happen even when it cannot be written
// down (#3053: the data disk was full, jobs.json could not be saved, and the cron
// failure wake was dropped). The job stays in memory and runs; only a restart
// before it fires loses it. The save error is returned for logging, not as refusal.
func (s *TimerStore) addKeepUnsaved(job *TimerJob, once bool) (added bool, saveErr error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if once {
		for _, existing := range s.jobs {
			if existing.ID == job.ID {
				return false, nil
			}
		}
	}
	s.jobs = append(s.jobs, job)
	return true, s.save()
}

func (s *TimerStore) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, j := range s.jobs {
		if j.ID == id {
			s.jobs = append(s.jobs[:i], s.jobs[i+1:]...)
			if err := s.save(); err != nil {
				slog.Warn("timer: failed to save after remove", "error", err)
			}
			return true
		}
	}
	return false
}

func (s *TimerStore) SetMute(id string, mute bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			j.Mute = mute
			if err := s.save(); err != nil {
				slog.Warn("timer: save after mute toggle", "error", err)
			}
			return true
		}
	}
	return false
}

func (s *TimerStore) MarkFired(id string, err error) {
	s.markFired(id, nil, err)
}

// A completed callback may outlive deletion and reuse of its public ID.
func (s *TimerStore) markFired(id string, expected *TimerJob, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, j := range s.jobs {
		if j != nil && j.ID == id && (expected == nil || j == expected) {
			// Replace with a copy rather than mutating in place so in-flight readers
			// (timed-out runs, Start's noticeMissed) keep seeing their captured struct.
			cp := *j
			cp.Fired = true
			cp.FiredAt = time.Now()
			if err != nil {
				cp.LastError = err.Error()
			} else {
				cp.LastError = ""
			}
			s.jobs[i] = &cp
			if saveErr := s.save(); saveErr != nil {
				slog.Warn("timer: failed to save after mark fired", "error", saveErr)
			}
			return true
		}
	}
	return false
}

func (s *TimerStore) List() []*TimerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*TimerJob, len(s.jobs))
	copy(out, s.jobs)
	return out
}

func (s *TimerStore) ListByProject(project string) []*TimerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*TimerJob
	for _, j := range s.jobs {
		if j.Project == project {
			out = append(out, j)
		}
	}
	return out
}

func (s *TimerStore) ListBySessionKey(sessionKey string) []*TimerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*TimerJob
	for _, j := range s.jobs {
		if j.SessionKey == sessionKey {
			out = append(out, j)
		}
	}
	return out
}

func (s *TimerStore) Get(id string) *TimerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// ListPending returns all non-fired timer jobs.
func (s *TimerStore) ListPending() []*TimerJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*TimerJob
	for _, j := range s.jobs {
		if !j.Fired {
			out = append(out, j)
		}
	}
	return out
}

// A registration is also the identity checked by a callback racing a replacement.
type timerAlarm struct{ Stop func() bool }

// TimerScheduler runs persisted one-shot jobs on the shared Next clock or a local timer.
type TimerScheduler struct {
	reviewMu           sync.Mutex
	store              *TimerStore
	engines            map[string]*Engine
	mu                 sync.RWMutex
	clock              *NextClock
	timers             map[string]*timerAlarm // job ID → clock alarm or pending session wait
	callbacks          sync.WaitGroup         // scheduled callbacks, including in-flight store writers
	stopped            bool
	retiring           bool // stopped by Retire: the running turns go on in this process
	pruneStarted       bool
	pruneInterval      time.Duration
	stopCh             chan struct{}
	defaultSilent      bool
	defaultSessionMode string
}

// missedJobGracePeriod is how long after a missed fire time we still execute.
// Older missed jobs are logged and skipped.
const missedJobGracePeriod = 5 * time.Minute

func NewTimerScheduler(store *TimerStore) *TimerScheduler {
	return &TimerScheduler{
		store:   store,
		engines: make(map[string]*Engine),
		timers:  make(map[string]*timerAlarm),
		stopCh:  make(chan struct{}),
	}
}

// UseNextClock selects the shared clock before the scheduler accepts any jobs.
func (ts *TimerScheduler) UseNextClock(clock *NextClock) { ts.clock = clock }

func (ts *TimerScheduler) RegisterEngine(name string, e *Engine) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.engines[name] = e
}

// SetDefaultSilent sets the default silent mode for timer jobs.
// Must be called before Start (not safe for concurrent use).
func (ts *TimerScheduler) SetDefaultSilent(silent bool) {
	ts.defaultSilent = silent
}

// SetDefaultSessionMode sets the default session mode for timer jobs.
// Must be called before Start (not safe for concurrent use).
func (ts *TimerScheduler) SetDefaultSessionMode(mode string) {
	ts.defaultSessionMode = NormalizeCronSessionMode(mode)
}

// IsSilent returns whether the timer job should suppress the start notification.
func (ts *TimerScheduler) IsSilent(job *TimerJob) bool {
	if job.Silent != nil {
		return *job.Silent
	}
	return ts.defaultSilent
}

// UsesNewSession returns whether the job should create a fresh session.
func (ts *TimerScheduler) UsesNewSession(job *TimerJob) bool {
	if job.SessionMode != "" {
		return job.UsesNewSessionPerRun()
	}
	return ts.defaultSessionMode == "new_per_run"
}

func (ts *TimerScheduler) Start() error {
	ts.pruneFired(time.Now())
	jobs := ts.store.List()
	now := time.Now()
	var scheduled, missed, skipped int
	var startErr error
	restore := func(job *TimerJob, at time.Time) {
		ts.mu.Lock()
		defer ts.mu.Unlock()
		if err := ts.scheduleAtLocked(job, at, false); err != nil {
			startErr = errors.Join(startErr, err)
		}
	}
	for _, job := range jobs {
		if job.Fired {
			continue
		}
		delay := job.ScheduledAt.Sub(now)
		if job.WaitsTask > 0 {
			// Waits for its task, not for a time: looked at again now (deliverToTask), never stale.
			restore(job, now)
			scheduled++
		} else if delay <= 0 {
			// Past due
			// A workspace handback waiting for the lead (ReportID) is replayed however late: the
			// lead must be woken once to accept it (#1915: #1910's wake hit a restart and was dropped).
			if job.TaskReview != nil || job.ReportID != "" || job.FollowVersion != "" || -delay <= missedJobGracePeriod {
				// Just missed — fire immediately
				slog.Info("timer: firing missed job immediately", "id", job.ID, "overdue", -delay)
				restore(job, now)
				missed++
			} else {
				slog.Warn("timer: skipping stale job", "id", job.ID, "scheduled_at", job.ScheduledAt, "overdue", -delay)
				ts.store.markFired(job.ID, job, fmt.Errorf("missed by %v (stale)", -delay))
				skipped++
				ts.noticeMissed(job) // #1492: skipped is not silently gone
			}
		} else {
			restore(job, job.ScheduledAt)
			scheduled++
		}
	}
	ts.mu.RLock()
	engines := make([]*Engine, 0, len(ts.engines))
	for _, e := range ts.engines {
		engines = append(engines, e)
	}
	ts.mu.RUnlock()
	for _, e := range engines {
		// A bridge that stopped between queueing a workspace handback and its turn left the
		// report pending; post it now instead of waiting for another handback.
		e.recoverPendingReports(false)
	}
	ts.recoverBackgroundRuns()
	slog.Info("timer: scheduler started", "scheduled", scheduled, "missed_fired", missed, "skipped_stale", skipped, "total", len(jobs))
	ts.mu.Lock()
	if !ts.stopped && !ts.pruneStarted {
		ts.pruneStarted = true
		interval := ts.pruneInterval
		if interval <= 0 {
			interval = timerPruneInterval
		}
		if ts.clock != nil {
			err := ts.clock.Set("timer-prune", time.Now().Add(interval), func(now time.Time) time.Time {
				return now.Add(interval)
			}, func(time.Time) {
				ts.mu.Lock()
				if ts.stopped {
					ts.mu.Unlock()
					return
				}
				ts.callbacks.Add(1)
				ts.mu.Unlock()
				defer ts.callbacks.Done()
				ts.pruneFired(time.Now())
			})
			if err != nil {
				ts.pruneStarted = false
				startErr = errors.Join(startErr, fmt.Errorf("timer: schedule pruning: %w", err))
			}
		} else {
			ts.callbacks.Add(1)
			go ts.pruneLoop(interval)
		}
	}
	ts.mu.Unlock()
	return startErr
}

func (ts *TimerScheduler) pruneLoop(interval time.Duration) {
	defer ts.callbacks.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ts.stopCh:
			return
		case <-ticker.C:
			ts.pruneFired(time.Now())
		}
	}
}

func (ts *TimerScheduler) pruneFired(now time.Time) {
	if ts.store == nil {
		return
	}
	pruned := ts.store.Prune(now, ts.taskReviewKeeper())
	if pruned > 0 {
		slog.Info("timer: pruned expired jobs", "pruned", pruned)
	}
}

// taskReviewKeeper reports whether an expired TaskReview receipt still matches an open
// handback on board.jsonl (ID + ReturnedAt, or Paused key for legacy paused-question receipts).
// Unlike taskReviewPending, paused items with the same ReturnedAt stay protected so resuming
// them does not re-emit reminders. Returns nil when no board is registered or a board fails to read.
func (ts *TimerScheduler) taskReviewKeeper() func(*TimerJob) bool {
	ts.mu.RLock()
	var dirs []string
	seen := make(map[string]bool)
	for _, e := range ts.engines {
		if e != nil && e.team != nil && e.team.dir != "" {
			d := filepath.Clean(e.team.dir)
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	ts.mu.RUnlock()
	if len(dirs) == 0 {
		return nil
	}
	var open []teamTaskBoardItem
	for _, dir := range dirs {
		items, err := readTeamTaskBoardStrict(dir)
		if err != nil {
			slog.Warn("timer: cannot read task board during prune; keeping review receipts", "dir", dir, "error", err)
			return nil
		}
		open = append(open, items...)
	}
	return func(j *TimerJob) bool {
		if j == nil || j.TaskReview == nil {
			return false
		}
		ref := j.TaskReview
		for _, it := range open {
			if it.ID != ref.Board {
				continue
			}
			if !ref.ReturnedAt.IsZero() {
				if it.ReturnedAt.Equal(ref.ReturnedAt) {
					return true
				}
				continue
			}
			if ref.Paused != "" {
				if it.Paused != "" && taskPauseKey(it) == ref.Paused {
					return true
				}
				continue
			}
			return true
		}
		return false
	}
}

// Retire stops the scheduler of a process that hands over and only finishes its turns (#2481). A
// job whose turn runs here is done with; left pending, the next process ran it a second time (#2521).
func (ts *TimerScheduler) Retire() {
	ts.mu.Lock()
	ts.retiring = true
	ts.mu.Unlock()
	ts.Stop()
}

// leaveRunning: the scheduler stopped while the job runs. In a retiring process a job whose turn is
// in the journal counts as fired: the turn goes on there, and a crash resumes it from the journal.
func (ts *TimerScheduler) leaveRunning(e *Engine, job *TimerJob) {
	ts.mu.RLock()
	retiring := ts.retiring
	ts.mu.RUnlock()
	j := e.turnJournalStore()
	if !retiring || j == nil {
		return
	}
	for _, en := range j.List() {
		if en.TimerJobID == job.ID && !en.Held && ts.store.markFired(job.ID, job, nil) {
			slog.Info("timer: job left to its running turn", "id", job.ID)
			return
		}
	}
}

func (ts *TimerScheduler) Stop() {
	ts.mu.Lock()
	if !ts.stopped {
		ts.stopped = true
		close(ts.stopCh)
		if ts.clock != nil && ts.pruneStarted {
			ts.clock.Remove("timer-prune")
		}
		for id, t := range ts.timers {
			t.Stop()
			delete(ts.timers, id)
		}
	}
	ts.mu.Unlock()
	// A callback already admitted under ts.mu may still be writing to the store.
	ts.callbacks.Wait()
}

func (ts *TimerScheduler) AddJob(job *TimerJob) error {
	return ts.addJob(job, false)
}

func (ts *TimerScheduler) addJob(job *TimerJob, once bool) error {
	return ts.addJobWith(job, func() (bool, error) { return ts.store.add(job, once) })
}

// addJobUnsaved queues a one-shot job that must run even when jobs.json cannot be
// written (disk full, read-only data dir): a failed save is only a warning and the
// job runs from memory (#3053). Only the cron failure wake uses it; handback wakes
// keep addJob, whose callers rely on a nil error meaning the wake is on disk.
func (ts *TimerScheduler) addJobUnsaved(job *TimerJob) error {
	return ts.addJobWith(job, func() (bool, error) {
		added, saveErr := ts.store.addKeepUnsaved(job, true)
		if saveErr != nil {
			slog.Warn("timer: job not saved to disk; it runs from memory and is lost on restart", "id", job.ID, "error", saveErr)
		}
		return added, nil
	})
}

func (ts *TimerScheduler) addJobWith(job *TimerJob, add func() (bool, error)) error {
	if err := validateTimerJob(job); err != nil {
		return err
	}
	job.SessionMode = NormalizeCronSessionMode(job.SessionMode)
	ts.mu.Lock()
	if ts.stopped {
		ts.mu.Unlock()
		return fmt.Errorf("timer scheduler is stopped")
	}
	added, err := add()
	if err != nil {
		ts.mu.Unlock()
		return err
	}
	if !added {
		ts.mu.Unlock()
		return nil
	}
	if !job.ScheduledAt.After(time.Now()) {
		// Already due — fire immediately
		slog.Info("timer: new job already due, firing immediately", "id", job.ID)
	}
	if err := ts.scheduleAtLocked(job, job.ScheduledAt, false); err != nil {
		ts.store.Remove(job.ID)
		ts.mu.Unlock()
		return err
	}
	ts.mu.Unlock()
	ts.boardTouch(job) // maomao fork: channel task board
	return nil
}

func (ts *TimerScheduler) RemoveJob(id string) bool {
	defer ts.boardTouch(ts.store.Get(id)) // maomao fork: channel task board
	ts.mu.Lock()
	if t, ok := ts.timers[id]; ok {
		t.Stop()
		delete(ts.timers, id)
	}
	// The callback also takes ts.mu when it registers a session wait.
	// Removing the job here closes the gap between the two handles.
	removed := ts.store.Remove(id)
	ts.mu.Unlock()
	return removed
}

// boardTouch (maomao fork) refreshes the channel task board of the job's channel.
func (ts *TimerScheduler) boardTouch(job *TimerJob) {
	if job == nil {
		return
	}
	ts.mu.RLock()
	e := ts.engines[job.Project]
	ts.mu.RUnlock()
	boardTouchJob(e, job.SessionKey)
}

func (ts *TimerScheduler) SetMute(id string, mute bool) bool {
	return ts.store.SetMute(id, mute)
}

func (ts *TimerScheduler) Store() *TimerStore {
	return ts.store
}

// An accepted job delayed by cooldown, conversation or readiness must survive
// a transient failure to tell Next its new deadline.
func (ts *TimerScheduler) scheduleAt(job *TimerJob, delay time.Duration) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if err := ts.scheduleAtLocked(job, time.Now().Add(delay), true); err != nil {
		slog.Error("timer: pending job could not be scheduled", "id", job.ID, "error", err)
	}
}

// scheduleAtLocked admits callbacks under the same lock as Stop. A cancelled
// callback may already be queued, but cannot take ownership of a newer job.
func (ts *TimerScheduler) scheduleAtLocked(job *TimerJob, at time.Time, retry bool) error {
	if ts.stopped || (retry && ts.store.Get(job.ID) != job) {
		return nil
	}
	id := job.ID
	alarm := &timerAlarm{}
	fire := func() {
		ts.mu.Lock()
		if ts.stopped || ts.timers[id] != alarm {
			ts.mu.Unlock()
			return
		}
		delete(ts.timers, id)
		ts.callbacks.Add(1)
		ts.mu.Unlock()
		defer ts.callbacks.Done()
		ts.executeTimer(job)
	}
	if ts.clock != nil {
		key := "timer:" + id
		run := func(time.Time) { fire() }
		var err error
		if retry {
			err = ts.clock.SetPending(key, at, run)
		} else {
			err = ts.clock.Set(key, at, nil, run)
		}
		if err != nil {
			return fmt.Errorf("timer: schedule %q: %w", id, err)
		}
		alarm.Stop = func() bool { return ts.clock.Remove(key) }
	} else {
		if old := ts.timers[id]; old != nil {
			old.Stop()
		}
		alarm.Stop = time.AfterFunc(time.Until(at), fire).Stop
	}
	ts.timers[id] = alarm
	return nil
}

func (ts *TimerScheduler) executeJob(jobID string) {
	ts.executeTimer(ts.store.Get(jobID))
}

func (ts *TimerScheduler) executeTimer(job *TimerJob) {
	if job == nil || job.Fired || ts.store.Get(job.ID) != job {
		return
	}

	jobID := job.ID
	ts.mu.RLock()
	engine, ok := ts.engines[job.Project]
	ts.mu.RUnlock()

	if !ok {
		slog.Error("timer: project not found", "job", jobID, "project", job.Project)
		ts.store.markFired(jobID, job, fmt.Errorf("project %q not found", job.Project))
		return
	}
	if followSuperseded(engine, job, false) {
		ts.store.markFired(jobID, job, fmt.Errorf("goal follow-up superseded"))
		return
	}
	if !job.IsShellJob() {
		wait := engine.capacityWait(engine.admissionQuotaScope(engine.agent, job.SessionKey))
		// #2650: a plain reminder runs on a free teammate instead of waiting. Handoffs
		// and task reviews belong to the quota work takeover and keep waiting here.
		if wait > 0 && !job.Handoff && job.TaskReview == nil && !job.OwnerOnly {
			if peer := cooldownStandIn(engine, job.SessionKey); peer != nil {
				slog.Info("timer: teammate runs job during provider cooldown", "id", jobID, "project", job.Project, "stand_in", peer.name, "cooling_for", wait)
				notifyCooldownStandIn(engine, peer, false, jobID, job.SessionKey, cooldownJobName(job.Description, job.Prompt), wait)
				engine = peer
				wait = 0
			}
		}
		if wait > 0 {
			slog.Info("timer: delaying job until provider cooldown ends", "id", jobID, "project", job.Project, "delay", wait)
			if job.Handoff {
				noteHandoffQuotaHeld(engine, job.SessionKey, time.Now(), wait)
			} else if !job.OwnerOnly {
				notifyCooldownSkip(engine, false, jobID, job.SessionKey, cooldownJobName(job.Description, job.Prompt), wait)
			}
			ts.scheduleAt(job, wait)
			return
		}
		if job.Handoff {
			if id := clearHandoffQuotaHeld(engine, job.SessionKey); id > 0 {
				slog.Info("timer: held handoff dropped; its task waits for the cooldown and its wait retry hands it back", "id", jobID, "board", id, "session", job.SessionKey)
				ts.store.markFired(jobID, job, fmt.Errorf("task #%d is handed back by its wait retry", id))
				return
			}
		}
	}

	if ts.holdForUser(engine, job) || ts.holdGuardWhileWorking(engine, job) {
		return
	}
	if step, reason := goalWakeSuperseded(engine, job); reason != "" {
		goal := job.ReplyBoard
		slog.Info("timer: goal step wake skipped", "id", jobID, "goal", goal, "step", step, "reason", reason)
		ts.store.markFired(jobID, job, fmt.Errorf("goal #%d wake skipped: %s (step #%d)", goal, reason, step))
		return
	}
	if !ts.deliverToTask(engine, job) {
		return
	}

	slog.Info("timer: executing job", "id", jobID, "project", job.Project, "prompt", truncateStr(job.Prompt, 60))

	run := job
	var waiting *timerAlarm
	if engine.next != nil {
		// The clock has fired, but a busy conversation may keep the ticket
		// queued. Keep its cancellation handle until this attempt returns.
		stop, handover := make(chan struct{}), make(chan struct{})
		attempt := *job
		attempt.waitStop, attempt.handover = stop, handover
		run = &attempt
		ts.mu.Lock()
		if ts.stopped || ts.store.Get(jobID) != job {
			ts.mu.Unlock()
			return
		}
		waiting = &timerAlarm{Stop: func() bool {
			// RemoveJob and Stop serialize here. Only Stop permits replay.
			if ts.stopped {
				close(handover)
			}
			close(stop)
			return true
		}}
		ts.timers[jobID] = waiting
		ts.mu.Unlock()
	}
	done := make(chan error, 1)
	go func() {
		done <- engine.ExecuteTimerJob(run)
	}()

	var err error
	var deadline <-chan time.Time
	timeout := job.ExecutionTimeout()
	if timeout > 0 {
		warn := engine.armScheduledTurnWarning(job.ID, timeout)
		defer warn.Stop()
		deadline = time.After(timeout)
	}
	var timedOut bool
	select {
	case err = <-done:
	case <-ts.stopCh:
		ts.leaveRunning(engine, job)
		return // otherwise leave the interrupted job pending; Engine.Stop owns its turn
	case <-deadline:
		timedOut = true
	}
	if waiting != nil {
		ts.mu.Lock()
		if ts.timers[jobID] != waiting {
			ts.mu.Unlock()
			return // deleted or replaced: no stale receipt, timeout or retry
		}
		delete(ts.timers, jobID)
		if timedOut {
			waiting.Stop()
		}
		ts.mu.Unlock()
	}
	if timedOut {
		err = fmt.Errorf("job timed out after %v", timeout)
		engine.StopScheduledTurn(job.ID)
	}

	if errors.Is(err, errScheduledCompleted) {
		// The previous bridge finished this occurrence before it could save the receipt.
		ts.store.markFired(jobID, job, nil)
		return
	}
	if errors.Is(err, errScheduledDuplicate) {
		return // the original turn owns the receipt
	}
	if errors.Is(err, errTimerQuotaCooling) {
		// The cooldown began between the scheduler's check and the run: the job did
		// not run, so wait it out instead of marking it fired (#1492).
		wait := engine.capacityWait(engine.admissionQuotaScope(engine.agent, job.SessionKey))
		slog.Info("timer: cooldown began before the run; delaying job", "id", jobID, "delay", wait)
		ts.scheduleAt(job, max(wait, time.Second))
		return
	}
	if errors.Is(err, errTimerSessionBusy) {
		slog.Info("timer: session busy; acceptance wake retries after the turn", "id", jobID)
		ts.scheduleAt(job, acceptBusyRetry)
		return
	}
	if errors.Is(err, errTimerPlatformNotReady) {
		// Platform still connecting (e.g. Discord reconnect backoff after wake):
		// keep the job pending and try again; each attempt waits up to
		// timerPlatformReadyTimeout for the platform, so this is not a busy loop.
		slog.Warn("timer: platform not ready, re-queueing job", "id", jobID, "error", err)
		ts.scheduleAt(job, 0)
		return
	}

	if !ts.store.markFired(jobID, job, err) {
		return
	}
	finishGoalReviewTurn(engine, job)
	boardTouchJob(engine, job.SessionKey) // maomao fork: off the channel task board's queue

	if err != nil {
		// A handback wake that never ran must not count as a delivered report.
		engine.settleReportWake(job.ID, "", err)
		slog.Error("timer: job failed", "id", jobID, "error", err)
	} else {
		slog.Info("timer: job completed", "id", jobID)
	}
}

func GenerateTimerID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Errorf("generate timer id: %w", err))
	}
	return hex.EncodeToString(b)
}

// ParseDelayOrTime parses a relative duration ("2h", "30m", "1h30m") or
// an absolute ISO time ("2026-05-15T14:00", "2026-05-15T14:00:00+08:00")
// and returns the absolute fire time.
func ParseDelayOrTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty delay or time")
	}

	// Try as a Go duration first (e.g., "2h", "30m", "1h30m", "2h30m15s")
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("delay must be positive")
		}
		return time.Now().Add(d), nil
	}

	// Try ISO time formats
	// RFC3339 includes timezone (e.g. "2026-05-15T14:00:00+08:00"),
	// so it's parsed directly. The other layouts have no timezone
	// and are interpreted in the system's local timezone.
	layouts := []struct {
		layout string
		local  bool
	}{
		{time.RFC3339, false},
		{"2006-01-02T15:04:05", true},
		{"2006-01-02T15:04", true},
		{"2006-01-02 15:04:05", true},
		{"2006-01-02 15:04", true},
	}
	for _, l := range layouts {
		if l.local {
			if t, err := time.ParseInLocation(l.layout, s, time.Local); err == nil {
				return t, nil
			}
		} else {
			if t, err := time.Parse(l.layout, s); err == nil {
				return t, nil
			}
		}
	}

	return time.Time{}, fmt.Errorf("invalid delay or time %q (use duration like 2h30m, or ISO time like 2026-05-15T14:00)", s)
}

// FormatTimerRemaining returns a human-readable string for time remaining
// until the scheduled fire time.
func FormatTimerRemaining(scheduledAt time.Time) string {
	d := time.Until(scheduledAt)
	if d <= 0 {
		return "overdue"
	}
	return formatRemaining(d)
}

// formatRemaining renders a positive duration as "30s" / "5m" / "2h" / "1h30m",
// rounding up to the next second or minute so a countdown never shows a lower
// number than what is actually left.
// 只有这一份计时规则：timer 倒计时与额度冷却提示都走它，避免两处写法漂移
// （审稿 2026-11-06 提的重复问题）。
func formatRemaining(d time.Duration) string {
	if d < time.Minute {
		secs := int(d.Seconds() + 0.5) // round up for countdown display
		if secs >= 60 {
			return "1m"
		}
		return fmt.Sprintf("%ds", secs)
	}
	if d < time.Hour {
		mins := int(d.Minutes() + 0.5) // round up for countdown display
		if mins >= 60 {
			return "1h"
		}
		return fmt.Sprintf("%dm", mins)
	}
	totalMins := int(d.Minutes() + 0.5) // round up
	hours := totalMins / 60
	mins := totalMins % 60
	if mins == 0 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh%dm", hours, mins)
}

func (job *TimerJob) shouldNotifyMissed() bool {
	return job != nil && !job.Handoff && !job.Mute && job.resume == nil && job.TaskReview == nil && !job.WaitUserQuiet
}

// noticeMissed tells the job's chat that a timer the user set was skipped because the bridge was
// down past its time (#1492 常识：被跳过要留一句话). A handoff, a resume or a muted job posts
// nothing: those are recovered by turn resume or were never meant to speak.
func (ts *TimerScheduler) noticeMissed(job *TimerJob) {
	if !job.shouldNotifyMissed() {
		return
	}
	ts.mu.RLock()
	e := ts.engines[job.Project]
	ts.mu.RUnlock()
	if e == nil {
		return
	}
	desc := job.Description
	if boardID := job.followUpBoard(); boardID != "" {
		desc = "#" + boardID
	}
	if desc == "" {
		desc = truncateStr(job.Prompt, 40)
		if job.IsShellJob() {
			desc = truncateStr(job.Exec, 40)
		}
	}
	go func() {
		p, _, key := e.sessionKeyPlatform(job.SessionKey)
		if p == nil || e.i18n == nil {
			return
		}
		text := e.i18n.Tf(MsgTimerMissedNotice, desc, job.ScheduledAt.Local().Format("01-02 15:04"))
		if err := e.waitTimerPlatformReady(p); err != nil {
			slog.Warn("timer: missed-job notice not sent", "id", job.ID, "error", err)
			return
		}
		rc, ok := p.(ReplyContextReconstructor)
		if !ok {
			return
		}
		replyCtx, err := rc.ReconstructReplyCtx(key)
		if err != nil {
			slog.Warn("timer: missed-job notice not sent", "id", job.ID, "error", err)
			return
		}
		e.sendSystemNotice(p, replyCtx, text)
	}()
}
