package core

// Team mode: the ten-minute watch on workspace handoffs (#574 B9). Every claim of a pool
// workspace records a check time (TeamHandoff.Due = claim + watchCheckAfter). At the check time
// a handoff still in work either shows progress (renewed by watchCheckAfter, silently,
// while it shows real progress; watchMaxRenew 0 = no cap) or is nudged once in the workspace
// channel. A second quiet check parks it (ParkTeamWorkspaceFor, as workspace park does). A
// renewal justified only by a session still being busy is capped at watchBusyMaxRenew, so a
// stuck turn cannot hold the workspace forever (PR #430 review P1). Same rule as the DSH
// gateway's task watch (dsh/collab/tasks.mjs CHECK_AFTER_S, MAX_RENEWALS).
// One watcher per bridge on the team workspace engine; the state lives in the
// team workspace file, so a restart re-arms it and a check missed while down fires on start.
//
// B9a: the watcher, its tick and the claim fields. B9b part 1 (#597 K5a): the progress signals
// (workspaceProgress). B9b part 2 (#597 K5b): APIServer.Start starts it (startHandoffWatch), and
// a hot load or removal moves it when another engine owns the team workspaces now. Until the
// watch is started on an engine (Engine.handoffWatchOn) a claim records no check time and the
// list shows no watch_due. Handoffs recorded before the start are old records and are not
// watched. The DSH gateway leaves bridge-claimed rooms to this watch (tasks.mjs tick), so one
// handoff has one watcher.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// watchCheckAfterDefault: the check time after a claim when config.toml does not set
// team_watch_check_mins.
const watchCheckAfterDefault = 10 * time.Minute

// WatchCheckSecondsEnv carries the check time to the DSH collab child (dsh/collab/tasks.mjs
// CHECK_AFTER_S), so the bridge's value is the only source.
const WatchCheckSecondsEnv = "BOTHOUSE_WATCH_CHECK_SECONDS"

// watchCheckAfterNs: the check time after a claim, in nanoseconds. Atomic because a config
// reload (SetTeamWatchCheckAfter), tests and BOTHOUSE_WATCH_TEST_SECONDS (startHandoffWatch)
// change it while claims read it.
var watchCheckAfterNs atomic.Int64

func init() { watchCheckAfterNs.Store(int64(watchCheckAfterDefault)) }

// watchCheckAfter is the current check time after a claim (see watchCheckAfterNs).
func watchCheckAfter() time.Duration { return time.Duration(watchCheckAfterNs.Load()) }

// SetTeamWatchCheckAfter sets the check time after a claim for the whole process
// (config.toml team_watch_check_mins); d <= 0 restores the default.
func SetTeamWatchCheckAfter(d time.Duration) {
	if d <= 0 {
		d = watchCheckAfterDefault
	}
	watchCheckAfterNs.Store(int64(d))
}

// Bounds of a workspace's own check time (TeamHandoff.CheckEvery): 12-07 user「不超过30分钟，最短3分钟…后续可以改」.
// config.toml team_watch_check_min_mins / team_watch_check_max_mins change them.
const (
	watchCheckMinDefault = 3 * time.Minute
	watchCheckMaxDefault = 30 * time.Minute
)

var watchCheckMinNs, watchCheckMaxNs atomic.Int64

func init() {
	watchCheckMinNs.Store(int64(watchCheckMinDefault))
	watchCheckMaxNs.Store(int64(watchCheckMaxDefault))
}

// SetTeamWatchCheckBounds sets the lower and upper bound of a workspace's own check time; a value
// <= 0 restores its default, and an upper bound under the lower one is raised to it.
func SetTeamWatchCheckBounds(lo, hi time.Duration) {
	if lo <= 0 {
		lo = watchCheckMinDefault
	}
	if hi <= 0 {
		hi = watchCheckMaxDefault
	}
	if hi < lo {
		hi = lo
	}
	watchCheckMinNs.Store(int64(lo))
	watchCheckMaxNs.Store(int64(hi))
}

// checkAfter is the check time of this handoff: the workspace's own estimate (CheckEvery) held
// between the bounds, else the global check time.
func (h TeamHandoff) checkAfter() time.Duration {
	if h.CheckEvery <= 0 {
		return watchCheckAfter()
	}
	d := h.CheckEvery
	if lo := time.Duration(watchCheckMinNs.Load()); d < lo {
		d = lo
	}
	if hi := time.Duration(watchCheckMaxNs.Load()); d > hi {
		d = hi
	}
	return d
}

// SetHandoffCheckEvery records the workspace's estimate (minutes) for the task id (teamHandoffID)
// in workspace session key, and moves the next check to now + that time (clamped). It can be
// called again while the task runs to change it.
func (e *Engine) SetHandoffCheckEvery(key, id string, mins int) (time.Duration, error) {
	if e == nil || e.dataDir == "" || key == "" || id == "" || mins <= 0 {
		return 0, fmt.Errorf("eta needs a workspace session, its task and minutes > 0")
	}
	path := teamWorkspacePath(e.dataDir)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		return 0, err
	}
	wk := teamChatKey(key)
	for i, x := range st.Handoffs[wk] {
		if teamHandoffID(x) != id {
			continue
		}
		if !teamHandoffOpen(x) {
			return 0, fmt.Errorf("the task is no longer in work")
		}
		x.CheckEvery = time.Duration(mins) * time.Minute
		d := x.checkAfter()
		if !x.Due.IsZero() {
			x.Due = time.Now().Add(d)
		}
		x.Nudged, x.Since = false, time.Time{}
		st.Handoffs[wk][i] = x
		return d, saveTeamWorkspacesLocked(path, st)
	}
	return 0, fmt.Errorf("no such task in %s", wk)
}

// watchCheckSecondsEnv: "BOTHOUSE_WATCH_CHECK_SECONDS=<n>" for a child that keeps its own watch.
func watchCheckSecondsEnv() string {
	return WatchCheckSecondsEnv + "=" + strconv.Itoa(int(watchCheckAfter()/time.Second))
}

// watchMaxRenew caps renewals on progress; 0 means no cap (renew while there is progress, #429).
// Var only so tests can change it. This cap counts all renewals; a busy-only renewal is
// additionally capped by watchBusyMaxRenew.
var watchMaxRenew = 0

