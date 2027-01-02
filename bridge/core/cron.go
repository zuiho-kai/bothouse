package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/robfig/cron/v3"
)

// CronJob represents a persisted scheduled task.
type CronJob struct {
	ID         string `json:"id"`
	Project    string `json:"project"`
	SessionKey string `json:"session_key"`
	CronExpr   string `json:"cron_expr"`
	// Event: an event trigger (cron_event.go). The job runs when an event of this name fires
	// ("workspace.report", "member.*", "*"), not on CronExpr, which stays empty. Match narrows it:
	// every key must equal the event's field of that name.
	Event       string            `json:"event,omitempty"`
	Match       map[string]string `json:"match,omitempty"`
	Prompt      string            `json:"prompt"`
	Exec        string            `json:"exec,omitempty"`     // shell command; mutually exclusive with Prompt unless Poll
	Poll        bool              `json:"poll,omitempty"`     // Exec is a check script: empty stdout = no change, otherwise wake the agent with Prompt + output (cron_poll.go)
	WorkDir     string            `json:"work_dir,omitempty"` // working directory for exec; empty = agent work_dir
	Description string            `json:"description"`
	Enabled     bool              `json:"enabled"`
	Silent      *bool             `json:"silent,omitempty"` // suppress start and ⏳ progress notifications; nil = use global default
	Mute        bool              `json:"mute,omitempty"`   // suppress ALL messages (start + result); job runs silently
	// OwnerOnly: the job only makes sense when its own project runs it (a role's free time, its
	// own diary or chat). During a cooldown no teammate stands in and no notice is posted.
	OwnerOnly   bool   `json:"owner_only,omitempty"`
	SessionMode string `json:"session_mode,omitempty"` // "" or "reuse" = share active session; "new_per_run" = fresh session each run
	Mode        string `json:"mode,omitempty"`         // permission mode override for this job; "" = use project default
	// Model: the agent model a new_per_run run starts on, whatever model the chat is on (#2330:
	// a judgment job followed the channel onto a model the spend cap had no price for). "" = as usual.
	Model       string    `json:"model,omitempty"`
	Executor    string    `json:"executor,omitempty"`     // optional isolated CLI:model; default restores Model and SessionMode
	TimeoutMins *int      `json:"timeout_mins,omitempty"` // nil = default 30m wait; 0 = no limit; >0 = minutes
	CreatedAt   time.Time `json:"created_at"`
	LastRun     time.Time `json:"last_run,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	// FailStreak: runs failed in a row since the last success. The first failure of a streak
	// wakes the job's own session to look into it (cron_fail_wake.go); later ones do not.
	FailStreak int `json:"fail_streak,omitempty"`
	// NextRetryAt holds the earliest time the next scheduled run is allowed after repeated failures.
	NextRetryAt time.Time `json:"next_retry_at,omitempty"`
	// CircuitBroken stops automatic scheduled runs after too many consecutive failures until
	// the job is edited, re-enabled, or run manually to success.
	CircuitBroken bool `json:"circuit_broken,omitempty"`

	resumeCron  *TurnJournalEntry
	eventEnv    []string        // the firing event as CC_EVENT* variables, for an exec run (cron_event.go)
	scheduledAt time.Time       // only on a Next clock dispatch; manual and event runs are independent
	waitStop    <-chan struct{} // the scheduler stopped waiting for this invocation
	runID       string          // per-invocation warning and timeout key
}

func (j *CronJob) occurrenceKey() string {
	if j.scheduledAt.IsZero() {
		return ""
	}
	return "cron:" + j.ID + ":" + strconv.FormatInt(j.scheduledAt.UnixNano(), 10)
}

func (j *CronJob) scheduledRunID() string {
	if j.runID != "" {
		return j.runID
	}
	return j.ID
}

// IsShellJob returns true if the job runs a shell command directly.
func (j *CronJob) IsShellJob() bool {
	return j.Exec != ""
}

const (
	defaultCronJobTimeout = 30 * time.Minute

	// Fast-trip jobs targeting an unregistered project so orphaned crons stop flooding logs.
	cronProjectNotFoundTripStreak = 3
	// Start exponential backoff at this failure streak and circuit-break at cronCircuitBreakStreak.
	cronBackoffStartStreak = 4
	cronCircuitBreakStreak = 10
	cronBackoffBase        = 5 * time.Minute
	cronBackoffMax         = 2 * time.Hour
)

var (
	ErrCronJobNotFound      = errors.New("cron job not found")
	ErrCronProjectNotFound  = errors.New("cron project not found")
	ErrCronSchedulerStopped = errors.New("cron scheduler stopped")
	// ErrCronQuotaExhausted: a manual run (cron exec) of a prompt job was refused because the
	// project has no model quota now (#2877). Nothing ran, no failure was recorded.
	ErrCronQuotaExhausted = errors.New("cron job skipped: model quota exhausted")
)

// ExecutionTimeout returns how long the scheduler waits for the job goroutine to finish.
// nil TimeoutMins uses 30 minutes. *TimeoutMins == 0 means wait without a time limit.
// *TimeoutMins > 0 means that many minutes.
func (j *CronJob) ExecutionTimeout() time.Duration {
	if j.TimeoutMins == nil {
		return defaultCronJobTimeout
	}
	if *j.TimeoutMins <= 0 {
		return 0
	}
	return time.Duration(*j.TimeoutMins) * time.Minute
}

// UsesNewSessionPerRun reports whether each cron run should use a new engine session
// instead of reusing the active session for the session_key.
func (j *CronJob) UsesNewSessionPerRun() bool {
	return j.Executor != "" || NormalizeCronSessionMode(j.SessionMode) == "new_per_run"
}

// NormalizeCronSessionMode maps CLI/API aliases to canonical values ("", "reuse", "new_per_run").
// Preserving explicit "reuse" lets a job override a global "new_per_run" default across AddJob
// and store reloads, while "" inherits the scheduler default.
// Returns the original string if unrecognized (caller should validate).
func NormalizeCronSessionMode(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	switch low {
	case "":
		return ""
	case "reuse":
		return "reuse"
	case "new_per_run", "new-per-run":
		return "new_per_run"
	default:
		return s
	}
}

func validateCronJob(j *CronJob) error {
	// SessionKey anchors the cron execution to a platform (ExecuteCronJob
	// derives platformName from the prefix before ":"). Without it the job
	// is persisted but fails at fire-time with the unhelpful
	// `platform "" not found for session ""`. Reject it up front so the
	// caller (management API, /cron/add, /cron edit) sees an immediate
	// 400 instead of a job that silently never runs.
	if strings.TrimSpace(j.SessionKey) == "" {
		return fmt.Errorf("session_key is required")
	}
	if j.Executor != "" {
		if j.IsShellJob() && !j.Poll {
			return fmt.Errorf("executor requires a model turn")
		}
		if _, _, err := parseCronExecutor(j.Executor); err != nil {
			return err
		}
	}
	mode := NormalizeCronSessionMode(j.SessionMode)
	if mode != "" && mode != "reuse" && mode != "new_per_run" {
		return fmt.Errorf("invalid session_mode %q (want reuse, new_per_run, or new-per-run)", j.SessionMode)
	}
	if j.Mode != "" {
		switch j.Mode {
		case "default", "bypassPermissions", "acceptEdits", "plan", "auto", "dontAsk":
		default:
			return fmt.Errorf("invalid mode %q (want default, bypassPermissions, acceptEdits, plan, auto, or dontAsk)", j.Mode)
		}
	}
	if j.TimeoutMins != nil && *j.TimeoutMins < 0 {
		return fmt.Errorf("timeout_mins must be >= 0")
	}
	return nil
}

// CronStore persists cron jobs to a JSON file.
type CronStore struct {
	path string
	mu   sync.Mutex
	jobs []*CronJob

	// Protects only the order of writes. mu still guards jobs through save.
	writeMu sync.Mutex
	tail    *cronWrite
}

type cronWrite struct {
	done   chan struct{}
	marks  map[string]*cronMark
	sealed bool
}

type cronMark struct {
	err     error
	streak  int
	at      time.Time
	tripped bool
}

// Adjacent finishes waiting for the store may share one atomic write.
// Edits and repeated IDs start a new write. Never wait to fill a batch.
func (s *CronStore) lockWrite(id string, mark *cronMark) *cronWrite {
	s.writeMu.Lock()
	prev := s.tail
	if mark != nil && prev != nil && !prev.sealed && prev.marks != nil && prev.marks[id] == nil {
		prev.marks[id] = mark
		s.writeMu.Unlock()
		<-prev.done
		return nil // the preceding writer handled this result
	}
	w := &cronWrite{done: make(chan struct{})}
	if mark != nil {
		w.marks = map[string]*cronMark{id: mark}
	}
	s.tail = w
	s.writeMu.Unlock()

	if prev != nil {
		<-prev.done
	}
	s.mu.Lock()
	s.writeMu.Lock()
	w.sealed = true
	s.writeMu.Unlock()
	return w
}

func (s *CronStore) unlockWrite(w *cronWrite) {
	s.mu.Unlock()
	s.writeMu.Lock()
	if s.tail == w {
		s.tail = nil
	}
	close(w.done)
	s.writeMu.Unlock()
}

func NewCronStore(dataDir string) (*CronStore, error) {
	dir := filepath.Join(dataDir, "crons")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "jobs.json")
	s := &CronStore{path: path}
	s.load()
	return s, nil
}

func (s *CronStore) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	if err := json.Unmarshal(data, &s.jobs); err != nil {
		slog.Error("cron: failed to load jobs", "path", s.path, "error", err)
	}
}

func (s *CronStore) save() error {
	data, err := json.MarshalIndent(s.jobs, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(s.path, data, 0o644)
}

func (s *CronStore) Add(job *CronJob) error {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	s.jobs = append(s.jobs, job)
	if err := s.save(); err != nil {
		s.jobs = s.jobs[:len(s.jobs)-1]
		return err
	}
	return nil
}

func (s *CronStore) Remove(id string) bool {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for i, j := range s.jobs {
		if j.ID == id {
			s.jobs = append(s.jobs[:i], s.jobs[i+1:]...)
			if err := s.save(); err != nil {
				slog.Warn("cron: failed to save after remove", "error", err)
			}
			return true
		}
	}
	return false
}

func clearCronBreaker(j *CronJob) {
	j.FailStreak = 0
	j.NextRetryAt = time.Time{}
	j.CircuitBroken = false
	j.LastError = ""
}

func cronBackoffDelay(streak int) time.Duration {
	if streak < cronBackoffStartStreak {
		return 0
	}
	shift := streak - cronBackoffStartStreak
	if shift > 10 {
		shift = 10
	}
	d := cronBackoffBase << shift
	if d > cronBackoffMax {
		d = cronBackoffMax
	}
	return d
}

// ResetBreaker clears persisted backoff and circuit-breaker state for id.
func (s *CronStore) ResetBreaker(id string) bool {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.ID == id {
			if !j.CircuitBroken && j.FailStreak == 0 && j.NextRetryAt.IsZero() {
				return false
			}
			clearCronBreaker(j)
			if err := s.save(); err != nil {
				slog.Warn("cron: failed to save after reset breaker", "error", err)
			}
			return true
		}
	}
	return false
}

func (s *CronStore) SetEnabled(id string, enabled bool) bool {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.ID == id {
			j.Enabled = enabled
			if enabled && (j.CircuitBroken || !j.NextRetryAt.IsZero()) {
				clearCronBreaker(j)
			}
			if err := s.save(); err != nil {
				slog.Warn("cron: failed to save after set enabled", "error", err)
			}
			return true
		}
	}
	return false
}

func (s *CronStore) SetMute(id string, mute bool) bool {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.ID == id {
			j.Mute = mute
			if err := s.save(); err != nil {
				slog.Warn("cron: save after mute toggle", "error", err)
			}
			return true
		}
	}
	return false
}

func (s *CronStore) ToggleMute(id string) (newState bool, ok bool) {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.ID == id {
			j.Mute = !j.Mute
			if err := s.save(); err != nil {
				slog.Warn("cron: failed to save after toggle mute", "error", err)
			}
			return j.Mute, true
		}
	}
	return false, false
}

// MarkRun records a run's outcome and returns how many runs in a row have now failed
// (0 after a success or when the job is gone).
func (s *CronStore) MarkRun(id string, err error) int {
	streak, _ := s.markRun(id, err)
	return streak
}

// Return this attempt's timestamp too: a run snapshot may predate another
// attempt, and failure wake-ups use the timestamp as part of their identity.
func (s *CronStore) markRun(id string, err error) (int, time.Time) {
	streak, at, _ := s.markRunWithTripped(id, err)
	return streak, at
}

func (s *CronStore) markRunWithTripped(id string, err error) (int, time.Time, bool) {
	m := &cronMark{err: err}
	w := s.lockWrite(id, m)
	if w == nil {
		return m.streak, m.at, m.tripped
	}
	defer s.unlockWrite(w)
	changed := false
	for _, j := range s.jobs {
		r := w.marks[j.ID]
		if r == nil {
			continue
		}
		delete(w.marks, j.ID)
		j.LastRun = time.Now()
		if r.err != nil {
			wasBroken := j.CircuitBroken
			j.LastError = r.err.Error()
			j.FailStreak++
			tripAt := cronCircuitBreakStreak
			if errors.Is(r.err, ErrCronProjectNotFound) {
				tripAt = cronProjectNotFoundTripStreak
			}
			if j.FailStreak >= tripAt {
				j.CircuitBroken = true
				j.NextRetryAt = time.Time{}
				r.tripped = !wasBroken
			} else if d := cronBackoffDelay(j.FailStreak); d > 0 {
				j.NextRetryAt = j.LastRun.Add(d)
			}
		} else {
			clearCronBreaker(j)
		}
		r.streak, r.at = j.FailStreak, j.LastRun
		changed = true
		if len(w.marks) == 0 {
			break
		}
	}
	if changed {
		if saveErr := s.save(); saveErr != nil {
			slog.Warn("cron: failed to save after mark run", "error", saveErr)
		}
	}
	return m.streak, m.at, m.tripped
}

// List and its filtered variants return snapshots. Callers format the
// results outside mu while edits and completed runs can update the store.
func (s *CronStore) List() []*CronJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*CronJob, len(s.jobs))
	for i, j := range s.jobs {
		snap := *j
		out[i] = &snap
	}
	return out
}

func (s *CronStore) ListByProject(project string) []*CronJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*CronJob
	for _, j := range s.jobs {
		if j.Project == project {
			snap := *j
			out = append(out, &snap)
		}
	}
	return out
}

func (s *CronStore) ListBySessionKey(sessionKey string) []*CronJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*CronJob
	for _, j := range s.jobs {
		if j.SessionKey == sessionKey {
			snap := *j
			out = append(out, &snap)
		}
	}
	return out
}

// Get snapshots the definition under the same lock as edits and run results.
func (s *CronStore) Get(id string) *CronJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.ID == id {
			snap := *j
			return &snap
		}
	}
	return nil
}

// Update modifies a specific field of a cron job. Returns false if job not found.
// readOnlyFields contains fields that cannot be modified: id, created_at.
func (s *CronStore) Update(id string, field string, value any) bool {
	if cronReadOnlyFields[field] {
		return false
	}

	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.ID == id {
			if err := updateJobField(j, field, value); err != nil {
				return false
			}
			switch field {
			case "project", "session_key", "cron_expr", "prompt", "exec", "work_dir", "executor", "model":
				if j.CircuitBroken || !j.NextRetryAt.IsZero() {
					clearCronBreaker(j)
				}
			case "enabled":
				if j.Enabled && (j.CircuitBroken || !j.NextRetryAt.IsZero()) {
					clearCronBreaker(j)
				}
			}
			if saveErr := s.save(); saveErr != nil {
				slog.Warn("cron: failed to save after update", "error", saveErr)
			}
			return true
		}
	}
	return false
}

var cronReadOnlyFields = map[string]bool{
	"id":             true,
	"created_at":     true,
	"last_run":       true,
	"last_error":     true,
	"next_retry_at":  true,
	"circuit_broken": true,
}

// EditedCronJob returns a copy of job with one field changed, checked the way a new job is
// (validateCronJob, cron expression). Every edit entry decides on this copy, so an edit cannot
// leave a job that add would have refused.
func EditedCronJob(job *CronJob, field string, value any) (*CronJob, error) {
	edited := *job
	if cronReadOnlyFields[field] {
		return nil, fmt.Errorf("failed to update field %q (may be read-only or invalid type)", field)
	}
	switch field {
	case "cron_expr":
		if _, ok := value.(string); !ok {
			return nil, fmt.Errorf("cron_expr must be a string")
		}
	case "enabled":
		if _, ok := value.(bool); !ok {
			return nil, fmt.Errorf("enabled must be a boolean")
		}
	}
	if err := updateJobField(&edited, field, value); err != nil {
		return nil, fmt.Errorf("failed to update field %q (may be read-only or invalid type)", field)
	}
	if err := validateCronJob(&edited); err != nil {
		return nil, err
	}
	if err := checkCronSchedule(&edited); err != nil {
		return nil, err
	}
	return &edited, nil
}

// updateJobField sets one named field on a CronJob. Returns error for unknown fields.
func updateJobField(job *CronJob, field string, value any) error {
	switch field {
	case "project":
		if v, ok := value.(string); ok {
			job.Project = v
			return nil
		}
	case "session_key":
		if v, ok := value.(string); ok {
			job.SessionKey = v
			return nil
		}
	case "cron_expr":
		if v, ok := value.(string); ok {
			job.CronExpr = v
			return nil
		}
	case "event":
		if v, ok := value.(string); ok {
			job.Event = strings.TrimSpace(v)
			return nil
		}
	case "match":
		if m, ok := parseEventMatch(value); ok {
			job.Match = m
			return nil
		}
	case "prompt":
		if v, ok := value.(string); ok {
			job.Prompt = v
			return nil
		}
	case "exec":
		if v, ok := value.(string); ok {
			job.Exec = v
			return nil
		}
	case "work_dir":
		if v, ok := value.(string); ok {
			job.WorkDir = v
			return nil
		}
	case "description":
		if v, ok := value.(string); ok {
			job.Description = v
			return nil
		}
	case "enabled":
		if v, ok := value.(bool); ok {
			job.Enabled = v
			return nil
		}
	case "silent":
		if v, ok := value.(bool); ok {
			job.Silent = &v
			return nil
		}
	case "mute":
		if v, ok := value.(bool); ok {
			job.Mute = v
			return nil
		}
	case "owner_only":
		if v, ok := value.(bool); ok {
			job.OwnerOnly = v
			return nil
		}
	case "session_mode":
		if v, ok := value.(string); ok {
			job.SessionMode = v
			return nil
		}
	case "mode":
		if v, ok := value.(string); ok {
			job.Mode = v
			return nil
		}
	case "executor":
		if v, ok := value.(string); ok {
			job.Executor = strings.TrimSpace(v)
			if job.Executor == "default" {
				job.Executor = ""
			}
			return nil
		}
	case "model":
		if v, ok := value.(string); ok {
			job.Model = strings.TrimSpace(v)
			return nil
		}
	case "timeout_mins":
		if v, ok := value.(float64); ok {
			n := int(v)
			job.TimeoutMins = &n
			return nil
		}
		if v, ok := value.(int); ok {
			job.TimeoutMins = &v
			return nil
		}
	}
	return fmt.Errorf("unknown or invalid field: %s", field)
}

// Removing a schedule cancels every tick still waiting for a session.
// An admitted turn no longer observes this signal.
type cronWait struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// CronScheduler runs cron jobs by injecting synthetic messages into engines.
type CronScheduler struct {
	store              *CronStore
	cron               *cron.Cron
	nextClock          *NextClock
	nextSeq            cron.EntryID // reject a callback superseded by a clock edit
	started            bool
	engines            map[string]*Engine // project name → engine
	mu                 sync.RWMutex
	entries            map[string]cron.EntryID // job ID → cron entry
	tickWait           map[string]cronWait
	defaultSilent      bool   // global default for suppressing cron start notifications
	defaultSessionMode string // global default session mode; "" = reuse, "new_per_run" = fresh session each run

	// mu guards admission so no callback can join runs once Stop starts waiting.
	stopped       bool
	stopCh        chan struct{}
	stopOnce      sync.Once
	runs          sync.WaitGroup
	manualRunning atomic.Int64 // RunJobNow shares Next's cron/shell kinds with automatic jobs.

	eventMu      sync.Mutex
	eventRunning map[string]bool // event job ID → a run it started is still going (cron_event.go)

	// failNoticeMu guards failNoticed: job ID → the failure notice text last posted for it.
	// The same failure is posted once; a success clears it (in memory only: after a
	// restart the next failure is posted again).
	failNoticeMu sync.Mutex
	failNoticed  map[string]string
}

func NewCronScheduler(store *CronStore) *CronScheduler {
	return &CronScheduler{
		store:    store,
		cron:     cron.New(),
		engines:  make(map[string]*Engine),
		entries:  make(map[string]cron.EntryID),
		tickWait: make(map[string]cronWait),
		stopCh:   make(chan struct{}),

		eventRunning: make(map[string]bool),
		failNoticed:  make(map[string]string),
	}
}

// UseNextClock selects the shared scheduler before Start. Only the bridge closes it.
func (cs *CronScheduler) UseNextClock(clock *NextClock) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.started || cs.stopped || clock == nil {
		return
	}
	for id := range cs.entries {
		cs.unscheduleLocked(id)
	}
	cs.nextClock = clock
}

func (cs *CronScheduler) RegisterEngine(name string, e *Engine) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.engines[name] = e
}

func (cs *CronScheduler) SetDefaultSilent(silent bool) {
	cs.defaultSilent = silent
}

func (cs *CronScheduler) SetDefaultSessionMode(mode string) {
	cs.defaultSessionMode = NormalizeCronSessionMode(mode)
}

// IsSilent returns whether the cron job should suppress the start notification.
func (cs *CronScheduler) IsSilent(job *CronJob) bool {
	if job.Silent != nil {
		return *job.Silent
	}
	return cs.defaultSilent
}

// UsesNewSession returns whether the job should create a fresh session per run,
// considering both the job-level setting and the global default.
func (cs *CronScheduler) UsesNewSession(job *CronJob) bool {
	if job.Executor != "" || job.SessionMode != "" {
		return job.UsesNewSessionPerRun()
	}
	return cs.defaultSessionMode == "new_per_run"
}

func (cs *CronScheduler) Start() error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.stopped {
		return ErrCronSchedulerStopped
	}
	if cs.started {
		return nil
	}
	if err := cs.store.migrateForumNight(); err != nil {
		slog.Error("cron: forum settlement migration failed", "error", err)
	}
	cs.started = true
	jobs := cs.store.List()
	for _, job := range jobs {
		if job.CircuitBroken && cs.engines[job.Project] != nil && strings.Contains(job.LastError, ErrCronProjectNotFound.Error()) {
			cs.store.ResetBreaker(job.ID)
			job.CircuitBroken = false
			job.FailStreak = 0
			job.NextRetryAt = time.Time{}
		}
		if !job.Enabled || job.IsEventJob() {
			continue
		}
		if err := cs.scheduleLocked(job); err != nil {
			if cs.nextClock != nil && checkCronSchedule(job) == nil {
				// Fail startup as a unit if Next could not accept a valid job.
				for id := range cs.entries {
					cs.unscheduleLocked(id)
				}
				cs.started = false
				return fmt.Errorf("cron: register %q: %w", job.ID, err)
			}
			slog.Warn("cron: failed to schedule job", "id", job.ID, "error", err)
		}
	}
	if cs.nextClock == nil {
		cs.cron.Start()
	}
	slog.Info("cron: scheduler started", "jobs", len(jobs))
	return nil
}

// Stop waits for admitted runs to stop touching the store. A run still
// waiting on an agent is abandoned without recording a result.
func (cs *CronScheduler) Stop() {
	cs.stopOnce.Do(func() {
		cs.mu.Lock()
		cs.stopped = true
		close(cs.stopCh)
		if cs.nextClock != nil {
			for id := range cs.entries {
				cs.unscheduleLocked(id)
			}
		}
		cs.mu.Unlock()
		if cs.nextClock == nil {
			<-cs.cron.Stop().Done()
		}
		cs.runs.Wait()
	})
}

func (cs *CronScheduler) AddJob(job *CronJob) error {
	if err := validateCronJob(job); err != nil {
		return err
	}
	job.SessionMode = NormalizeCronSessionMode(job.SessionMode)
	if err := checkCronSchedule(job); err != nil {
		return err
	}
	defer cs.boardTouch(job) // maomao fork: channel task board
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if job.Enabled {
		if err := cs.scheduleLocked(job); err != nil {
			return err
		}
	}
	if err := cs.store.Add(job); err != nil {
		cs.unscheduleLocked(job.ID)
		return err
	}
	return nil
}

// boardTouch (maomao fork) refreshes the channel task board of the job's channel.
func (cs *CronScheduler) boardTouch(job *CronJob) {
	if job == nil {
		return
	}
	cs.mu.RLock()
	e := cs.engines[job.Project]
	cs.mu.RUnlock()
	boardTouchJob(e, job.SessionKey)
}

func (cs *CronScheduler) RemoveJob(id string) bool {
	defer cs.boardTouch(cs.store.Get(id)) // maomao fork: channel task board
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.unscheduleLocked(id)
	return cs.store.Remove(id)
}

func (cs *CronScheduler) EnableJob(id string) error {
	// Older definitions can predate today's required fields. Only the
	// schedule needs to be valid when turning an existing job back on.
	var job *CronJob
	defer func() { cs.boardTouch(job) }()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	job = cs.store.Get(id)
	if job == nil {
		return fmt.Errorf("job %q not found", id)
	}
	if err := checkCronSchedule(job); err != nil {
		return err
	}
	job.Enabled = true
	if err := cs.scheduleLocked(job); err != nil {
		return err
	}
	if !cs.store.SetEnabled(id, true) {
		cs.unscheduleLocked(id)
		return fmt.Errorf("job %q not found", id)
	}
	return nil
}

func (cs *CronScheduler) DisableJob(id string) error {
	defer cs.boardTouch(cs.store.Get(id)) // maomao fork: channel task board
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if !cs.store.SetEnabled(id, false) {
		return fmt.Errorf("job %q not found", id)
	}
	cs.unscheduleLocked(id)
	return nil
}

// UpdateJob validates the complete edit. A rejected registration leaves both
// the previous deadline and the stored definition intact.
func (cs *CronScheduler) UpdateJob(id string, field string, value any) error {
	var job *CronJob
	defer func() { cs.boardTouch(job) }()
	cs.mu.Lock()
	defer cs.mu.Unlock()
	job = cs.store.Get(id)
	if job == nil {
		return fmt.Errorf("job %q not found", id)
	}
	edited, err := EditedCronJob(job, field, value)
	if err != nil {
		return err
	}
	if field == "executor" && edited.Executor != "" {
		e := cs.engines[edited.Project]
		if e == nil {
			return fmt.Errorf("cron: unknown project %q", edited.Project)
		}
		worker, err := newCronExecutor(e, edited, e.agent, edited.SessionKey)
		if err != nil {
			return err
		}
		_ = worker.Stop()
	}
	if field == "cron_expr" || field == "enabled" || field == "event" {
		if err := cs.scheduleLocked(edited); err != nil {
			return fmt.Errorf("reschedule failed: %w", err)
		}
	}
	if !cs.store.Update(id, field, value) {
		return fmt.Errorf("failed to update field %q (may be read-only or invalid type)", field)
	}
	return nil
}

func (cs *CronScheduler) Store() *CronStore {
	return cs.store
}

// NextRun returns the next scheduled run time for a job, or zero if not scheduled.
func (cs *CronScheduler) NextRun(jobID string) time.Time {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	entryID, ok := cs.entries[jobID]
	if !ok {
		return time.Time{}
	}
	if cs.nextClock != nil {
		return cs.nextClock.Next("cron:" + jobID)
	}
	return cs.cron.Entry(entryID).Next
}

func (cs *CronScheduler) unscheduleLocked(id string) {
	if wait, ok := cs.tickWait[id]; ok {
		wait.cancel()
		delete(cs.tickWait, id)
	}
	if entry, ok := cs.entries[id]; ok {
		if cs.nextClock != nil {
			cs.nextClock.Remove("cron:" + id)
		} else {
			cs.cron.Remove(entry)
		}
		delete(cs.entries, id)
	}
}

func (cs *CronScheduler) scheduleLocked(job *CronJob) error {
	if cs.stopped {
		return ErrCronSchedulerStopped
	}
	id := job.ID
	if !job.Enabled || job.IsEventJob() {
		cs.unscheduleLocked(id)
		return nil
	}
	if cs.nextClock == nil {
		cs.unscheduleLocked(id)
		entry, err := cs.cron.AddFunc(job.CronExpr, func() {
			cs.runJob(cs.store.Get(id), false)
		})
		if err == nil {
			cs.entries[id] = entry
		}
		return err
	}
	if !cs.started {
		return nil // the shared clock is already live; Start loads persisted jobs
	}
	schedule, err := cron.ParseStandard(job.CronExpr)
	if err != nil {
		return err
	}
	at := schedule.Next(time.Now())
	if at.IsZero() { // valid syntax, but the calendar has no such date
		cs.unscheduleLocked(id)
		return nil
	}
	cs.nextSeq++
	seq := cs.nextSeq
	if err := cs.nextClock.Set("cron:"+id, at, schedule.Next, func(at time.Time) {
		cs.runTick(id, seq, at)
	}); err != nil {
		return err
	}
	cs.entries[id] = seq
	if _, ok := cs.tickWait[id]; !ok {
		ctx, cancel := context.WithCancel(context.Background())
		cs.tickWait[id] = cronWait{ctx, cancel}
	}
	return nil
}

func (cs *CronScheduler) runTick(id string, seq cron.EntryID, at time.Time) {
	cs.mu.RLock()
	wait, ok := cs.tickWait[id]
	if cs.stopped || !ok || cs.entries[id] != seq {
		cs.mu.RUnlock()
		return
	}
	job := cs.store.Get(id)
	cs.runs.Add(1)
	cs.mu.RUnlock()
	defer cs.runs.Done()
	if job != nil {
		job.scheduledAt = at
		_ = cs.runJobWithWait(wait.ctx, job, false)
	}
}

func (cs *CronScheduler) beginRun() bool {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if cs.stopped {
		return false
	}
	cs.runs.Add(1)
	return true
}

// RunJobNow triggers a persisted cron job immediately in the background.
// Disabled jobs are allowed to run manually; only scheduled executions enforce Enabled.
func (cs *CronScheduler) RunJobNow(id string) error {
	job := cs.store.Get(id)
	if job == nil {
		return fmt.Errorf("%w: %q", ErrCronJobNotFound, id)
	}
	cs.mu.RLock()
	engine, ok := cs.engines[job.Project]
	cs.mu.RUnlock()
	if !ok && !job.isForumNight() {
		return fmt.Errorf("%w: %q", ErrCronProjectNotFound, job.Project)
	}
	// #2877: a manual run of a prompt job while the project has no quota only
	// fails (402), and its failure wakes the same exhausted role again. Refuse it
	// here, before anything runs, so the caller sees why. The hourly trial
	// (cronQuotaTrial) stays with scheduled runs: an every-minute `cron exec`
	// (outing tick) used to win it and fail.
	if !job.IsShellJob() {
		var why string
		if job.Executor != "" {
			p, platformName, key := engine.sessionKeyPlatform(job.SessionKey)
			if p == nil {
				return fmt.Errorf("platform %q not found for session %q", platformName, key)
			}
			route, err := cronJobRoute(engine, job, p, key)
			if err != nil {
				return err
			}
			worker, err := newCronExecutor(engine, job, route.agent, key)
			if err != nil {
				return err
			}
			scope := engine.admissionQuotaScope(worker)
			why = cronScopeOut(engine, scope, time.Until(engine.quotaCoolingFor(scope)))
			_ = worker.Stop()
		} else {
			why = cronQuotaOut(engine, job.SessionKey)
		}
		if why != "" {
			slog.Info("cron: manual run skipped, quota exhausted", "id", job.ID, "project", job.Project, "why", why)
			return fmt.Errorf("%w: project %q %s; job %s not run, no failure recorded", ErrCronQuotaExhausted, job.Project, why, job.ID)
		}
	}
	if !cs.beginRun() {
		return ErrCronSchedulerStopped
	}
	cs.manualRunning.Add(1)
	go func() {
		defer cs.runs.Done()
		cs.runJob(job, true)
	}()
	return nil
}

func (cs *CronScheduler) runJob(job *CronJob, manual bool) {
	_ = cs.runJobWithWait(context.Background(), job, manual)
}

func (cs *CronScheduler) runJobWithWait(schedule context.Context, job *CronJob, manual bool) error {
	// A timeout or Stop can end the scheduler's wait before the worker exits.
	// Count skipped manual jobs here and dispatched ones in the worker.
	dispatched := false
	if manual {
		defer func() {
			if !dispatched {
				cs.manualRunning.Add(-1)
			}
		}()
	}
	if job == nil || schedule.Err() != nil {
		return nil
	}
	if !manual && !job.Enabled {
		return nil
	}
	if !manual {
		if job.CircuitBroken {
			slog.Debug("cron: skipping circuit-broken job", "id", job.ID, "project", job.Project, "streak", job.FailStreak)
			return nil
		}
		if !job.NextRetryAt.IsZero() && time.Now().Before(job.NextRetryAt) {
			slog.Debug("cron: skipping job in failure backoff", "id", job.ID, "project", job.Project, "streak", job.FailStreak, "next_retry_at", job.NextRetryAt)
			return nil
		}
	}
	if job.isForumNight() {
		cs.runForumNight(schedule, job)
		return nil
	}

	cs.mu.RLock()
	engine, ok := cs.engines[job.Project]
	cs.mu.RUnlock()

	if !ok {
		if job.resumeCron != nil {
			return ErrCronProjectNotFound
		}
		err := fmt.Errorf("%w: %q", ErrCronProjectNotFound, job.Project)
		streak, _, tripped := cs.store.markRunWithTripped(job.ID, err)
		if tripped {
			slog.Warn("cron: project not found; job circuit-broken", "job", job.ID, "project", job.Project, "streak", streak)
			cs.notifyFailure(job, fmt.Errorf("已连续 %d 次找不到所属项目，自动熔断停止空刷（修复配置或重新启用后恢复）：%w", streak, err))
		} else {
			slog.Error("cron: project not found", "job", job.ID, "project", job.Project, "manual", manual, "streak", streak)
			cs.notifyFailure(job, err)
		}
		return nil
	}
	// Pinned jobs check their actual CLI's quota in ExecuteCronJob. Never
	// delegate them to the owner's stand-in.
	if !job.IsShellJob() && job.Executor == "" {
		if wait := engine.capacityWait(engine.admissionQuotaScope(engine.agent, job.SessionKey)); wait > 0 {
			if job.OwnerOnly {
				slog.Info("cron: skipping owner-only job during provider cooldown", "id", job.ID, "project", job.Project, "cooling_for", wait)
				return nil
			}
			peer := cooldownStandIn(engine, job.SessionKey)
			if peer == nil {
				slog.Info("cron: skipping job during provider cooldown", "id", job.ID, "project", job.Project, "cooling_for", wait)
				notifyCooldownSkip(engine, true, job.ID, job.SessionKey, cooldownJobName(job.Description, job.Prompt), wait)
				return nil
			}
			// #2650: a teammate runs this one; the job stays the owner's. Only
			// this run's copy gets the stand-in's roles/<project> paths (its
			// diary, say, ...); the stored job keeps the owner's.
			slog.Info("cron: teammate runs job during provider cooldown", "id", job.ID, "project", job.Project, "stand_in", peer.name, "cooling_for", wait)
			notifyCooldownStandIn(engine, peer, true, job.ID, job.SessionKey, cooldownJobName(job.Description, job.Prompt), wait)
			run := *job
			run.Prompt = standInPrompt(job.Prompt, job.Project, peer.name)
			job = &run
			engine = peer
		}
	}

	// Shell jobs run every minute or so; their routine start/finish lines
	// filled a quarter of the log. Failures stay at Error below.
	runLog := slog.Info
	if job.IsShellJob() {
		runLog = slog.Debug
	}
	if job.Executor != "" {
		runLog("cron: executing job", "id", job.ID, "project", job.Project, "manual", manual, "executor", job.Executor)
	} else {
		runLog("cron: executing job", "id", job.ID, "project", job.Project, "manual", manual, "prompt", truncateStr(job.Prompt, 60))
	}

	run := *job
	wait, cancel := context.WithCancel(schedule)
	defer cancel()
	run.waitStop = wait.Done()
	if engine.next != nil {
		run.runID = job.ID + ":" + rand.Text()
	}
	runID := run.scheduledRunID()
	done := make(chan error, 1)
	dispatched = true
	go func() {
		err := engine.ExecuteCronJob(&run)
		if manual {
			cs.manualRunning.Add(-1)
		}
		done <- err
	}()

	var err error
	var timeoutC <-chan time.Time
	if timeout := job.ExecutionTimeout(); timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		timeoutC = timer.C
		defer engine.armScheduledTurnWarning(runID, timeout).Stop()
	}
	select {
	case err = <-done:
		if schedule.Err() != nil && errors.Is(err, context.Canceled) {
			return nil
		}
		if errors.Is(err, errScheduledDuplicate) || errors.Is(err, errScheduledCompleted) {
			return nil
		}
		// The entry is replaced at journalTurnBegin, before session start.
		// Retry only pre-dispatch failures. Never retry a timed-out worker
		// which may still have side effects, or count a retry as a new run.
		if en := job.resumeCron; en != nil && err != nil {
			if _, pending := engine.turnJournalStore().Get(en.TurnID); pending {
				return err
			}
		}
	case <-timeoutC:
		cancel() // revoke any pending reservation before stopping this turn
		err = fmt.Errorf("job timed out after %v", job.ExecutionTimeout())
		engine.StopScheduledTurn(runID)
	case <-cs.stopCh:
		slog.Info("cron: scheduler stopped before job finished; result not recorded", "id", job.ID, "manual", manual)
		return nil
	}

	streak, at, tripped := cs.store.markRunWithTripped(job.ID, err)
	boardTouchJob(engine, job.SessionKey) // maomao fork: next run on the channel task board

	if err != nil {
		if tripped {
			slog.Warn("cron: job circuit-broken after consecutive failures", "id", job.ID, "project", job.Project, "manual", manual, "streak", streak, "error", err)
			cs.notifyFailure(job, fmt.Errorf("已连续失败 %d 次触发熔断暂停自动执行（修改任务或重新启用后恢复）：%w", streak, err))
		} else {
			slog.Error("cron: job failed", "id", job.ID, "manual", manual, "error", err, "streak", streak)
			cs.notifyFailure(job, err)
		}
		wake := *job
		wake.LastRun = at
		if job.Executor == "" {
			wakeOnCronFailure(engine, &wake, err, streak)
		}
	} else {
		runLog("cron: job completed", "id", job.ID, "manual", manual)
		cs.clearFailureNotice(job.ID)
	}
	return nil
}

// mutePlatform wraps a Platform and discards all outgoing messages.
// Used for muted cron jobs that should execute without sending chat messages.
type mutePlatform struct {
	Platform
}

func (m *mutePlatform) Reply(_ context.Context, _ any, _ string) error { return nil }
func (m *mutePlatform) Send(_ context.Context, _ any, _ string) error  { return nil }

// unmutedPlatform strips the mute wrapper. A muted cron turn leaves *mutePlatform as the
// session's platform; an explicit `bothouse send` (e.g. --dm from the "整点想想要不要私聊"
// job) must still reach the chat, otherwise it is dropped while the CLI reports success.
func unmutedPlatform(p Platform) Platform {
	if m, ok := p.(*mutePlatform); ok && m.Platform != nil {
		return m.Platform
	}
	return p
}

func GenerateCronID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Errorf("generate cron id: %w", err))
	}
	return hex.EncodeToString(b)
}

func truncateStr(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

var cronWeekdays = map[Language][7]string{
	LangEnglish:            {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	LangChinese:            {"周日", "周一", "周二", "周三", "周四", "周五", "周六"},
	LangTraditionalChinese: {"週日", "週一", "週二", "週三", "週四", "週五", "週六"},
	LangJapanese:           {"日曜", "月曜", "火曜", "水曜", "木曜", "金曜", "土曜"},
	LangSpanish:            {"domingo", "lunes", "martes", "miércoles", "jueves", "viernes", "sábado"},
}

var cronMonths = map[Language][13]string{
	LangEnglish:            {"", "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
	LangChinese:            {"", "1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
	LangTraditionalChinese: {"", "1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
	LangJapanese:           {"", "1月", "2月", "3月", "4月", "5月", "6月", "7月", "8月", "9月", "10月", "11月", "12月"},
	LangSpanish:            {"", "ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"},
}

func cronLangNames(lang Language) (weekdays [7]string, months [13]string) {
	if w, ok := cronWeekdays[lang]; ok {
		weekdays = w
	} else {
		weekdays = cronWeekdays[LangEnglish]
	}
	if m, ok := cronMonths[lang]; ok {
		months = m
	} else {
		months = cronMonths[LangEnglish]
	}
	return
}

func isZhLikeLang(lang Language) bool {
	return lang == LangChinese || lang == LangTraditionalChinese || lang == LangJapanese
}

// parseStep parses a cron step field like "*/5" and returns (5, true).
func parseStep(field string) (int, bool) {
	if !strings.HasPrefix(field, "*/") {
		return 0, false
	}
	var n int
	if _, err := fmt.Sscanf(field[2:], "%d", &n); err == nil && n > 0 {
		return n, true
	}
	return 0, false
}

// CronExprToHuman converts a standard 5-field cron expression to a human-readable string.
func CronExprToHuman(expr string, lang Language) string {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return expr
	}
	minute, hour, dom, month, dow := fields[0], fields[1], fields[2], fields[3], fields[4]
	weekdays, months := cronLangNames(lang)
	cjk := isZhLikeLang(lang)
	allWild := dom == "*" && month == "*" && dow == "*"

	// Pure interval: */N * * * * → "Every N minutes"
	if minStep, ok := parseStep(minute); ok && hour == "*" && allWild {
		switch lang {
		case LangChinese:
			return fmt.Sprintf("每%d分钟", minStep)
		case LangTraditionalChinese:
			return fmt.Sprintf("每%d分鐘", minStep)
		case LangJapanese:
			return fmt.Sprintf("%d分ごと", minStep)
		case LangSpanish:
			return fmt.Sprintf("Cada %d min", minStep)
		default:
			return fmt.Sprintf("Every %d min", minStep)
		}
	}

	// Hour interval: M */N * * * → "Every N hours (:MM)"
	if hourStep, ok := parseStep(hour); ok && allWild {
		m := padZero(minute)
		if minute == "*" {
			m = "00"
		}
		switch lang {
		case LangChinese:
			return fmt.Sprintf("每%d小时 (:%s)", hourStep, m)
		case LangTraditionalChinese:
			return fmt.Sprintf("每%d小時 (:%s)", hourStep, m)
		case LangJapanese:
			return fmt.Sprintf("%d時間ごと (:%s)", hourStep, m)
		case LangSpanish:
			return fmt.Sprintf("Cada %d h (:%s)", hourStep, m)
		default:
			return fmt.Sprintf("Every %d h (:%s)", hourStep, m)
		}
	}

	var parts []string

	// Weekday
	if dow != "*" {
		if n, err := strconv.Atoi(dow); err == nil && n >= 0 && n <= 6 {
			if cjk {
				parts = append(parts, weekdays[n])
			} else {
				parts = append(parts, "Every "+weekdays[n])
			}
		} else {
			parts = append(parts, "weekday("+dow+")")
		}
	}

	// Month
	if month != "*" {
		if n, err := strconv.Atoi(month); err == nil && n >= 1 && n <= 12 {
			parts = append(parts, months[n])
		}
	}

	// Day of month
	if dom != "*" {
		if cjk {
			parts = append(parts, dom+"日")
		} else {
			parts = append(parts, "day "+dom)
		}
	}

	// Time
	if hour != "*" && minute != "*" {
		if minStep, ok := parseStep(minute); ok {
			switch lang {
			case LangChinese, LangTraditionalChinese:
				parts = append(parts, fmt.Sprintf("%s时 每%d分钟", padZero(hour), minStep))
			case LangJapanese:
				parts = append(parts, fmt.Sprintf("%s時 %d分ごと", padZero(hour), minStep))
			default:
				parts = append(parts, fmt.Sprintf("hour %s every %d min", padZero(hour), minStep))
			}
		} else {
			parts = append(parts, fmt.Sprintf("%s:%s", padZero(hour), padZero(minute)))
		}
	} else if hour != "*" {
		if cjk {
			parts = append(parts, hour+"時")
		} else {
			parts = append(parts, "hour "+hour)
		}
	} else if minute != "*" {
		if minStep, ok := parseStep(minute); ok {
			switch lang {
			case LangChinese:
				parts = append(parts, fmt.Sprintf("每%d分钟", minStep))
			case LangTraditionalChinese:
				parts = append(parts, fmt.Sprintf("每%d分鐘", minStep))
			case LangJapanese:
				parts = append(parts, fmt.Sprintf("%d分ごと", minStep))
			default:
				parts = append(parts, fmt.Sprintf("every %d min", minStep))
			}
		} else {
			switch lang {
			case LangChinese, LangTraditionalChinese:
				parts = append(parts, "每小时第"+minute+"分")
			case LangJapanese:
				parts = append(parts, "毎時"+minute+"分")
			default:
				parts = append(parts, "minute "+minute+" of every hour")
			}
		}
	}

	// Frequency hint
	if allWild {
		switch lang {
		case LangChinese, LangTraditionalChinese:
			return "每天 " + strings.Join(parts, " ")
		case LangJapanese:
			return "毎日 " + strings.Join(parts, " ")
		case LangSpanish:
			return "Diario " + strings.Join(parts, " ")
		default:
			return "Daily at " + strings.Join(parts, " ")
		}
	}
	if dow != "*" && month == "*" && dom == "*" {
		switch lang {
		case LangChinese, LangTraditionalChinese:
			return "每" + strings.Join(parts, " ")
		case LangJapanese:
			return "毎" + strings.Join(parts, " ")
		default:
			return strings.Join(parts, " at ")
		}
	}
	if dom != "*" && month == "*" && dow == "*" {
		switch lang {
		case LangChinese, LangTraditionalChinese:
			return "每月" + strings.Join(parts, " ")
		case LangJapanese:
			return "毎月" + strings.Join(parts, " ")
		case LangSpanish:
			return "Mensual, " + strings.Join(parts, ", ")
		default:
			return "Monthly, " + strings.Join(parts, ", ")
		}
	}

	if cjk {
		return strings.Join(parts, " ")
	}
	return strings.Join(parts, ", ")
}

func padZero(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// firstFailureNotice records text as the failure notice for jobID and reports
// whether it differs from the one already posted (11-26: one job timing out
// every few minutes posted 36 identical notices in a day).
func (cs *CronScheduler) firstFailureNotice(jobID, text string) bool {
	cs.failNoticeMu.Lock()
	defer cs.failNoticeMu.Unlock()
	if cs.failNoticed == nil {
		cs.failNoticed = make(map[string]string)
	}
	if prev, ok := cs.failNoticed[jobID]; ok && prev == text {
		return false
	}
	cs.failNoticed[jobID] = text
	return true
}

// clearFailureNotice forgets jobID's posted failure after a successful run, so
// the next failure is posted again.
func (cs *CronScheduler) clearFailureNotice(jobID string) {
	cs.failNoticeMu.Lock()
	delete(cs.failNoticed, jobID)
	cs.failNoticeMu.Unlock()
}

// notifyFailure tells the job's chat that it failed (maomao fork: failures used to
// be log-only, so a missed daily digest went unnoticed). Uses the job's own
// engine, or any engine whose platform can reach the session when the project
// is missing.
func (cs *CronScheduler) notifyFailure(job *CronJob, err error) {
	if job.SessionKey == "" || (job.Executor != "" && (job.Mute || isTestJob(job.Description, job.Prompt))) {
		return
	}
	name := job.Description
	if name == "" {
		name = truncateStr(job.Prompt, 30)
	}
	// 600: room for the output tail a failed shell job carries (shellExitError), not just "exit code 1".
	text := fmt.Sprintf("⚠️ 定时任务「%s」失败：%s", name, truncateStr(err.Error(), 600))
	if !cs.firstFailureNotice(job.ID, text) {
		slog.Info("cron: same failure already posted, not posting again until the job succeeds", "job", job.ID)
		return
	}
	cs.mu.RLock()
	engines := make([]*Engine, 0, len(cs.engines)+1)
	if e, ok := cs.engines[job.Project]; ok {
		engines = append(engines, e)
	}
	for p, e := range cs.engines {
		if job.Executor == "" && p != job.Project {
			engines = append(engines, e)
		}
	}
	cs.mu.RUnlock()
	for _, e := range engines {
		if job.Executor != "" {
			if err := e.SendToSessionWithOptions(job.SessionKey, text, nil, nil, SendOptions{Notice: true}); err != nil {
				slog.Warn("cron: could not notify original target", "job", job.ID, "error", err)
			}
			return
		}
		if sendErr := e.sendCronFailureNotice(job.ID, job.SessionKey, text); sendErr == nil {
			return
		}
	}
	slog.Warn("cron: could not notify failure", "job", job.ID)
}
