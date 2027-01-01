package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func writeDoneBoardFixture(tb testing.TB, dir string, count int) string {
	tb.Helper()
	var sb strings.Builder
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&sb, `{"id":%d,"what":"completed task %d with details","status":"done","who":"worker","at":"01-01 00:00","done_at":"01-01 01:00","sk":"discord:111","chat":"discord:111","depends_on":[%d]}`+"\n", i, i, max(0, i-1))
	}
	path := filepath.Join(dir, team.TaskBoardDoneFile)
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		tb.Fatal(err)
	}
	return path
}

// TestClosedBoardIDsSteadyDoesNotReallocate verifies that closedBoardIDs reuses
// cached closed-ID calculation when board-done.jsonl has not changed, and still
// reflects appended or updated done rows immediately.
func TestClosedBoardIDsSteadyDoesNotReallocate(t *testing.T) {
	dir := t.TempDir()
	donePath := writeDoneBoardFixture(t, dir, 500)

	closed := closedBoardIDs(dir)
	if len(closed) != 500 || !closed[500] {
		t.Fatalf("initial closedBoardIDs len=%d has500=%v", len(closed), closed[500])
	}

	avgBytes := measureAllocBytes(30, func() {
		got := closedBoardIDs(dir)
		if !got[500] {
			t.Fatal("missing id 500")
		}
	})
	// Rebuilding latest + closed maps for 500 items allocates > 500 KiB/call.
	if avgBytes > 4<<10 {
		t.Errorf("steady closedBoardIDs(500 done rows) allocated %d B/call (want <= 4 KiB)", avgBytes)
	}

	// Appending a new completed row must be visible immediately on the next call.
	f, err := os.OpenFile(donePath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id":501,"what":"new done","status":"done","done_at":"01-01 02:00"}` + "\n")
	_ = f.Close()

	closedAfter := closedBoardIDs(dir)
	if !closedAfter[501] {
		t.Fatalf("expected newly appended id 501 in closedBoardIDs")
	}
}

// TestReadTeamFilesSteadyAvoidsReread verifies that readTeamFiles caches unchanged
// status files, skips large non-status bridge JSON files, and still invalidates on
// file edits, additions, deletions, and staleness expiry.
func TestReadTeamFilesSteadyAvoidsReread(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	writeStatus := func(name, label string, updated time.Time) {
		t.Helper()
		raw, err := json.Marshal(teamFile{
			Project: name,
			Name:    label,
			Updated: updated,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := AtomicWriteFile(filepath.Join(dir, name+teamStatusFileExt), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 6; i++ {
		writeStatus(fmt.Sprintf("bot%d", i), fmt.Sprintf("Bot %d", i), now)
	}
	// Large bridge metadata JSON files that share the .json extension in team dir.
	bigForum := `{"posts":{"1":{"card":"` + strings.Repeat("x", 512<<10) + `"}}}`
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), []byte(bigForum), 0o600); err != nil {
		t.Fatal(err)
	}
	bigFollow := `{"1":{"reason":"` + strings.Repeat("y", 256<<10) + `"}}`
	if err := os.WriteFile(filepath.Join(dir, "goal-follow.json"), []byte(bigFollow), 0o600); err != nil {
		t.Fatal(err)
	}

	got := readTeamFiles(dir, now)
	if len(got) != 6 {
		t.Fatalf("initial readTeamFiles len=%d, want 6", len(got))
	}

	avgBytes := measureAllocBytes(20, func() {
		files := readTeamFiles(dir, now)
		if len(files) != 6 {
			t.Fatalf("steady readTeamFiles len=%d, want 6", len(files))
		}
	})
	if avgBytes > 16<<10 {
		t.Errorf("steady readTeamFiles allocated %d B/call (want <= 16 KiB)", avgBytes)
	}

	// Updating one status file must be seen on the next call.
	writeStatus("bot0", "Bot Zero Updated", now.Add(time.Second))
	got = readTeamFiles(dir, now.Add(time.Second))
	if got[0].Name != "Bot Zero Updated" {
		t.Fatalf("updated status not visible: %+v", got[0])
	}

	// Removing a status file must drop it.
	if err := os.Remove(filepath.Join(dir, "bot5"+teamStatusFileExt)); err != nil {
		t.Fatal(err)
	}
	got = readTeamFiles(dir, now.Add(time.Second))
	if len(got) != 5 {
		t.Fatalf("removed status still present: len=%d", len(got))
	}

	// Dot-prefixed project names are valid config names and must not be filtered out.
	writeStatus(".worker", "Dot Worker", now.Add(time.Second))
	got = readTeamFiles(dir, now.Add(time.Second))
	if len(got) != 6 || got[0].Project != ".worker" {
		t.Fatalf("expected dot-prefixed status file loaded, got %+v", got)
	}

	// Staleness filter must still apply dynamically as now advances.
	got = readTeamFiles(dir, now.Add(teamStaleAfter+time.Minute))
	if len(got) != 0 {
		t.Fatalf("stale status files were not filtered: len=%d", len(got))
	}
}

// TestSyncTaskForumSteadyAvoidsDoneBoardClone verifies that syncTaskForum does
// not deep-clone all of board-done.jsonl on every steady pass when unchanged,
// and still archives an item once it moves to board-done.jsonl.
func TestSyncTaskForumSteadyAvoidsDoneBoardClone(t *testing.T) {
	measureWithDoneRows := func(doneCount int) (uint64, *Engine, string) {
		dir := t.TempDir()
		p := newStubForumPlatform()
		e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
		e.team = &teamState{dir: dir, board: true, inject: true}
		t.Cleanup(func() { e.cancel() })

		writeDoneBoardFixture(t, dir, doneCount)
		var openLines strings.Builder
		for i := 2001; i <= 2010; i++ {
			fmt.Fprintf(&openLines, `{"id":%d,"what":"open task %d","status":"在做","who":"worker","at":"01-01 00:00","sk":"discord:111","chat":"discord:111"}`+"\n", i, i)
		}
		if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(openLines.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		e.syncTaskForum()
		rt := e.taskForumRT()
		rt.mu.Lock()
		st := e.taskForumLoadLocked()
		for _, ps := range st.Posts {
			ps.Linked = true
		}
		e.taskForumSaveLocked()
		rt.mu.Unlock()
		e.syncTaskForum() // warm steady cache

		avgBytes := measureAllocBytes(10, func() {
			e.syncTaskForum()
		})
		return avgBytes, e, dir
	}

	smallBytes, _, _ := measureWithDoneRows(5)
	largeBytes, e, dir := measureWithDoneRows(1000)

	// Cloning 1000 board-done items + building a 1000-entry done map adds > 2.5 MiB/pass.
	if largeBytes > smallBytes+(64<<10) {
		t.Errorf("steady syncTaskForum scaled with board-done.jsonl size: 5 rows=%d B/call, 1000 rows=%d B/call (delta=%d, want <= 64 KiB)",
			smallBytes, largeBytes, int64(largeBytes)-int64(smallBytes))
	}
	if largeBytes > 1<<20 {
		t.Errorf("steady syncTaskForum with 1000 done rows allocated %d B/call (want <= 1 MiB)", largeBytes)
	}

	// Move item 2001 from open to done and confirm syncTaskForum archives it.
	var remaining strings.Builder
	for i := 2002; i <= 2010; i++ {
		fmt.Fprintf(&remaining, `{"id":%d,"what":"open task %d","status":"在做","who":"worker","at":"01-01 00:00","sk":"discord:111","chat":"discord:111"}`+"\n", i, i)
	}
	if err := AtomicWriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(remaining.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, team.TaskBoardDoneFile), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"id":2001,"what":"open task 2001","status":"done","who":"worker","at":"01-01 00:00","done_at":"01-01 03:00","sk":"discord:111","chat":"discord:111"}` + "\n")
	_ = f.Close()

	e.syncTaskForum()
	saved := e.taskForumReadSaved()
	if ps := saved.Posts["2001"]; ps == nil || ps.Tag != TaskForumTagDone || !ps.Archived {
		t.Fatalf("expected item 2001 marked done+archived after moving to board-done.jsonl, got %+v", ps)
	}
}

// TestTeamBoardCachesConcurrentSafety exercises closedBoardIDs and readTeamFiles
// under concurrent reads and file updates to verify race safety.
func TestTeamBoardCachesConcurrentSafety(t *testing.T) {
	dir := t.TempDir()
	donePath := writeDoneBoardFixture(t, dir, 50)
	now := time.Now().Truncate(time.Second)
	raw, _ := json.Marshal(teamFile{Project: "bot0", Name: "Bot 0", Updated: now})
	if err := AtomicWriteFile(filepath.Join(dir, "bot0"+teamStatusFileExt), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				c := closedBoardIDs(dir)
				_ = c[50]
				_ = boardDoneIDSet(dir)[50]
				_ = readTeamFiles(dir, now)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 51; i <= 60; i++ {
			f, err := os.OpenFile(donePath, os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = fmt.Fprintf(f, `{"id":%d,"what":"done %d","status":"done","done_at":"01-01 02:00"}`+"\n", i, i)
				_ = f.Close()
			}
			upd, _ := json.Marshal(teamFile{Project: "bot0", Name: fmt.Sprintf("Bot %d", i), Updated: now})
			_ = AtomicWriteFile(filepath.Join(dir, "bot0"+teamStatusFileExt), upd, 0o600)
		}
	}()
	wg.Wait()
	if !closedBoardIDs(dir)[60] {
		t.Fatalf("expected id 60 visible after concurrent appends")
	}
}

// TestSyncMilestoneCardsSteadyAvoidsDoneBoardClone verifies syncMilestoneCards
// looks up only unclosed saved milestone IDs in board-done.jsonl without cloning all rows.
func TestSyncMilestoneCardsSteadyAvoidsDoneBoardClone(t *testing.T) {
	dir := t.TempDir()
	e := NewEngine("lead", &stubAgent{}, nil, "", LangEnglish)
	e.team = &teamState{dir: dir, board: true, inject: true}
	t.Cleanup(func() { e.cancel() })

	writeDoneBoardFixture(t, dir, 500)
	// Save an unclosed milestone state whose ID (999) is not in open items, triggering done lookup.
	raw, _ := json.Marshal(map[int]milestoneCardState{
		999: {Chat: "discord:111", Message: "m1", Closed: false},
	})
	if err := os.WriteFile(milestoneStatePath(dir), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	syncMilestoneCards(e, nil, now)

	avgBytes := measureAllocBytes(20, func() {
		syncMilestoneCards(e, nil, now)
	})
	if avgBytes > 32<<10 {
		t.Errorf("steady syncMilestoneCards with 500 done rows allocated %d B/call (want <= 32 KiB)", avgBytes)
	}
}

func BenchmarkClosedBoardIDsSteady(b *testing.B) {
	dir := b.TempDir()
	writeDoneBoardFixture(b, dir, 1000)
	_ = closedBoardIDs(dir)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got := closedBoardIDs(dir)
		if !got[1000] {
			b.Fatal("missing id 1000")
		}
	}
}

func BenchmarkSyncTaskForumWithDoneBoardSteady(b *testing.B) {
	dir := b.TempDir()
	p := newStubForumPlatform()
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.team = &teamState{dir: dir, board: true, inject: true}
	b.Cleanup(func() { e.cancel() })

	writeDoneBoardFixture(b, dir, 1000)
	var openLines strings.Builder
	for i := 1001; i <= 1020; i++ {
		fmt.Fprintf(&openLines, `{"id":%d,"what":"open task %d [tag] (info)","status":"在做","who":"worker","at":"01-01 00:00","sk":"discord:111","chat":"discord:111"}`+"\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(openLines.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	e.syncTaskForum()
	rt := e.taskForumRT()
	rt.mu.Lock()
	st := e.taskForumLoadLocked()
	for _, ps := range st.Posts {
		ps.Linked = true
	}
	e.taskForumSaveLocked()
	rt.mu.Unlock()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		e.syncTaskForum()
	}
}

func BenchmarkSyncMilestoneCardsSteady(b *testing.B) {
	dir := b.TempDir()
	e := NewEngine("lead", &stubAgent{}, nil, "", LangEnglish)
	e.team = &teamState{dir: dir, board: true, inject: true}
	b.Cleanup(func() { e.cancel() })

	writeDoneBoardFixture(b, dir, 1000)
	raw, _ := json.Marshal(map[int]milestoneCardState{
		9999: {Chat: "discord:111", Message: "m1", Closed: false},
	})
	if err := os.WriteFile(milestoneStatePath(dir), raw, 0o600); err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	syncMilestoneCards(e, nil, now)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		syncMilestoneCards(e, nil, now)
	}
}

func BenchmarkReadTeamFilesSteady(b *testing.B) {
	dir := b.TempDir()
	now := time.Now().Truncate(time.Second)
	for i := 0; i < 6; i++ {
		raw, _ := json.Marshal(teamFile{Project: fmt.Sprintf("bot%d", i), Name: fmt.Sprintf("Bot %d", i), Updated: now})
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("bot%d", i)+teamStatusFileExt), raw, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), []byte(`{"posts":{"1":{"card":"`+strings.Repeat("x", 1<<20)+`"}}}`), 0o600); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "goal-follow.json"), []byte(`{"1":{"reason":"`+strings.Repeat("y", 512<<10)+`"}}`), 0o600); err != nil {
		b.Fatal(err)
	}
	_ = readTeamFiles(dir, now)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(readTeamFiles(dir, now)) != 6 {
			b.Fatal("unexpected status count")
		}
	}
}

func BenchmarkTaskIndexLabelSteady(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = taskIndexLabel("task status [tag] (v1) @worker_1 *active*", 80)
	}
}

func TestReadTeamFilesStatusNamedLikeMetadata(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	raw, err := json.Marshal(teamFile{Project: "goal-follow", Updated: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(filepath.Join(dir, "goal-follow.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if got := readTeamFiles(dir, now); len(got) != 1 {
		t.Fatalf("status hidden by filename: %v", got)
	}
}

func TestBoardDepsClosedOutsideOpen(t *testing.T) {
	closed := map[int]bool{1: true, 2: true}
	open := map[int]bool{2: true}
	if !boardDepsClosedOutsideOpen([]int{0, 1}, closed, open) || boardDepsClosedOutsideOpen([]int{2}, closed, open) || !closed[2] {
		t.Fatal("zero sentinel or reopened dependency changed readiness")
	}
}
