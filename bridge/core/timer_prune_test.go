package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func writeTimerJobsFile(t *testing.T, dir string, jobs []*TimerJob) (string, []byte) {
	t.Helper()
	timersDir := filepath.Join(dir, "timers")
	if err := os.MkdirAll(timersDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(timersDir, "jobs.json")
	data, err := json.MarshalIndent(jobs, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, data
}

func TestTimerStore_MarkFiredKeepsPromptAndDoesNotMutateOldPointer(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	timeout := 15
	at := time.Now().Add(time.Hour)
	job := &TimerJob{
		ID:          "strip-1",
		Project:     "test",
		SessionKey:  "discord:chat1",
		ScheduledAt: at,
		CreatedAt:   time.Now(),
		Prompt:      "very long prompt payload",
		Description: "short desc",
		ReportID:    "rep-1",
		TimeoutMins: &timeout,
		TaskReview:  &taskReviewRef{Board: 7, ReturnedAt: at},
	}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	prior := store.Get(job.ID)
	store.MarkFired(job.ID, nil)

	// The pre-MarkFired pointer must stay intact for in-flight readers (timed-out runs, noticeMissed).
	if prior.Prompt != "very long prompt payload" || prior.Fired {
		t.Fatalf("MarkFired mutated prior pointer in place: %+v", prior)
	}

	got := store.Get(job.ID)
	if got == nil || !got.Fired || got.FiredAt.IsZero() {
		t.Fatalf("expected fired job, got %+v", got)
	}
	if got.Prompt != "very long prompt payload" {
		t.Fatalf("expected fresh fired Prompt preserved within 1h, got %q", got.Prompt)
	}
	if got.ID != "strip-1" || got.ReportID != "rep-1" || got.Description != "short desc" ||
		got.TimeoutMins == nil || *got.TimeoutMins != 15 || got.TaskReview == nil || got.TaskReview.Board != 7 {
		t.Fatalf("post-fire metadata lost: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "timers", "jobs.json"+timerPruneBackupSuffix)); !os.IsNotExist(err) {
		t.Fatalf("MarkFired should not trigger backup/prune, stat err=%v", err)
	}

	reloaded, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if disk := reloaded.Get(job.ID); disk == nil || disk.Prompt != "very long prompt payload" || !disk.Fired {
		t.Fatalf("reloaded fresh fired job should keep Prompt within 1h: %+v", disk)
	}
}

func TestTimerStore_LoadStripsFiredPromptsAndBacksUpOnce(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	jobs := []*TimerJob{
		{
			ID:          "fired-fresh",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(-10 * time.Minute),
			CreatedAt:   now.Add(-20 * time.Minute),
			Prompt:      "fresh prompt stays",
			Description: "fresh fired",
			Fired:       true,
			FiredAt:     now.Add(-10 * time.Minute),
		},
		{
			ID:          "fired-recent",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(-2 * time.Hour),
			CreatedAt:   now.Add(-3 * time.Hour),
			Prompt:      "large fired prompt",
			Description: "recent fired",
			Fired:       true,
			FiredAt:     now.Add(-2 * time.Hour),
		},
		{
			ID:          "fired-zero-at",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(-time.Minute),
			CreatedAt:   now.Add(-2 * time.Minute),
			Prompt:      "zero fired_at prompt",
			Description: "zero fired_at",
			Fired:       true,
		},
		{
			ID:          "fired-expired",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(-8 * 24 * time.Hour),
			CreatedAt:   now.Add(-8 * 24 * time.Hour),
			Prompt:      "expired prompt",
			Fired:       true,
			FiredAt:     now.Add(-8 * 24 * time.Hour),
		},
		{
			ID:          "pending-keep",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(time.Hour),
			CreatedAt:   now,
			Prompt:      "pending prompt must stay",
			Description: "pending",
		},
	}
	path, origBytes := writeTimerJobsFile(t, dir, jobs)

	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	bakPath := path + timerPruneBackupSuffix
	bakBytes, err := os.ReadFile(bakPath)
	if err != nil {
		t.Fatalf("expected one-time backup %s: %v", bakPath, err)
	}
	if !bytes.Equal(bakBytes, origBytes) {
		t.Fatalf("backup content mismatch")
	}

	if store.Get("fired-expired") != nil {
		t.Fatal("expired fired job should be pruned on load")
	}
	fresh := store.Get("fired-fresh")
	if fresh == nil || fresh.Prompt != "fresh prompt stays" {
		t.Fatalf("fired job within 1h should keep Prompt: %+v", fresh)
	}
	recent := store.Get("fired-recent")
	if recent == nil || recent.Prompt != "" || recent.Description != "recent fired" {
		t.Fatalf("fired job past 1h should keep receipt without Prompt: %+v", recent)
	}
	zeroAt := store.Get("fired-zero-at")
	if zeroAt == nil || zeroAt.Prompt != "" || zeroAt.Description != "zero fired_at" {
		t.Fatalf("fired job with zero FiredAt should strip Prompt: %+v", zeroAt)
	}
	pending := store.Get("pending-keep")
	if pending == nil || pending.Fired || pending.Prompt != "pending prompt must stay" {
		t.Fatalf("pending job must stay intact: %+v", pending)
	}

	// Second load with nothing left past 1h to clean must not rewrite jobs.json or touch backup.
	beforeBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	past := now.Add(-time.Minute)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTimerStore(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("no-op load rewrote %s (mtime %v != %v)", path, info.ModTime(), past)
	}
	afterBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("no-op load changed jobs.json bytes")
	}
}

func TestTimerStore_BackupFailureSkipsPrune(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	jobs := []*TimerJob{
		{
			ID:          "expired",
			Project:     "p",
			SessionKey:  "discord:c1",
			ScheduledAt: now.Add(-8 * 24 * time.Hour),
			CreatedAt:   now.Add(-8 * 24 * time.Hour),
			Prompt:      "keep on backup failure",
			Fired:       true,
			FiredAt:     now.Add(-8 * 24 * time.Hour),
		},
	}
	path, origBytes := writeTimerJobsFile(t, dir, jobs)
	// Block backup file creation by placing a directory at the backup path.
	if err := os.Mkdir(path+timerPruneBackupSuffix, 0o755); err != nil {
		t.Fatal(err)
	}

	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := store.Get("expired")
	if got == nil || got.Prompt != "keep on backup failure" {
		t.Fatalf("prune ran despite backup failure: %+v", got)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, origBytes) {
		t.Fatal("jobs.json was rewritten despite backup failure")
	}
}

func TestTimerScheduler_PruneTaskReviewByStageAndBoard(t *testing.T) {
	now := time.Now()
	old := now.Add(-8 * 24 * time.Hour)
	recent := now.Add(-2 * 24 * time.Hour)
	retOpen := old.Add(-time.Hour)
	retPaused := old.Add(-2 * time.Hour)
	retReworkOld := old.Add(-3 * time.Hour)
	retReworkNew := now.Add(-time.Hour)
	retClosed := old.Add(-4 * time.Hour)

	dataDir := t.TempDir()
	jobs := []*TimerJob{
		{
			ID: "rev-open", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Board: 10, ReturnedAt: retOpen, Stage: "returned"},
		},
		{
			// Paused item with the same ReturnedAt: taskReviewPending returns false, but pruning must keep it.
			ID: "rev-paused", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Board: 11, ReturnedAt: retPaused, Stage: "returned"},
		},
		{
			ID: "rev-reworked", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Board: 12, ReturnedAt: retReworkOld, Stage: "returned"},
		},
		{
			ID: "rev-closed", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Board: 13, ReturnedAt: retClosed, Stage: "overdue"},
		},
		{
			ID: "rev-roundup-old", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Stage: "roundup", Hour: old.Truncate(time.Hour)},
		},
		{
			ID: "rev-recent", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: recent, CreatedAt: recent, Fired: true, FiredAt: recent,
			TaskReview: &taskReviewRef{Board: 13, ReturnedAt: retClosed, Stage: "returned"},
		},
	}
	writeTimerJobsFile(t, dataDir, jobs)

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	// NewTimerStore.load() already pruned expired roundup without touching non-roundup TaskReview receipts.
	if store.Get("rev-roundup-old") != nil {
		t.Fatal("expired roundup should be pruned on load")
	}
	if store.Get("rev-closed") == nil {
		t.Fatal("non-roundup TaskReview must wait for board-aware prune")
	}

	lead := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	t.Cleanup(lead.cancel)
	lead.SetTeam(t.TempDir(), "lead", true)
	writeReviewBoard(t, lead,
		teamTaskBoardItem{ID: 10, What: "open", Chat: "room:chat", ReturnedAt: retOpen},
		teamTaskBoardItem{ID: 11, What: "paused", Chat: "room:chat", Paused: "11-01 10:00", ReturnedAt: retPaused},
		teamTaskBoardItem{ID: 12, What: "reworked", Chat: "room:chat", ReturnedAt: retReworkNew},
	)

	sched := NewTimerScheduler(store)
	sched.RegisterEngine("lead", lead)
	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}
	sched.Stop()

	for _, id := range []string{"rev-open", "rev-paused", "rev-recent"} {
		if store.Get(id) == nil {
			t.Fatalf("expected %s to remain", id)
		}
	}
	for _, id := range []string{"rev-reworked", "rev-closed", "rev-roundup-old"} {
		if store.Get(id) != nil {
			t.Fatalf("expected %s to be pruned", id)
		}
	}

	// Verify startup prune persisted to disk.
	reloaded, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.List()) != 3 {
		t.Fatalf("expected 3 remaining jobs on disk, got %d", len(reloaded.List()))
	}

	// If board.jsonl is unreadable, non-roundup review receipts must be kept.
	boardPath := filepath.Join(lead.team.dir, team.TaskBoardFile)
	if err := os.Chmod(boardPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(boardPath, 0o600) })
	// Only test unreadable behavior if OS enforces chmod 0000 (non-root).
	if f, openErr := os.Open(boardPath); openErr != nil {
		if err := store.Add(&TimerJob{
			ID: "rev-unreadable-board", Project: "lead", SessionKey: "room:chat",
			ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old,
			TaskReview: &taskReviewRef{Board: 99, ReturnedAt: retClosed, Stage: "returned"},
		}); err != nil {
			t.Fatal(err)
		}
		sched2 := NewTimerScheduler(store)
		sched2.RegisterEngine("lead", lead)
		if err := sched2.Start(); err != nil {
			t.Fatal(err)
		}
		sched2.Stop()
		if store.Get("rev-unreadable-board") == nil {
			t.Fatal("non-roundup review receipt pruned when board.jsonl was unreadable")
		}
	} else {
		f.Close()
	}
}