// watchBusyMaxRenew caps renewals granted only because a session of the workspace is still in
// a turn with no agent event in the window (a stuck turn). A busy turn that keeps producing tool
// calls/results or text events is real progress (workspaceEventActive) and does not use this
// budget. Without the cap a stuck turn that holds the session renews forever under
// watchMaxRenew = 0 (PR #430 review P1). Two checks = 30 minutes, the old cap. Source: the
// pre-#429 watchMaxRenew default of 2.
const watchBusyMaxRenew = 2

// Live native background work has six renewals running (TeamHandoff.BgRenewed). Counted over the
// whole task, a task an hour in was nudged and parked at its first wait on a background command.
const watchMaxBackgroundRenew = 6

// watchCanRenew: a watch renewed n times may renew again on progress.
func watchCanRenew(n int) bool { return watchMaxRenew <= 0 || n < watchMaxRenew }

// watchProgress says why a check found progress. A busy-only renewal (no agent event in the
// window) has its own budget; real progress (a post, a finished turn on Feishu, a tool/text
// event from a busy turn) is unlimited and resets that budget.
type watchProgress int

const (
	watchProgressNone watchProgress = iota
	watchProgressBusy
	watchProgressReal
)

const (
	// Source: B9 plan v3「park 返回其他错误…Due 推后 1 分钟重试，最多 3 次」.
	watchParkRetries = 3
	// Source: same plan line (retry after 1 minute); also used for a platform not connected yet.
	watchRetryDelay = time.Minute
)

// watchIdleWake: the watcher re-reads the state at least this often (the retry delay, or the
// check time when shorter), so a claim made while it sleeps is checked on time.
func watchIdleWake() time.Duration {
	if d := watchCheckAfter(); d < watchRetryDelay {
		return d
	}
	return watchRetryDelay
}

// handoffWatch checks the handoffs of one engine's team workspace file.
type handoffWatch struct {
	e   *Engine
	now func() time.Time
	// park pauses the handoff (chat, at) of workspace key and frees the workspace when it was the
	// last task there (APIServer.parkAndReset: also resets the teammates' sessions).
	park func(key, chat string, at time.Time) (bool, error)
	// progress: why the workspace showed progress since `since` (workspaceProgress; nil =
	// none). An error: the signal could not be read this time (retried, see check).
	progress func(key string, h TeamHandoff, since time.Time) (watchProgress, error)
	// engines: the role engines whose sessions in the workspace count as work in progress (all
	// engines of the bridge once started; the watch's own engine before).
	engines func() []*Engine
	// resume stops the stuck turn of workspace key, tells the chat and wakes the workspace to
	// continue the task (autoResume, set by startHandoffWatch; nil = park at once).
	resume func(p Platform, key string, h TeamHandoff)
	// beat: when the main loop last started an iteration (UnixNano; stallLoop reports a stall).
	beat atomic.Int64
	// started: when this process's watch began (run sets it; zero = never re-arm). rearmed: the
	// watches whose turn-end wake was armed again after the restart (rearmIdleWakes).
	started time.Time
	rearmed map[string]bool
	// round: while tick runs, the posts to each owner chat, sent as one post per chat at its end
	// (#2510: a chat is followed as a whole). nil outside a tick: sendOwner posts at once.
	round map[string]*watchRoundPost
	// closeRetry tracks backoff and circuit-breaker state for auto-closing returned items
	// when automatic verification is disabled.
	closeRetry map[int]*taskReviewCloseState
}

func newHandoffWatch(e *Engine) *handoffWatch {
	w := &handoffWatch{
		e:       e,
		now:     time.Now,
		park:    e.ParkTeamWorkspaceFor,
		engines: func() []*Engine { return []*Engine{e} },
	}
	w.progress = w.workspaceProgress
	return w
}

// handoffWatchRun: the one watch an API server runs (all engines share the data dir, so one
// team workspace file and one watcher for it).
type handoffWatchRun struct {
	mu      sync.Mutex
	serving bool               // Start ran: register/unregister re-pick the engine
	e       *Engine            // the engine it runs on; nil = none
	stop    context.CancelFunc // ends it
	done    chan struct{}      // closed when its goroutine returned
}

// startHandoffWatch runs the watch on the team workspace engine until the bridge stops.
// BOTHOUSE_WATCH_TEST_SECONDS (seconds, only for checking the watch end to end) shortens the
// check time. Called when the API server starts (after the platforms are added, before it
// serves) and after a project is hot-loaded or removed: when teamWorkspaceEngine() is another
// engine now, the old watch is stopped and waited for first, so one handoff is never checked by
// two watchers.
func (s *APIServer) startHandoffWatch() {
	s.watch.mu.Lock()
	s.watch.serving = true
	s.watch.mu.Unlock()
	s.rewatchIfServing()
}

func (run *handoffWatchRun) stopLocked() {
	if run.e == nil {
		return
	}
	run.stop()
	<-run.done
	run.e.handoffWatchOn.Store(false)
	run.e, run.stop, run.done = nil, nil, nil
}

func (s *APIServer) rewatchIfServing() {
	r := &s.watch
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.serving {
		return
	}
	e := s.teamWorkspaceEngine()
	if e == r.e {
		return // already running there (or no engine, none before)
	}
	r.stopLocked()
	if e == nil {
		return
	}
	if v := os.Getenv("BOTHOUSE_WATCH_TEST_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			watchCheckAfterNs.Store(int64(time.Duration(n) * time.Second))
		}
	}
	if !e.handoffWatchOn.CompareAndSwap(false, true) {
		return // already running
	}
	w := newHandoffWatch(e)
	w.park = s.watchPark(e)
	w.resume = w.autoResume
	w.engines = func() []*Engine {
		s.mu.RLock()
		defer s.mu.RUnlock()
		out := make([]*Engine, 0, len(s.engines))
		for _, x := range s.engines {
			out = append(out, x)
		}
		return out
	}
	ctx, stop := context.WithCancel(e.ctx)
	done := make(chan struct{})
	r.e, r.stop, r.done = e, stop, done
	activeHandoffWatch.Store(w)
	go func() {
		defer close(done)
		defer activeHandoffWatch.CompareAndSwap(w, nil)
		w.run(ctx)
	}()
	slog.Info("team workspace watch started", "project", e.name, "check_after", watchCheckAfter())
}

// watchParkWhy: the reason on a task the watch itself paused, not a person (a late handback of it
// is still taken, WorkspaceExit).
const watchParkWhy = "watch: no progress"

