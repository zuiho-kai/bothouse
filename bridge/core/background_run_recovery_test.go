package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const deadTestPID = "999999"

func writeRunArtifact(t *testing.T, dir, name, content string, mtime time.Time) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecoverBackgroundRuns_KilledMidDialBridge(t *testing.T) {
	dataDir := t.TempDir()
	e := NewEngine("projA", &stubAgent{}, nil, "", LangEnglish)
	e.SetDataDir(dataDir)

	runDir := filepath.Join(e.backgroundRunsDir(), "1201-220000-cmd-100")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRunArtifact(t, runDir, "session", "discord:ws1\n", time.Time{})
	writeRunArtifact(t, runDir, "project", "projA\n", time.Time{})
	writeRunArtifact(t, runDir, "handoff", "handoff-1\n", time.Time{})
	writeRunArtifact(t, runDir, "pid", deadTestPID+"\n", time.Time{})
	writeRunArtifact(t, runDir, "exit", "143\n", time.Time{})
	writeRunArtifact(t, runDir, "log", "line1\n[bgrun] 监督进程收到 SIGTERM，补写退出码 143\n", time.Time{})
	writeRunArtifact(t, runDir, "wake", "bothouse is not answering on /tmp/api.sock (restarting?); waiting up to 30s for it\n", time.Time{})

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine("projA", e)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	jobs := store.ListBySessionKey("discord:ws1")
	if len(jobs) != 1 {
		t.Fatalf("expected 1 recovered timer job, got %d", len(jobs))
	}
	job := jobs[0]
	if job.Project != "projA" || !job.InjectIfBusy || !job.Forward || job.TaskHandoff != "handoff-1" {
		t.Fatalf("unexpected job fields: %+v", job)
	}
	if !strings.Contains(job.Prompt, "退出码 143") || !strings.Contains(job.Prompt, "line1") {
		t.Fatalf("prompt missing exit code or log tail: %s", job.Prompt)
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "wake-sent")); err != nil || strings.TrimSpace(string(raw)) != job.ID {
		t.Fatalf("wake-sent = %q, err = %v", raw, err)
	}

	// Simulate crash after AddJob persisted the timer but before wake-sent was written.
	if err := os.Remove(filepath.Join(runDir, "wake-sent")); err != nil {
		t.Fatal(err)
	}
	store2, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ts2 := NewTimerScheduler(store2)
	ts2.RegisterEngine("projA", e)
	if err := ts2.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts2.Stop)
	if got := len(store2.ListBySessionKey("discord:ws1")); got != 1 {
		t.Fatalf("duplicate recovery after crash before wake-sent: %d jobs", got)
	}
	if raw, err := os.ReadFile(filepath.Join(runDir, "wake-sent")); err != nil || strings.TrimSpace(string(raw)) != job.ID {
		t.Fatalf("wake-sent not backfilled: %q, err = %v", raw, err)
	}
}