func TestTimerScheduler_PeriodicPruneAndConcurrentRace(t *testing.T) {
	dir := t.TempDir()
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := store.Add(&TimerJob{
		ID: "pending-future", Project: "test", SessionKey: "discord:c1",
		ScheduledAt: now.Add(time.Hour), CreatedAt: now, Prompt: "keep me",
	}); err != nil {
		t.Fatal(err)
	}

	sched := NewTimerScheduler(store)
	sched.pruneInterval = 15 * time.Millisecond
	sched.RegisterEngine("test", &Engine{name: "test"})
	if err := sched.Start(); err != nil {
		t.Fatal(err)
	}

	// Add an already-expired fired job after Start; periodic prune should remove it.
	old := now.Add(-8 * 24 * time.Hour)
	if err := store.Add(&TimerJob{
		ID: "tick-prune", Project: "test", SessionKey: "discord:c1",
		ScheduledAt: old, CreatedAt: old, Fired: true, FiredAt: old, Prompt: "old",
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for store.Get("tick-prune") != nil {
		if time.Now().After(deadline) {
			sched.Stop()
			t.Fatal("periodic prune loop did not prune expired job")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Exercise concurrent AddJob, MarkFired, and Prune under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				id := fmt.Sprintf("race-%d-%d", worker, i)
				_ = sched.AddJob(&TimerJob{
					ID: id, Project: "test", SessionKey: "discord:c1",
					ScheduledAt: time.Now().Add(time.Hour), CreatedAt: time.Now(), Prompt: "payload",
				})
				store.MarkFired(id, nil)
				store.Prune(time.Now().Add(8*24*time.Hour), nil)
			}
		}(g)
	}
	wg.Wait()
	sched.Stop()

	if p := store.Get("pending-future"); p == nil || p.Fired || p.Prompt != "keep me" {
		t.Fatalf("pending job altered by periodic/concurrent prune: %+v", p)
	}
}

func TestTurnSpendWatch_FiredQueuedTimerWithoutDescription(t *testing.T) {
	SetTurnSpendCap(nil, UsagePricesWithDefaults(nil), TurnSpendCaps{Cron: 1, Timer: 5, Workspace: 20})
	t.Cleanup(func() { turnSpendCfg.Store(nil) })

	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := &TimerJob{
		ID:          "queued-no-desc",
		Project:     "p",
		SessionKey:  "discord:c1",
		ScheduledAt: time.Now(),
		CreatedAt:   time.Now(),
		Prompt:      "restart recording",
	}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	store.MarkFired(job.ID, nil)
	store.Prune(time.Now().Add(2*time.Hour), nil)
	if got := store.Get(job.ID); got == nil || got.Prompt != "" {
		t.Fatalf("expected stripped Prompt after 1h prune, got %+v", got)
	}

	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("p", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	e.SetTimerScheduler(NewTimerScheduler(store))

	const key = "discord:c1"
	state := &interactiveState{turnDesc: "⏰ restart recording"}
	w := e.newTurnSpendWatch(state, nil, key, TurnTriggerTimer, job.ID, "", key)
	if w == nil {
		t.Fatal("expected turnSpendWatch, got nil")
	}
	if w.name != "restart recording" {
		t.Fatalf("w.name = %q, want %q", w.name, "restart recording")
	}
}

func TestReadTeamTaskBoard_ScanErrorKeepsEarlierRows(t *testing.T) {
	dir := t.TempDir()
	row, err := json.Marshal(teamTaskBoardItem{ID: 1, What: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	oversized := bytes.Repeat([]byte("x"), backfillMaxTotalRune*4+1)
	data := append(append(row, '\n'), oversized...)
	if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if items := readTeamTaskBoard(dir); len(items) != 1 || items[0].ID != 1 {
		t.Fatalf("rows before the scan error = %+v, want item 1", items)
	}
	if _, err := readTeamTaskBoardStrict(dir); err == nil {
		t.Fatal("strict read must report the scan error")
	}
}