// watchPark is the watch's park: the watch is outside the turn, so its park stops what still runs
// in the workspace before giving it back (#699; 11-11 15:42 it passed stop=false and the paused
// #677 kept running while #679 was handed to the same workspace, #698 ①).
func (s *APIServer) watchPark(e *Engine) func(key, chat string, at time.Time) (bool, error) {
	return func(key, chat string, at time.Time) (bool, error) {
		return s.parkAndReset(e, key, chat, at, watchParkWhy, true)
	}
}

func (w *handoffWatch) run(ctx context.Context) {
	w.started = w.now()
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	for _, loop := range []func(context.Context){w.sweepLoop, w.idleDeleteLoop, w.stallLoop, w.autostartLoop, w.prEventLoop} {
		workers.Go(func() { loop(ctx) })
	}
	var recovered, reviewHour time.Time
	for {
		if ProcessRetiring() { // the new process keeps the watch (handover.go); two would post each round twice (#2510)
			return
		}
		w.beat.Store(w.now().UnixNano())
		if now := w.now(); now.Sub(recovered) >= teamReportRecoveryEvery {
			recovered = now
			for _, eng := range w.engines() {
				eng.recoverPendingReports(true)
			}
		}
		now := w.now()
		hour := now.Truncate(teamWorkspaceReconcileEvery)
		w.reconcileTaskReviews(now, !hour.Equal(reviewHour))
		reviewHour = hour
		w.retryWaitingExternal(now)
		next := w.tick(w.now())
		wait := watchIdleWake()
		if !next.IsZero() {
			if d := next.Sub(w.now()); d < wait {
				wait = d
			}
		}
		if wait <= 0 {
			wait = time.Millisecond
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// sweepLoop runs the hourly workspace release on its own goroutine. 2026-11-03 the
// shared loop below stopped after 23:35 (its last 10-minute check); the hourly release
// last ran 22:25 and nothing was freed until the 11-04 10:28 restart freed 11 workspaces
// at once. A stall in a review, recovery or check step must not keep paused or finished
// work holding workspaces, so the release no longer waits behind them. This mitigates and
// collects evidence; the root cause of that stall is not known (the restart lost it).
func (w *handoffWatch) sweepLoop(ctx context.Context) {
	for {
		if ProcessRetiring() {
			return
		}
		freed := w.reconcileTeamWorkspaces(w.now())
		slog.Info("team workspace: hourly sweep", "freed", len(freed))
		t := time.NewTimer(teamWorkspaceReconcileEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// idleDeleteLoop deletes idle workspaces hourly (#1788). Its first run waits
// teamWorkspaceReconcileGrace: 11-19 10:16 the run at start came 2 s before Discord connected, so
// every channel check failed and nothing was deleted or dropped until the next hour.
func (w *handoffWatch) idleDeleteLoop(ctx context.Context) {
	wait := teamWorkspaceReconcileGrace
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		deleted := w.e.sweepIdleTeamWorkspaces(w.now())
		slog.Info("team workspace: idle delete sweep", "deleted", len(deleted))
		wait = teamWorkspaceReconcileEvery
	}
}

const (
	// watchStallCheck: how often the stall detector looks. Source: 沿用十分钟看门
	// (watchCheckAfterDefault, user 2026-10-23「这10分钟之内搞不完就滚蛋」).
	watchStallCheck = watchCheckAfterDefault
	// watchStallAfter: no new main-loop iteration for this long counts as stalled. Source:
	// 沿用每小时收口 teamWorkspaceReconcileEvery; the loop normally wakes at least every
	// watchRetryDelay (1 minute), and its slowest step, a lead script, is capped at
	// leadScriptTimeout (2 minutes), so an hour is far past any normal iteration.
	watchStallAfter = teamWorkspaceReconcileEvery
)

// stallLoop checks the main loop's heartbeat on its own short ticker, independent of the
// sweep (which could block on the same lock as the stalled step).
func (w *handoffWatch) stallLoop(ctx context.Context) {
	t := time.NewTicker(watchStallCheck)
	defer t.Stop()
	var reported int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if ProcessRetiring() { // #2481: a retired process leaves this to the new one (handover.go)
			continue
		}
		reported = w.checkStall(w.now(), reported)
	}
}

// checkStall reports a stalled main loop once per stall: every goroutine's stack goes to its
// own file under <data>/logs (a busy bridge's dump is megabytes), the log gets the path.
// Returns the heartbeat already reported.
func (w *handoffWatch) checkStall(now time.Time, reported int64) int64 {
	beat := w.beat.Load()
	if beat == 0 || beat == reported || now.Sub(time.Unix(0, beat)) < watchStallAfter {
		return reported
	}
	since := time.Unix(0, beat)
	path := ""
	if w.e != nil && w.e.dataDir != "" {
		dir := filepath.Join(w.e.dataDir, "logs")
		path = filepath.Join(dir, "watch-stall-"+now.Format("20060102-150405")+".txt")
		var stacks bytes.Buffer
		_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2) // same dump as net/http/pprof goroutine?debug=2
		if err := os.MkdirAll(dir, 0o700); err == nil {
			err = os.WriteFile(path, stacks.Bytes(), 0o600)
			if err != nil {
				path = "write failed: " + err.Error()
			}
		} else {
			path = "mkdir failed: " + err.Error()
		}
	}
	slog.Error("team workspace watch: main loop stalled", "since", since.Format(time.RFC3339), "stacks", path)
	return beat
}

// watchDue is one handoff whose check time has come.
type watchDue struct {
	key string // "<platform>:<workspace id>"
	h   TeamHandoff
}

// tick checks every handoff due at now and returns the next check time (zero: none).
func (w *handoffWatch) tick(now time.Time) time.Time {
	e := w.e
	if e == nil || e.dataDir == "" {
		return time.Time{}
	}
	path := teamWorkspacePath(e.dataDir)
	var due, soon []watchDue
	var pending []watchDue
	var next time.Time
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("team watch: workspace state unreadable; no check this round", "error", err)
		return time.Time{}
	}
	for key, list := range st.Handoffs {
		for _, h := range list {
			if !teamHandoffOpen(h) || h.Due.IsZero() || h.Idle.Returned {
				continue
			}
			if h.Stages != nil && len(h.Stages.Pending) != 0 {
				pending = append(pending, watchDue{key, h})
			}
			if !now.Before(h.Due) {
				due = append(due, watchDue{key, h})
				continue
			}
			if next.IsZero() || h.Due.Before(next) {
				next = h.Due
			}
			if h.Due.Sub(now) <= watchRoundWindow(h) {
				soon = append(soon, watchDue{key, h})
			}
		}
	}
	var idle []idleAssignment
	if !w.started.IsZero() {
		for key, list := range st.Handoffs {
			for _, h := range list {
				if teamHandoffOpen(h) && !h.Due.IsZero() && !h.Idle.Ended.IsZero() && h.Idle.Ended.Before(w.started) &&
					!h.Idle.Returned && !h.Idle.Reported && !w.rearmed[key+"|"+h.At.String()] {
					idle = append(idle, idleAssignment{key, h, false})
				}
			}
		}
	}
	teamWorkspaceStore.mu.Unlock()
	for _, work := range pending {
		platform, _, _ := strings.Cut(work.key, ":")
		if sender := e.watchTarget(work.key, work.h.Owner); sender != nil {
			queueWorkspaceFacts(sender, sender.lookupReadyPlatform(platform), work.key, work.h, nil, now)
		} else {
			slog.Warn("stage: original sender unavailable; keeping pending facts", "board", work.h.Board)
		}
	}
	if w.rearmIdleWakes(idle) {
		next = now.Add(watchRearmRetry) // a platform is not connected yet: look again soon
	}
	if len(due) == 0 {
		return next
	}
	due = w.joinRound(due, soon)
	w.round = map[string]*watchRoundPost{}
	for _, d := range due {
		if n := w.check(d, now); !n.IsZero() && (next.IsZero() || n.Before(next)) {
			next = n
		}
	}
	w.flushRound()
	w.alignRounds(due, now)
	return next
}

// watchRearmRetry: how soon tick looks again while a platform a pending wake needs is not
// connected yet after a restart. Source: watchTurnEndDelay, the wake's own delay.
const watchRearmRetry = 15 * time.Second

// rearmIdleWakes arms the turn-end wake again for workspace handoffs whose last turn ended before
// this process started without a handback (#1724). armIdleWake's timer lives in memory: a restart
// between a turn's end and its wake dropped it, and the workspace waited for the next ten-minute
// check. A turn the restart interrupted is not touched here: turn resume delivers it
// (ResumeInterruptedTurns), and fireIdleWake does nothing while a turn runs. Returns true while
// some watch still waits for its platform.
func (w *handoffWatch) rearmIdleWakes(idle []idleAssignment) (waiting bool) {
	for _, a := range idle {
		if IsWatchdogPaused(a.key) {
			continue
		}
		plat, _, _ := strings.Cut(a.key, ":")
		if w.e.lookupReadyPlatform(plat) == nil {
			waiting = true
			continue
		}
		if w.rearmed == nil {
			w.rearmed = map[string]bool{}
		}
		w.rearmed[a.key+"|"+a.h.At.String()] = true
		target := w.e.watchTarget(a.key, a.h.Owner)
		if target == nil || w.turnResumePending(a.key) {
			continue
		}
		slog.Info("idle watch: turn-end wake armed again after the restart", "workspace", a.key, "board", a.h.Board, "ended", a.h.Idle.Ended.Format(time.RFC3339))
		target.armIdleWake(a)
	}
	return waiting
}

// turnResumePending: a turn in workspace key was running when the last process stopped and is
// still in a journal, i.e. turn resume owns its continuation.
func (w *handoffWatch) turnResumePending(key string) bool {
	for _, x := range w.engines() {
		if x == nil {
			continue
		}
		if j := x.turnJournalStore(); j != nil {
			for _, en := range j.Inherited() {
				if teamChatKey(en.SessionKey) == key {
					return true
				}
			}
		}
	}
	return false
}

// updateHandoff changes the recorded handoff (key, chat, at) under the store lock and saves.
// ok false: it is gone or no longer in work.
func (w *handoffWatch) updateHandoff(key string, h TeamHandoff, f func(*TeamHandoff)) (ok bool, err error) {
	path := teamWorkspacePath(w.e.dataDir)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(path)
	if err != nil {
		return false, err
	}
	for i, x := range st.Handoffs[key] {
		if x.Chat == h.Chat && x.At.Equal(h.At) {
			if !teamHandoffOpen(x) || x.Idle.Returned {
				return false, nil
			}
			f(&st.Handoffs[key][i])
			return true, saveTeamWorkspacesLocked(path, st)
		}
	}
	return false, nil
}

// updateHandoffIfDue is updateHandoff that also requires the stored Due to be still h.Due: the
// watch of every role engine reads the one shared store, and three of them renewed #2508 at
// 19:32:22 and posted its progress three times (#2503). Only the first to claim this due time acts.
func (w *handoffWatch) updateHandoffIfDue(key string, h TeamHandoff, f func(*TeamHandoff)) (bool, error) {
	claimed := false
	ok, err := w.updateHandoff(key, h, func(x *TeamHandoff) {
		if x.Due.Equal(h.Due) {
			f(x)
			claimed = true
		}
	})
	return ok && claimed, err
}

// check handles one due handoff; returns its next check time (zero: no longer watched).
func (w *handoffWatch) check(d watchDue, now time.Time) time.Time {
	key, h := d.key, d.h
	if IsWatchdogPaused(key) {
		slog.Info("team watch: check deferred due to atomic stop hold", "workspace", key, "chat", h.Chat)
		return now.Add(watchRetryDelay)
	}
	if w.e.team != nil && h.Board > 0 && followBlocked(readTeamTaskBoard(w.e.team.dir))[h.Board] {
		return now.Add(h.checkAfter())
	}
	ca := h.checkAfter() // this task's own check time (CheckEvery, from the workspace's estimate), else the global one
	plat, _, _ := strings.Cut(key, ":")
	p := w.e.lookupReadyPlatform(plat)
	if p == nil {
		// The platform is not connected (yet): nothing is sent or parked; try again later, never
		// drop the check.
		return now.Add(watchRetryDelay)
	}
	// Only a recorded terminal event owns idle wakeups. A missing owner or
	// event must not silently renew a handoff forever at each deadline.
	target := w.e.watchTarget(key, h.Owner)
	if target != nil && !target.quotaCoolingFor(target.admissionQuotaScope(target.agent, key)).IsZero() {
		return now.Add(watchRetryDelay) // quota takeover changes the owner; never nudge the cooling role
	}
	// A held item is waiting for the release, not failing: never nudge, resume or park it while
	// the mark stands (#984 review N1: the watchdog ignored the hold, so a held turn with no
	// terminal event was still parked, against README「不 park、会话和工作区留着」).
	if w.e.boardReleaseHeld(key, h) {
		due := now.Add(watchRetryDelay)
		ok, err := w.updateHandoff(key, h, func(x *TeamHandoff) { x.Due = due })
		if !ok && err == nil {
			return time.Time{}
		}
		if err == nil {
			slog.Info("team watch: held for a release, not judging progress", "workspace", key, "chat", h.Chat)
			return due
		}
		slog.Warn("team watch: save release hold skip failed", "workspace", key, "error", err)
	}
	busy := w.workspaceBusy(key)
	// The task this handoff was claimed for is no longer in work in this workspace (handed back
	// or closed from another one, or claimed into another one) and nothing runs here: there is no
	// progress to judge and nobody to nudge. The handoff ends without a word and the workspace
	// goes back to the pool. 11-17 #1748: a rework claimed 工作区4 and then 工作区1 for the same
	// task; 工作区1 did the work and handed back, and twenty minutes later the watch told the chat
	// that 工作区4 「」 made no progress, stopped nothing there and woke it to continue.
	if !busy && w.taskLeftWorkspace(key, h) {
		_, err := w.park(key, h.Chat, h.At)
		if err == nil || errors.Is(err, ErrTeamWorkspaceNotOwned) {
			slog.Info("team watch: the task is no longer in this workspace; handoff ended without a notice", "workspace", key, "chat", h.Chat, "board", h.Board)
			_, _ = w.updateHandoff(key, h, func(x *TeamHandoff) { x.Due = time.Time{} })
			return time.Time{}
		}
		slog.Warn("team watch: ending a handoff whose task left the workspace failed; retried", "workspace", key, "board", h.Board, "error", err)
		return now.Add(watchRetryDelay)
	}
	// Live background work (a bgrun task, or a subagent still running) is work in progress even
	// when the turn that started it has ended. Judge it before the turn-end idle wake: that wake
	// exists to continue a turn nobody is running, and fireIdleWake itself declines while
	// background work is live (idleWorkInFlight, team_idle_watch.go), so arming it here only
	// pushed the next check ten minutes out without renewing the handoff or recording board
	// progress (#2280: #2277's fin2277 run and #2278's subagent were live, progress_at stayed 0,
	// and the table woke the lead at exactly +1h with 「交出 1 小时没人接」).
	background, observed := w.workspaceBackgroundProgress(key, h.Due.Add(-ca))
	if !busy && !background && target != nil && !h.Idle.Ended.IsZero() && !h.Idle.Returned && !h.Idle.Reported {
		target.armIdleWake(idleAssignment{key, h, false})
		due := now.Add(ca)
		_, _ = w.updateHandoff(key, h, func(x *TeamHandoff) { x.Due = due })
		return due
	}
	if h.ParkFails == 0 && (watchCanRenew(h.Renewed) || background && h.Renewed < watchMaxBackgroundRenew) && w.progress != nil {
		since := h.Since
		if since.IsZero() {
			since = h.Due.Add(-ca)
			if h.At.After(since) {
				since = h.At
			}
		}
		progressed, perr := w.progress(key, h, since)
		if perr != nil {
			slog.Warn("team watch: progress signal unreadable; counted as no progress", "workspace", key, "error", perr)
		}
		if progressed != watchProgressNone {
			due := h.Due.Add(ca)
			if !due.After(now) {
				due = now.Add(ca)
			}
			bgOnly := background && !observed && !w.workspaceEventActive(key, since) && !w.workspaceTurnSince(key, since)
			ok, err := w.updateHandoffIfDue(key, h, func(x *TeamHandoff) {
				x.Due = due
				x.Renewed++
				if bgOnly {
					x.BgRenewed++
				} else {
					x.BgRenewed = 0
				}
				x.Since = time.Time{}
				x.Nudged = false
				if progressed == watchProgressBusy {
					x.BusyRenewed++
				} else {
					x.BusyRenewed = 0
				}
			})
			if !ok && err == nil {
				return time.Time{}
			}
			if err == nil {
				slog.Info("team watch: progress, renewed", "workspace", key, "chat", h.Chat, "renew", h.Renewed+1, "max", watchMaxRenew, "busy", busy, "busy_only", progressed == watchProgressBusy)
				// #208: the renewal is the only moment the bridge knows the workspace is alive;
				// record it on the board row too (#208 交接 :10), or the table keeps counting from
				// the hand edit and calls live work stuck.
				w.markBoardProgress(key, h, since, now)
				w.postChatProgress(p, key, h, progressed, background && !busy, since, now)
				return due
			}
			slog.Warn("team watch: save renewal failed; parking instead", "workspace", key, "error", err)
		}
	}

	// No progress (or renewals used up): nudge, then allow one check window to respond. Nudged
	// is saved before the send: a task handed back meanwhile gets no nudge, and a crash between
	// the two loses at most that one nudge, never sends it twice.
	if !h.Nudged {
		due := now.Add(ca)
		ok, err := w.updateHandoff(key, h, func(x *TeamHandoff) {
			x.Nudged = true
			x.Due = due
			x.Since = now
		})
		switch {
		case err != nil:
			slog.Warn("team watch: save nudge failed; parking without it", "workspace", key, "error", err)
		case !ok:
			return time.Time{} // handed back, closed or parked meanwhile
		default:
			nh := h
			if w.e.watchOwns(p, h.Owner) || w.e.watchOwnerIsPerson(plat, h.Chat, h.Owner) {
				nh.Owner = "" // the posting bot owns the task (a lone bot does not mention itself), or the owner is a person
			}
			if err := w.send(p, key, watchNudgeText(plat, nh)); err != nil {
				slog.Warn("team watch: nudge failed; preserving the response window", "workspace", key, "error", err)
			}
			return due
		}
	}
	// First time without progress after the nudge: stop the stuck turn and wake the workspace to
	// continue once (a hung request or a killed session otherwise parks the task silently); the
	// next no-progress check parks.
	if !h.AutoResumed && h.ParkFails == 0 && w.resume != nil {
		due := now.Add(ca)
		ok, err := w.updateHandoff(key, h, func(x *TeamHandoff) {
			x.AutoResumed = true
			x.Nudged = true // the resume is the warning: the next check without progress parks
			x.Renewed = 0
			x.BusyRenewed, x.BgRenewed = 0, 0
			x.Since = now
			x.Due = due
		})
		switch {
		case err == nil && !ok:
			return time.Time{}
		case err == nil:
			slog.Info("team watch: no progress; stopped the turn and resumed the task once", "workspace", key, "chat", h.Chat)
			w.resume(p, key, h)
			return due
		}
		slog.Warn("team watch: save auto-resume failed; parking instead", "workspace", key, "error", err)
	}
	freed, err := w.park(key, h.Chat, h.At)
	switch {
	case err == nil:
		slog.Info("team watch: no progress at the check time; task parked", "workspace", key, "chat", h.Chat, "freed", freed)
		if w.e.chatHearsStops(p, h.Chat) {
			return time.Time{}
		}
		notice := w.e.i18n.Tf(MsgWatchParkedNotice, channelLabel(plat, teamChannelID(key)), h.Title)
		it := teamTaskBoardItem{ID: h.Board}
		if row := w.e.boardItemByID(h.Board); row != nil {
			it = *row
		}
		// This chat has no ② line, and the ② line is what wakes the lead (announceChatStops).
		owner, oerr := w.e.handoffOwnerChat(h)
		if oerr != nil {
			slog.Error("team watch: parked task owner unresolved", "board", h.Board, "error", oerr)
			if err := recordChatStopException(w.e, it, h.Chat, notice, now); err != nil {
				slog.Error("team watch: save owner exception failed", "board", h.Board, "error", err)
			}
		} else {
			if !w.e.wakeInternalChatStop(it, owner, notice) {
				slog.Error("team watch: parked task owner not woken", "chat", owner, "board", h.Board)
				if err := recordChatStopException(w.e, it, owner, notice, now); err != nil {
					slog.Error("team watch: save wake exception failed", "board", h.Board, "error", err)
				}
				if serr := w.sendOwner(p, h, notice+"\n异常：无法唤醒内部负责人，需要人工处理。"); serr != nil {
					slog.Warn("team watch: report wake failure failed", "board", h.Board, "error", serr)
				}
			}
		}
		return time.Time{}
	case errors.Is(err, ErrTeamWorkspaceNotOwned):
		// Handed back, closed or the workspace went to someone else meanwhile: nothing to park.
		slog.Info("team watch: task already ended; not parked", "workspace", key, "chat", h.Chat, "reason", err)
		_, _ = w.updateHandoff(key, h, func(x *TeamHandoff) { x.Due = time.Time{} })
		return time.Time{}
	}
	fails := h.ParkFails + 1
	if fails < watchParkRetries {
		due := now.Add(watchRetryDelay)
		slog.Warn("team watch: park failed; retrying", "workspace", key, "attempt", fails, "error", err)
		if _, serr := w.updateHandoff(key, h, func(x *TeamHandoff) { x.ParkFails = fails; x.Due = due }); serr != nil {
			slog.Warn("team watch: save park retry failed", "workspace", key, "error", serr)
		}
		return due
	}
	slog.Error("team watch: park failed; giving up", "workspace", key, "attempts", fails, "error", err)
	_, _ = w.updateHandoff(key, h, func(x *TeamHandoff) { x.ParkFails = fails; x.Due = time.Time{} })
	if serr := w.sendOwner(p, h, "看门暂停失败："+channelLabel(plat, teamChannelID(key))+"："+err.Error()); serr != nil {
		slog.Warn("team watch: report park failure failed", "chat", h.Chat, "error", serr)
	}
	return time.Time{}
}

// taskLeftWorkspace: handoff h was claimed for a board item whose state record says it is not in
// work in workspace key any more. False for a handoff without a board item, a task the store has
// never seen, and an unreadable store (the check goes on as before).
func (w *handoffWatch) taskLeftWorkspace(key string, h TeamHandoff) bool {
	if h.Board <= 0 || w.e == nil || w.e.dataDir == "" {
		return false
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	t, inWork, err := teamTaskInWorkOnLocked(w.e.dataDir, h.Board, key)
	return err == nil && t.ID == h.Board && !inWork
}

// taskInWorkspace reports whether the bridge's authoritative task store still
// records h.Board as actively in work on workspace key.
func (w *handoffWatch) taskInWorkspace(key string, h TeamHandoff) bool {
	if h.Board <= 0 || w.e == nil || w.e.dataDir == "" {
		return false
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	t, inWork, err := teamTaskInWorkOnLocked(w.e.dataDir, h.Board, key)
	return err == nil && t.ID == h.Board && inWork
}

// watchHistoryLimit: how many recent posts of the workspace channel a check reads (one request;
// Discord's maximum per request).
const watchHistoryLimit = 100

// watchLeadingMentions: what a post opens with before its own text: mentions ("<@id>" live,
// "@name" as channel history renders them) and the reply quote
// Discord's history puts first ("[回复 name：…] "). "@name" stops at 【 and [: "<@橘>【接】…" with no
// space renders as "@橘【接】…" and the stance line must stay visible.
var watchLeadingMentions = regexp.MustCompile(`^(?:(?:<@[!&]?\d+>|@[^\s【\[]+|\[回复 [^\]]*\])\s*)+`)

var watchFeishuMention = regexp.MustCompile(`user_id="([^"]+)"`)

// workspaceProgress: the task in workspace key showed progress since `since`. A busy session that
// produced an agent event in the window (tool call/result, text stream: interactiveState.lastEventAt)
// counts as real progress, so a working DSH/ACP member is not parked as a stuck turn. A busy session
// without events is a busy-only renewal, capped by watchBusyMaxRenew. Otherwise the owner posted in
// the workspace channel since then, not counting status and stance lines. A platform that cannot
// read channel history (Feishu) uses the sessions instead: a session of the workspace ended a turn
// since then (Session.UpdatedAt; B9 plan 9b item 2). An error: the history request failed (check
// retries it).
func (w *handoffWatch) workspaceProgress(key string, h TeamHandoff, since time.Time) (watchProgress, error) {
	running, observed := w.workspaceBackgroundProgress(key, since)
	if observed || running && h.BgRenewed < watchMaxBackgroundRenew {
		return watchProgressReal, nil
	}
	if !running && w.workspaceBusy(key) {
		if w.workspaceEventActive(key, since) {
			slog.Info("team watch: a busy session is producing agent events", "workspace", key, "chat", h.Chat)
			return watchProgressReal, nil
		}
		if h.BusyRenewed < watchBusyMaxRenew {
			slog.Info("team watch: a session of the workspace is running a turn", "workspace", key, "chat", h.Chat, "busy_renew", h.BusyRenewed)
			return watchProgressBusy, nil
		}
		slog.Info("team watch: the workspace is still busy but its busy renewals are used up; checking for real progress", "workspace", key, "chat", h.Chat)
	}
	// #699 E: progress is what the turns of the workspace did (events above, or a turn that ended
	// in the window), never what the channel history shows: the status/stance/self prefix tables
	// and the read-retry they needed are gone (design §4 row 5).
	if w.workspaceTurnSince(key, since) {
		return watchProgressReal, nil
	}
	return watchProgressNone, nil
}

// workspaceBackgroundProgress reads tracked commands and the native task state
// used by idle cleanup and the child table. Inspect active agent processes even
// after the parent turn unlocks; Session.Busy alone cannot describe their lifetime.
func (w *handoffWatch) workspaceBackgroundProgress(key string, since time.Time) (running, observed bool) {
	dirs := make(map[string]bool)
	for _, e := range w.engines() {
		if e == nil {
			continue
		}
		// bgrun is tracked outside the agent process. Both periodic progress and
		// idle wake decisions use its output window and completion record. Recent
		// output is measured progress, independent of the native-task renewal cap.
		if e.watchBackgroundRun(key) != "" {
			return true, true
		}
		e.interactiveMu.Lock()
		var states []*interactiveState
		for k, state := range e.interactiveStates {
			if _, ok := interactiveSessionInWorkspace(k, key); ok {
				states = append(states, state)
			}
		}
		e.interactiveMu.Unlock()
		for _, state := range states {
			state.mu.Lock()
			as, dir := state.agentSession, state.workspaceDir
			state.mu.Unlock()
			if dir != "" {
				dirs[dir] = true
			}
			if as == nil || !as.Alive() {
				continue
			}
			if agentHasBackgroundWork(as) {
				return true, false
			}
		}
	}
	if _, turns := w.peerTurns(key); peerOnlyBackground(turns) {
		return true, false
	}
	// Successful pushes update remote-tracking reflogs with "update by push".
	// Use the local observation time, not a commit's author/committer timestamp;
	// a freshly pushed older commit still represents progress in this window.
	for dir := range dirs {
		ctx, cancel := context.WithTimeout(w.e.ctx, 3*time.Second)
		cmd := exec.CommandContext(ctx, "git", "-C", dir, "reflog", "show", "@{upstream}", "--grep-reflog=^update by push$", "-1", "--date=unix", "--format=%gD")
		out, err := cmd.Output()
		cancel()
		if err != nil { // no repository, upstream or readable push history
			continue
		}
		ref := strings.TrimSpace(string(out))
		if _, at, ok := strings.Cut(ref, "@{"); ok {
			seconds, err := strconv.ParseInt(strings.TrimSuffix(at, "}"), 10, 64)
			if err == nil && seconds >= since.Unix() {
				return false, true
			}
		}
	}
	return false, false
}

// workspaceTurnSince: a turn in workspace key ended at or after since (the turn fact, #699 E;
// before, a session's UpdatedAt, which its creation and every unlock also moved).
func (w *handoffWatch) workspaceTurnSince(key string, since time.Time) bool {
	return teamTurnEndedSince(key, since)
}

// workspaceBusy: a turn is running in workspace key on any role engine (the turn fact, #699 B;
// team_turn_fact.go), whichever session table holds its session.
// A turn a retiring process still runs there counts too (team_watch_peer.go).
func (w *handoffWatch) workspaceBusy(key string) bool {
	if teamTurnRunning(key) {
		return true
	}
	busy, turns := w.peerTurns(key)
	return busy && !peerOnlyBackground(turns)
}

// interactiveSessionInWorkspace: the session key of an interactiveStates entry when it belongs to
// workspace key. A multi-workspace engine keys the map "<workspace path>:<session key>"
// (interactiveKeyForSessionKey); a single-workspace engine keys the session directly. A shared
// channel session and a per-user session "<workspace>:<user>" both belong to the workspace.
func interactiveSessionInWorkspace(stateKey, workspaceKey string) (string, bool) {
	if stateKey == workspaceKey || strings.HasPrefix(stateKey, workspaceKey+":") {
		return stateKey, true
	}
	i := strings.LastIndex(stateKey, ":"+workspaceKey)
	if i > 0 && strings.ContainsAny(stateKey[:i], `/\`) {
		session := stateKey[i+1:]
		if session == workspaceKey || strings.HasPrefix(session, workspaceKey+":") {
			return session, true
		}
	}
	return "", false
}

// workspaceEventActive: any session of workspace key received an agent event at or after since.
// Any session of the workspace counts (Issue #518's wording), so a sibling session can keep a
// stuck task alive and hold its workspace slot; per-task isolation is a separate requirement and
// not part of this fix. interactiveState.lastEventAt is bumped on every event from the agent
// (tool call/result, text stream) and when a turn starts. A turn that only holds its session lock
// without events leaves it older than the window, so the busy cap applies.
func (w *handoffWatch) workspaceEventActive(key string, since time.Time) bool {
	for _, e := range w.engines() {
		if e == nil {
			continue
		}
		e.interactiveMu.Lock()
		var states []*interactiveState
		for k, state := range e.interactiveStates {
			if _, ok := interactiveSessionInWorkspace(k, key); !ok {
				continue
			}
			states = append(states, state)
		}
		e.interactiveMu.Unlock()
		for _, state := range states {
			if at := state.lastEventAt.Load(); at != 0 && at >= since.UnixNano() {
				return true
			}
		}
	}
	return w.peerActiveSince(key, since)
}

// watchOwnerID: the platform id in a claim's owner (a bare id, "<@id>", "@id" or a Feishu
// <at user_id="id"></at>).
func watchOwnerID(owner string) string {
	o := strings.TrimSpace(owner)
	if m := watchFeishuMention.FindStringSubmatch(o); m != nil {
		return m[1]
	}
	o = strings.TrimPrefix(o, "<@")
	o = strings.TrimPrefix(o, "!")
	o = strings.TrimSuffix(o, ">")
	return strings.TrimSpace(strings.TrimPrefix(o, "@"))
}

// send posts text to channel key ("<platform>:<channel id>") on p.
// sendOwner posts text to the owner chat of h's task (handoffOwnerChat), never to the handoff
// record's copy of the chat: no owner, nothing posted (11-25 #2010).
func (w *handoffWatch) sendOwner(p Platform, h TeamHandoff, text string) error {
	owner, err := w.e.handoffOwnerChat(h)
	if err != nil {
		slog.Error("team watch: no owner chat for the task; notice not posted", "handoff", h.Title, "board", h.Board, "error", err)
		return err
	}
	if w.round != nil {
		r := w.round[owner]
		if r == nil {
			r = &watchRoundPost{p: p}
			w.round[owner] = r
		}
		r.texts = append(r.texts, text)
		r.boards = append(r.boards, h.Board)
		return nil
	}
	if err := w.send(p, owner, text); err != nil {
		return err
	}
	now := time.Now()
	recordTeamTaskInterruption(w.e.dataDir, h.Board, "watch:"+now.String(), now)
	return nil
}

func (w *handoffWatch) send(p Platform, key, text string) error {
	return w.sendCtx(w.e.ctx, p, key, text)
}

func (w *handoffWatch) sendCtx(ctx context.Context, p Platform, key, text string) error {
	rec, ok := p.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %s cannot send to a channel by id", p.Name())
	}
	rc, err := rec.ReconstructReplyCtx(key)
	if err != nil {
		return err
	}
	return p.Send(ctx, rc, text)
}

// sendNotice is send for a bridge notice (⏳ progress, 🔁 restart): marked for SystemNoticeMarker,
// so a chat with a log channel (Discord aux_channels) gets it there.
func (w *handoffWatch) sendNotice(p Platform, key, text string) error {
	rec, ok := p.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %s cannot send to a channel by id", p.Name())
	}
	rc, err := rec.ReconstructReplyCtx(key)
	if err != nil {
		return err
	}
	return p.Send(w.e.ctx, markSystemNotice(p, rc), text)
}

// watchNudgeText is the nudge at the check time; it mentions the owner when the claim named one.
func watchNudgeText(plat string, h TeamHandoff) string {
	var b strings.Builder
	if m := watchMention(plat, h.Owner); m != "" {
		b.WriteString(m + " ")
	}
	b.WriteString("到了检查时间还没交回：请交回做到哪一步，或说明卡在哪。")
	if h.Title != "" {
		b.WriteString("（" + h.Title + "）")
	}
	return b.String()
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// watchMention addresses owner (a platform user/bot id, or a ready mention) on plat.
func watchMention(plat, owner string) string {
	owner = strings.TrimSpace(owner)
	switch {
	case owner == "":
		return ""
	case strings.HasPrefix(owner, "<") || strings.HasPrefix(owner, "@"):
		return owner
	case strings.EqualFold(plat, "discord"):
		return "<@" + owner + ">"
	case strings.EqualFold(plat, "cloud_web") && isAllDigits(owner):
		return "<@" + owner + ">"
	case strings.EqualFold(plat, "feishu"), strings.EqualFold(plat, "lark"):
		return `<at user_id="` + owner + `"></at>`
	}
	return "@" + owner
}

// teamWorkspaceWatchDue: the earliest check time of the tasks in work in workspace key
// ("<platform>:<id>[:user]") that the bridge watches; zero = not watched.
// Zero while the watch is not started on e.
func (e *Engine) teamWorkspaceWatchDue(key string) time.Time {
	if e == nil || e.dataDir == "" || !e.handoffWatchOn.Load() {
		return time.Time{}
	}
	key = teamChatKey(key)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("team watch: workspace state unreadable", "workspace", key, "error", err)
		return time.Time{}
	}
	return teamWorkspaceWatchDueLocked(st, key)
}

// teamWorkspaceWatchDueLocked: the earliest check time of the tasks in work of workspace key
// (already "<platform>:<id>") in st; the caller holds teamWorkspaceStore.mu.
func teamWorkspaceWatchDueLocked(st *teamWorkspaceState, key string) time.Time {
	var due time.Time
	for _, h := range st.Handoffs[key] {
		if teamHandoffOpen(h) && !h.Due.IsZero() && (due.IsZero() || h.Due.Before(due)) {
			due = h.Due
		}
	}
	return due
}

// chatHearsStops: chat shows the board as a summary on a platform that posts chat notes, so it
// hears a real stop as one ②停了 line (team_chat_state.go chatStopOf). The watch's own steps —
// a resume, a park — stay out of it there (#1993 user 11-25「这些是什么狗屎」「也特别吵」); other
// chats have no ② and keep the watch's notices.
func (e *Engine) chatHearsStops(p Platform, chat string) bool {
	_, notes := p.(ChatNotePoster)
	return notes && e.teamBoardKindOf(chat) == teamBoardSummary
}

func (w *handoffWatch) autoResume(p Platform, key string, h TeamHandoff) {
	if IsWatchdogPaused(key) {
		slog.Info("team watch: autoResume suppressed due to atomic stop hold", "workspace", key, "chat", h.Chat)
		return
	}
	plat, _, _ := strings.Cut(key, ":")
	stopped := 0
	for _, x := range w.engines() {
		if x != nil {
			stopped += x.stopChannel(plat, key, "")
		}
	}
	sender := w.e.watchSender(h)
	text := sender.i18n.Tf(MsgWatchResume, h.Title)
	if notes := w.e.watchTaskNotes(h); notes != "" {
		text += "\n" + sender.i18n.Tf(MsgWatchResumeNotes, notes)
	}
	slog.Info("team watch: waking the workspace to continue", "workspace", key, "stopped", stopped)
	owner := h.Owner
	sp := sender.lookupReadyPlatform(plat)
	if sp == nil || owner == "" || sender.watchOwns(sp, h.Owner) || w.e.watchOwnerIsPerson(plat, h.Chat, owner) {
		sender.wakeWatchRole(key, text, h.Title)
		return
	}
	if err := newHandoffWatch(sender).send(sp, key, strings.TrimSpace(watchMention(plat, owner)+" "+text)); err != nil {
		slog.Warn("team watch: resume post failed", "workspace", key, "error", err)
		sender.wakeWatchRole(key, text, h.Title)
	}
}

// watchTaskNotes: the handoff file of the board item the watch follows ("" = unknown).
func (e *Engine) watchTaskNotes(h TeamHandoff) string {
	if e.team == nil {
		return ""
	}
	id := h.Board
	if id == 0 {
		id = watchTaskNumber(h.Title)
	}
	if id == 0 {
		return ""
	}
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.ID == id {
			return strings.TrimSpace(it.Where)
		}
	}
	return ""
}