func TestRecoverBackgroundRuns_KilledWithoutExitAndBatchedSibling(t *testing.T) {
	dataDir := t.TempDir()
	e := NewEngine("projA", &stubAgent{}, nil, "", LangEnglish)
	e.SetDataDir(dataDir)

	now := time.Now()
	heldDir := filepath.Join(e.backgroundRunsDir(), "1201-220001-first-101")
	killedDir := filepath.Join(e.backgroundRunsDir(), "1201-220002-second-102")
	for _, d := range []string{heldDir, killedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRunArtifact(t, d, "session", "discord:ws2\n", time.Time{})
		writeRunArtifact(t, d, "project", "projA\n", time.Time{})
		writeRunArtifact(t, d, "pid", deadTestPID+"\n", time.Time{})
	}
	writeRunArtifact(t, heldDir, "exit", "0\n", now.Add(-10*time.Second))
	writeRunArtifact(t, heldDir, "log", "first done\n", now.Add(-10*time.Second))
	writeRunArtifact(t, heldDir, "wake", "攒着：同会话还有后台命令在跑，最后一条结束时一起叫醒\n", now.Add(-10*time.Second))
	writeRunArtifact(t, heldDir, "wake-held", "0\n", now.Add(-10*time.Second))

	writeRunArtifact(t, killedDir, "log", "second output\n", now)

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine("projA", e)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	if raw, err := os.ReadFile(filepath.Join(killedDir, "exit")); err != nil || strings.TrimSpace(string(raw)) != "137" {
		t.Fatalf("killed run exit = %q, err = %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(heldDir, "wake-held")); !os.IsNotExist(err) {
		t.Fatalf("wake-held should be removed, err = %v", err)
	}
	jobs := store.ListBySessionKey("discord:ws2")
	if len(jobs) != 1 {
		t.Fatalf("expected 1 batched timer job, got %d", len(jobs))
	}
	if !strings.Contains(jobs[0].Prompt, "退出码 137") || !strings.Contains(jobs[0].Prompt, "先结束的：运行号 1201-220001-first-101") {
		t.Fatalf("batched prompt missing killed/held info: %s", jobs[0].Prompt)
	}
	for _, d := range []string{heldDir, killedDir} {
		if _, err := os.Stat(filepath.Join(d, "wake-sent")); err != nil {
			t.Fatalf("missing wake-sent in %s: %v", d, err)
		}
	}
}

func TestRecoverBackgroundRuns_SkipsLiveStaleAndAlreadyWoken(t *testing.T) {
	dataDir := t.TempDir()
	e := NewEngine("projA", &stubAgent{}, nil, "", LangEnglish)
	e.SetDataDir(dataDir)

	now := time.Now()
	liveDir := filepath.Join(e.backgroundRunsDir(), "live")
	staleDir := filepath.Join(e.backgroundRunsDir(), "stale")
	legacyDoneDir := filepath.Join(e.backgroundRunsDir(), "legacy-done")
	stallOnlyDir := filepath.Join(e.backgroundRunsDir(), "stall-only")
	removedProjDir := filepath.Join(e.backgroundRunsDir(), "removed-proj")
	for _, d := range []string{liveDir, staleDir, legacyDoneDir, stallOnlyDir, removedProjDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRunArtifact(t, d, "project", "projA\n", time.Time{})
	}

	writeRunArtifact(t, liveDir, "session", "discord:live\n", now)
	writeRunArtifact(t, liveDir, "pid", itoa(os.Getpid())+"\n", now)
	writeRunArtifact(t, liveDir, "log", "running\n", now)

	old := now.Add(-(turnResumeMaxAge + time.Minute))
	writeRunArtifact(t, staleDir, "session", "discord:stale\n", old)
	writeRunArtifact(t, staleDir, "pid", deadTestPID+"\n", old)
	writeRunArtifact(t, staleDir, "exit", "143\n", old)
	writeRunArtifact(t, staleDir, "log", "old\n", old)

	writeRunArtifact(t, legacyDoneDir, "session", "discord:done\n", now)
	writeRunArtifact(t, legacyDoneDir, "pid", deadTestPID+"\n", now)
	writeRunArtifact(t, legacyDoneDir, "exit", "0\n", now)
	writeRunArtifact(t, legacyDoneDir, "log", "ok\n", now)
	writeRunArtifact(t, legacyDoneDir, "wake", "Timer created: 11111111\nPrompt: 后台命令结束：运行号 legacy-done\n叫醒成功（第 1 次）\n", now)

	// Stall alert embedding "后台命令结束：" inside its log snippet must not look like completion.
	writeRunArtifact(t, stallOnlyDir, "session", "discord:stall\n", now)
	writeRunArtifact(t, stallOnlyDir, "pid", deadTestPID+"\n", now)
	writeRunArtifact(t, stallOnlyDir, "exit", "143\n", now)
	writeRunArtifact(t, stallOnlyDir, "log", "stalled then killed\n", now)
	writeRunArtifact(t, stallOnlyDir, "wake", "Timer created: 22222222\nPrompt: 后台命令还在跑，但几乎不出结果了\n后台命令结束：嵌入日志文本\n叫醒成功（第 1 次）\n", now)

	// Explicit missing/removed project must never misroute to projA.
	writeRunArtifact(t, removedProjDir, "project", "removedProj\n", now)
	writeRunArtifact(t, removedProjDir, "session", "discord:removed\n", now)
	writeRunArtifact(t, removedProjDir, "pid", deadTestPID+"\n", now)
	writeRunArtifact(t, removedProjDir, "exit", "143\n", now)
	writeRunArtifact(t, removedProjDir, "log", "removed\n", now)

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine("projA", e)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	if got := len(store.ListBySessionKey("discord:live")); got != 0 {
		t.Fatalf("live run should not recover: %d", got)
	}
	if got := len(store.ListBySessionKey("discord:stale")); got != 0 {
		t.Fatalf("stale run should not recover: %d", got)
	}
	if got := len(store.ListBySessionKey("discord:done")); got != 0 {
		t.Fatalf("legacy woken run should not recover: %d", got)
	}
	if got := len(store.ListBySessionKey("discord:removed")); got != 0 {
		t.Fatalf("removed project run should not misroute: %d", got)
	}
	if got := len(store.ListBySessionKey("discord:stall")); got != 1 {
		t.Fatalf("stall-only killed run should recover: got %d", got)
	}
}

func TestRecoverBackgroundRuns_ResolvesEngineWithoutProjectFile(t *testing.T) {
	dataDir := t.TempDir()
	eA := NewEngine("projA", &stubAgent{}, nil, "", LangEnglish)
	eA.SetDataDir(dataDir)
	eB := NewEngine("projB", &stubAgent{}, nil, "", LangEnglish)
	eB.SetDataDir(dataDir)
	eB.sessions.GetOrCreateActive("discord:chatB")

	runDir := filepath.Join(eB.backgroundRunsDir(), "no-proj-file")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRunArtifact(t, runDir, "session", "discord:chatB\n", time.Time{})
	writeRunArtifact(t, runDir, "pid", deadTestPID+"\n", time.Time{})
	writeRunArtifact(t, runDir, "exit", "143\n", time.Time{})
	writeRunArtifact(t, runDir, "log", "output\n", time.Time{})

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine("projA", eA)
	ts.RegisterEngine("projB", eB)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	jobs := store.ListBySessionKey("discord:chatB")
	if len(jobs) != 1 || jobs[0].Project != "projB" {
		t.Fatalf("expected job assigned to projB, got %+v", jobs)
	}
}

func TestRecoverBackgroundRuns_TaskHandoffPreventsWrongTaskDelivery(t *testing.T) {
	e, ag, p := exitFixture(t, nil)
	data, _ := roleEnvFixture(t, e)
	e.SetTeam(data, "lead", true)
	e.markPlatformReady(p)

	// Task 1 started in ws1, started bgrun (handoff1), and moved/closed; Task 2 now owns ws1.
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "task1", 101); err != nil {
		t.Fatal(err)
	}
	handoff1 := e.workspaceHandoffID("discord:ws1")
	if freed, err := e.ParkTeamWorkspaceWhy("discord:ws1", "", time.Time{}, "done", false); err != nil || !freed {
		t.Fatalf("park = %v, %v", freed, err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "task2", 102); err != nil {
		t.Fatal(err)
	}

	runDir := filepath.Join(e.backgroundRunsDir(), "1201-220005-old-task-105")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRunArtifact(t, runDir, "session", "discord:ws1\n", time.Time{})
	writeRunArtifact(t, runDir, "project", e.name+"\n", time.Time{})
	writeRunArtifact(t, runDir, "handoff", handoff1+"\n", time.Time{})
	writeRunArtifact(t, runDir, "pid", deadTestPID+"\n", time.Time{})
	writeRunArtifact(t, runDir, "exit", "143\n", time.Time{})
	writeRunArtifact(t, runDir, "log", "task1 output\n", time.Time{})

	store, err := NewTimerStore(data)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	ts.RegisterEngine(e.name, e)
	e.SetTimerScheduler(ts)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	// deliverToTask holds/drops task1's wake instead of injecting it into task2's active workspace.
	time.Sleep(150 * time.Millisecond)
	select {
	case prompt := <-ag.session.prompts:
		t.Fatalf("task1 recovered wake leaked into task2 workspace: %s", prompt)
	default:
	}
	jobs := store.ListBySessionKey("discord:ws1")
	if len(jobs) != 1 || jobs[0].TaskHandoff != handoff1 {
		t.Fatalf("expected job bound to %q, got %+v", handoff1, jobs)
	}
}

func TestRecoverBackgroundRuns_MigratedTaskDedupAndIsolatedLiveSibling(t *testing.T) {
	dataDir := t.TempDir()
	e := NewEngine("projA", &stubAgent{}, nil, "", LangEnglish)
	e.SetDataDir(dataDir)

	now := time.Now()
	// Run 1: already recovered into store and migrated by deliverToTask to discord:ws2,
	// before wake-sent was written on disk.
	migratedDir := filepath.Join(e.backgroundRunsDir(), "1201-220010-migrated-110")
	// Run 2: wake-held for handoff-1 in discord:ws1 while handoff-2 has a live run in discord:ws1.
	heldOldDir := filepath.Join(e.backgroundRunsDir(), "1201-220011-held-old-111")
	liveNewDir := filepath.Join(e.backgroundRunsDir(), "1201-220012-live-new-112")
	for _, d := range []string{migratedDir, heldOldDir, liveNewDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeRunArtifact(t, d, "project", "projA\n", now)
	}

	writeRunArtifact(t, migratedDir, "session", "discord:ws1\n", now)
	writeRunArtifact(t, migratedDir, "handoff", "handoff-migrated\n", now)
	writeRunArtifact(t, migratedDir, "pid", deadTestPID+"\n", now)
	writeRunArtifact(t, migratedDir, "exit", "143\n", now)
	writeRunArtifact(t, migratedDir, "log", "migrated\n", now)

	writeRunArtifact(t, heldOldDir, "session", "discord:ws1\n", now)
	writeRunArtifact(t, heldOldDir, "handoff", "handoff-1\n", now)
	writeRunArtifact(t, heldOldDir, "pid", deadTestPID+"\n", now)
	writeRunArtifact(t, heldOldDir, "exit", "0\n", now)
	writeRunArtifact(t, heldOldDir, "log", "held old\n", now)
	writeRunArtifact(t, heldOldDir, "wake", "攒着：同会话还有后台命令在跑，最后一条结束时一起叫醒\n", now)
	writeRunArtifact(t, heldOldDir, "wake-held", "0\n", now)

	writeRunArtifact(t, liveNewDir, "session", "discord:ws1\n", now)
	writeRunArtifact(t, liveNewDir, "handoff", "handoff-2\n", now)
	writeRunArtifact(t, liveNewDir, "pid", itoa(os.Getpid())+"\n", now)
	writeRunArtifact(t, liveNewDir, "log", "live new\n", now)

	store, err := NewTimerStore(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(&TimerJob{
		ID:          "migrated1",
		Project:     "projA",
		SessionKey:  "discord:ws2",
		ScheduledAt: now,
		Description: "bgrun 结束：1201-220010-migrated-110 exit=143",
		Prompt:      "already migrated",
		TaskHandoff: "handoff-migrated",
		CreatedAt:   now,
	}); err != nil {
		t.Fatal(err)
	}

	ts := NewTimerScheduler(store)
	ts.RegisterEngine("projA", e)
	if err := ts.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Stop)

	projJobs := store.ListByProject("projA")
	if len(projJobs) != 2 {
		t.Fatalf("expected exactly 2 jobs (migrated1 + heldOld), got %d: %+v", len(projJobs), projJobs)
	}
	if raw, err := os.ReadFile(filepath.Join(migratedDir, "wake-sent")); err != nil || strings.TrimSpace(string(raw)) != "migrated1" {
		t.Fatalf("migrated wake-sent = %q, err = %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(heldOldDir, "wake-sent")); err != nil {
		t.Fatalf("held run of handoff-1 blocked by live run of handoff-2: %v", err)
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func TestTailFileLines_CapsLongLinesAndTotal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "log")
	long := strings.Repeat("字", 80000)
	if err := os.WriteFile(p, []byte("first\n"+long+"\nlast\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := tailFileLines(p, 15)
	if n := len([]rune(got)); n > 3500 {
		t.Fatalf("tail too long: %d", n)
	}
	if !strings.Contains(got, "（本行共 ") || !strings.HasSuffix(got, "last\n") {
		t.Fatalf("unexpected tail: %q", got)
	}
	var lines []string
	for i := 0; i < 15; i++ {
		lines = append(lines, strings.Repeat("x", 290))
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := tailFileLines(p, 15); !strings.HasPrefix(got, "（前面略）\n") {
		t.Fatalf("want omitted marker: %q", got[:40])
	}
	if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := tailFileLines(p, 15); got != "a\nb\n" {
		t.Fatalf("short log changed: %q", got)
	}
}
