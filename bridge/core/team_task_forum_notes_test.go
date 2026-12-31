package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core/team"
)

// measureAllocBytes returns the average heap bytes allocated per call to fn
// after one warm-up call.
func measureAllocBytes(runs int, fn func()) uint64 {
	fn()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range runs {
		fn()
	}
	runtime.ReadMemStats(&after)
	if after.TotalAlloc <= before.TotalAlloc {
		return 0
	}
	return (after.TotalAlloc - before.TotalAlloc) / uint64(runs)
}

// TestTaskForumCardAvoidsRepeatedFullFileAlloc reproduces the high transient
// allocation bug where repeated taskForumCard calls re-read unchanged large
// files (or continuously appending log files) in full via os.ReadFile + string.
func TestTaskForumCardAvoidsRepeatedFullFileAlloc(t *testing.T) {
	dir := t.TempDir()

	// 1. Unchanged 2 MiB non-markdown file referenced by item.Where.
	staticLog := filepath.Join(dir, "static.log")
	if err := os.WriteFile(staticLog, bytes.Repeat([]byte("2026-01-01 INFO steady log line\n"), 65536), 0o600); err != nil {
		t.Fatal(err)
	}
	staticItem := teamTaskBoardItem{
		ID:     101,
		What:   "static task",
		Where:  staticLog,
		Status: "在做",
		Who:    "bot",
		Chat:   "discord:111",
	}
	_ = taskForumCard(staticItem, TaskForumTagRunning, "在做", 1900)
	readBefore := taskForumNotesReadBytes.Load()
	avgStatic := measureAllocBytes(20, func() {
		_ = taskForumCard(staticItem, TaskForumTagRunning, "在做", 1900)
	})
	if gotRead := taskForumNotesReadBytes.Load() - readBefore; gotRead != 0 {
		t.Errorf("unchanged 2 MiB Where file re-read %d bytes across steady calls (want 0)", gotRead)
	}
	if avgStatic > 64<<10 {
		t.Errorf("unchanged 2 MiB Where file allocated %d B/call (want <= 64 KiB)", avgStatic)
	}

	// 2. Continuously appending 2 MiB log file (mtime and size change every pass).
	appendLog := filepath.Join(dir, "growing.log")
	if err := os.WriteFile(appendLog, bytes.Repeat([]byte("2026-01-01 INFO growing log line\n"), 65536), 0o600); err != nil {
		t.Fatal(err)
	}
	appendItem := teamTaskBoardItem{
		ID:     102,
		What:   "growing log task",
		Where:  appendLog,
		Status: "在做",
		Who:    "bot",
		Chat:   "discord:111",
	}
	avgGrowing := measureAllocBytes(10, func() {
		f, err := os.OpenFile(appendLog, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("2026-01-01 INFO appended line\n")
		_ = f.Close()
		_ = taskForumCard(appendItem, TaskForumTagRunning, "在做", 1900)
	})
	// Room for one prefix buffer per call: under -race sync.Pool drops buffers at random.
	if avgGrowing > 2*taskForumNotesMaxScanBytes {
		t.Errorf("appending 2 MiB log file allocated %d B/call (want <= %d)", avgGrowing, 2*taskForumNotesMaxScanBytes)
	}
}

// TestTaskForumCardReflectsNotesUpdates verifies that modifying, replacing,
// truncating, or deleting the notes file is immediately reflected in the card.
func TestTaskForumCardReflectsNotesUpdates(t *testing.T) {
	dir := t.TempDir()
	notesPath := filepath.Join(dir, "task.md")
	writeNotes := func(content string, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(notesPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(notesPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	base := time.Now().Add(-time.Minute).Truncate(time.Second)
	writeNotes("# Task\n\n## 总目标\nInitial goal alpha\n\n## 用户原话\n- [01-01 00:00] alice: initial request\n", base)

	it := teamTaskBoardItem{
		ID:     201,
		What:   "fallback title",
		Where:  notesPath,
		Status: "在做",
		Who:    "bot",
		Chat:   "discord:111",
	}

	card1 := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card1, "**目标**：Initial goal alpha\n") || !strings.Contains(card1, "initial request") {
		t.Fatalf("unexpected initial card:\n%s", card1)
	}

	// Same byte length, newer mtime: must invalidate cache and reflect new text.
	writeNotes("# Task\n\n## 总目标\nInitial goal brava\n\n## 用户原话\n- [01-01 00:00] alice: updated request\n", base.Add(2*time.Second))
	card2 := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card2, "**目标**：Initial goal brava\n") || !strings.Contains(card2, "updated request") {
		t.Fatalf("card did not reflect updated notes:\n%s", card2)
	}

	// Atomic rename replacement with identical size and identical mtime (different inode).
	tmpPath := filepath.Join(dir, "task.md.tmp")
	replaced := "# Task\n\n## 总目标\nInitial goal delta\n\n## 用户原话\n- [01-01 00:00] alice: renamed request\n"
	if err := os.WriteFile(tmpPath, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmpPath, base.Add(2*time.Second), base.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, notesPath); err != nil {
		t.Fatal(err)
	}
	card3 := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card3, "**目标**：Initial goal delta\n") || !strings.Contains(card3, "renamed request") {
		t.Fatalf("card did not reflect atomic-renamed notes:\n%s", card3)
	}

	// Rewinding mtime (e.g., git checkout / backup restore) must still refresh cache.
	writeNotes("# Task\n\n## 总目标\nInitial goal older\n\n## 用户原话\n- [01-01 00:00] alice: rewound request\n", base.Add(-10*time.Second))
	card3b := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card3b, "**目标**：Initial goal older\n") || !strings.Contains(card3b, "rewound request") {
		t.Fatalf("card did not reflect rewound-mtime notes:\n%s", card3b)
	}

	// Deleting the notes file falls back to board What and clears original quote.
	if err := os.Remove(notesPath); err != nil {
		t.Fatal(err)
	}
	card4 := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card4, "**目标**：fallback title\n") || strings.Contains(card4, "**原话**") {
		t.Fatalf("card did not clear deleted notes:\n%s", card4)
	}
}

// TestTaskForumCardSectionParsingParity verifies edge cases of markdown section
// extraction against the original full-read notesSection behavior.
func TestTaskForumCardSectionParsingParity(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "subsections_preserved",
			content: "# Header\n\n## 总目标\nLine 1\n### Subheading\nLine 2\n\n## 用户原话\n- quote 1\n\n- quote 2\n\n## 验收标准\n- done\n",
		},
		{
			name:    "crlf_and_spaces",
			content: "##  总目标  \r\n  goal with crlf \r\n\r\n##\t用户原话 \r\n- alice: hello\r\n",
		},
		{
			name:    "duplicate_heading_first_empty_wins",
			content: "## 总目标\n\n## 用户原话\nfirst quote\n## 总目标\nsecond goal should not win\n## 用户原话\nsecond quote\n",
		},
		{
			name:    "section_at_eof_without_trailing_newline",
			content: "## 用户原话\nfinal line without newline",
		},
		{
			name:    "long_single_line_before_sections",
			content: "# Preamble\n" + strings.Repeat("x", 96<<10) + "\n## 总目标\nGoal after long line\n## 用户原话\nQuote after long line\n",
		},
		{
			name:    "heading_marker_and_title_on_separate_lines",
			content: "## \n总目标\ngoal\n##\n\n用户原话\nquote\n",
		},
		{
			name:    "heading_padded_past_32KiB",
			content: "## 总目标" + strings.Repeat(" ", 32<<10) + "\ngoal\n## 用户原话\nquote\n",
		},
		{
			name:    "blank_lines_past_section_cap_before_body",
			content: "## 总目标\n" + strings.Repeat("\n", taskForumNotesMaxSectionBytes) + "goal\n## 用户原话\nquote\n",
		},
	}

	dir := t.TempDir()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, fmt.Sprintf("case-%d.md", i))
			if err := os.WriteFile(p, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			gotGoal, gotOriginal := readTaskForumNotes(p)
			if want := notesSection(tc.content, "总目标"); gotGoal != want {
				t.Errorf("goal = %q, want %q", gotGoal, want)
			}
			if want := notesSection(tc.content, "用户原话"); gotOriginal != want {
				t.Errorf("original = %q, want %q", gotOriginal, want)
			}
			it := teamTaskBoardItem{
				ID:     300 + i,
				What:   "fallback",
				Where:  p,
				Status: "在做",
				Who:    "bot",
				Chat:   "discord:111",
			}
			got := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
			// Verify expected sections match notesSection on the raw string.
			wantGoal := firstNonEmpty(notesSection(tc.content, "总目标"), boardLabel(it.What))
			if !strings.Contains(got, "**目标**："+wantGoal+"\n") {
				t.Errorf("goal mismatch:\ngot card:\n%s\nwant goal: %q", got, wantGoal)
			}
			wantWords := notesSection(tc.content, "用户原话")
			if wantWords == "" {
				if strings.Contains(got, "**原话**") {
					t.Errorf("unexpected original section in card:\n%s", got)
				}
			} else {
				wantRendered := taskForumQuotes(wantWords, nil, nil)
				if !strings.Contains(got, strings.TrimSpace(strings.Split(wantRendered, "\n")[0])) {
					t.Errorf("original quote mismatch:\ngot card:\n%s\nwant prefix: %q", got, wantRendered)
				}
			}
		})
	}
}

// TestTaskForumCardBinaryAndConcurrentAccess ensures binary files return empty
// notes without error and concurrent readers/writers remain race-free.
func TestTaskForumCardBinaryAndConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "clip.mp4")
	binPayload := append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p'}, bytes.Repeat([]byte("mp4data\x00"), 16384)...)
	if err := os.WriteFile(binPath, binPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	binItem := teamTaskBoardItem{ID: 401, What: "video task", Where: binPath, Status: "在做", Who: "bot", Chat: "discord:111"}
	card := taskForumCard(binItem, TaskForumTagRunning, "在做", 1900)
	if !strings.Contains(card, "**目标**：video task\n") || strings.Contains(card, "**原话**") {
		t.Fatalf("unexpected card for binary file:\n%s", card)
	}

	sharedNotes := filepath.Join(dir, "concurrent.md")
	if err := os.WriteFile(sharedNotes, []byte("## 总目标\nv0\n## 用户原话\n- u: init\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			it := teamTaskBoardItem{ID: 410 + id, What: "concurrent", Where: sharedNotes, Status: "在做", Who: "bot", Chat: "discord:111"}
			for i := range 30 {
				if id == 0 && i%3 == 0 {
					content := fmt.Sprintf("## 总目标\nv%d\n## 用户原话\n- u: iter %d\n", i, i)
					_ = os.WriteFile(sharedNotes, []byte(content), 0o600)
				}
				c := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
				if !strings.Contains(c, "**目标**：") {
					t.Errorf("invalid card during concurrent access: %s", c)
				}
			}
		}(g)
	}
	wg.Wait()
}

// TestTaskForumNotesRejectsBinaryWithHeading ensures a binary file containing
// NUL bytes is rejected even when it happens to embed matching section headings.
func TestTaskForumNotesRejectsBinaryWithHeading(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		payload []byte
	}{
		{
			name:    "nul_before_heading",
			payload: []byte("\x00\x00\x00\x18ftyp\n## 总目标\nleaked goal\n## 用户原话\n- leaked quote\n"),
		},
		{
			name:    "nul_after_heading",
			payload: []byte("## 总目标\nleaked goal\n## 用户原话\n- leaked quote\n\x00binary tail\n"),
		},
		{
			name:    "nul_past_8kib_probe",
			payload: append([]byte("## 总目标\nleaked goal\n"+strings.Repeat("a", 9<<10)), 0x00, 'b', 'i', 'n'),
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, fmt.Sprintf("bin-heading-%d.bin", i))
			if err := os.WriteFile(p, tc.payload, 0o600); err != nil {
				t.Fatal(err)
			}
			goal, original := readTaskForumNotes(p)
			if goal != "" || original != "" {
				t.Fatalf("readTaskForumNotes returned goal=%q original=%q for binary file, want empty", goal, original)
			}
			it := teamTaskBoardItem{
				ID:     450 + i,
				What:   "binary fallback",
				Where:  p,
				Status: "在做",
				Who:    "bot",
				Chat:   "discord:111",
			}
			card := taskForumCard(it, TaskForumTagRunning, "在做", 1900)
			if !strings.Contains(card, "**目标**：binary fallback\n") || strings.Contains(card, "leaked") || strings.Contains(card, "**原话**") {
				t.Fatalf("unexpected card for binary file with heading:\n%s", card)
			}
		})
	}
}

// TestTaskForumNotesCacheBounds verifies that both entry count and total byte
// limits evict least-recently-used paths so cache memory stays strictly bounded.
func TestTaskForumNotesCacheBounds(t *testing.T) {
	dir := t.TempDir()
	cache := newTaskForumNotesCache(4, 2048)

	for i := range 10 {
		p := filepath.Join(dir, fmt.Sprintf("n-%02d.md", i))
		content := fmt.Sprintf("## 总目标\n%s\n## 用户原话\n- u: %d\n", strings.Repeat("a", 300), i)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		g, o := cache.read(p)
		if len(g) != 300 || !strings.Contains(o, fmt.Sprintf("%d", i)) {
			t.Fatalf("unexpected sections for %s: goal=%d orig=%q", p, len(g), o)
		}
		entries, totalBytes := cache.stats()
		if entries > 4 {
			t.Fatalf("cache entries=%d exceeds max 4", entries)
		}
		if totalBytes > 2048 {
			t.Fatalf("cache totalBytes=%d exceeds max 2048", totalBytes)
		}
	}
}

// TestTaskForumNotesCacheByteBudgetEvictsLRU keeps the entry limit out of reach so only
// the byte budget can evict, and checks that the least recently used path goes first.
func TestTaskForumNotesCacheByteBudgetEvictsLRU(t *testing.T) {
	dir := t.TempDir()
	cache := newTaskForumNotesCache(100, 3*(len(dir)+320))
	paths := make([]string, 4)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("n-%d.md", i))
		if err := os.WriteFile(paths[i], []byte("## 总目标\n"+strings.Repeat("a", 300)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, i := range []int{0, 1, 2, 0, 3} { // 0 is used again, so 1 is the oldest when 3 arrives
		cache.read(paths[i])
	}
	if entries, total := cache.stats(); entries != 3 || total > cache.maxBytes {
		t.Fatalf("entries=%d bytes=%d, want 3 entries within %d bytes", entries, total, cache.maxBytes)
	}
	if _, ok := cache.entries[paths[1]]; ok {
		t.Fatal("least recently used path was kept")
	}
}

// TestTaskForumNotesReadErrorIsNotCached: a failed read must not stand in for the file's
// content once reads work again, since size, mtime and file identity never changed.
func TestTaskForumNotesReadErrorIsNotCached(t *testing.T) {
	p := filepath.Join(t.TempDir(), "task.md")
	if err := os.WriteFile(p, []byte("## 总目标\ngoal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := newTaskForumNotesCache(4, 2048)
	// A write-only handle opens and stats fine, then fails on Read with a non-EOF error.
	cache.open = func(path string) (*os.File, error) { return os.OpenFile(path, os.O_WRONLY, 0) }
	if goal, _ := cache.read(p); goal != "" {
		t.Fatalf("goal from a failed read = %q", goal)
	}
	if entries, _ := cache.stats(); entries != 0 {
		t.Errorf("failed read left %d cache entries", entries)
	}
	cache.open = os.Open
	if goal, _ := cache.read(p); goal != "goal" {
		t.Fatalf("goal after reads recovered = %q, want %q", goal, "goal")
	}
}

// TestTaskForumNotesSameSizeRewriteWithRestoredMtime: an in-place rewrite that keeps size,
// mtime and inode is still visible through the change time.
func TestTaskForumNotesSameSizeRewriteWithRestoredMtime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.FileInfo carries no change time on Windows")
	}
	p := filepath.Join(t.TempDir(), "task.md")
	mtime := time.Now().Add(-time.Minute).Truncate(time.Second)
	cache := newTaskForumNotesCache(4, 2048)
	for _, want := range []string{"alpha", "bravo"} {
		if err := os.WriteFile(p, []byte("## 总目标\n"+want+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if goal, _ := cache.read(p); goal != want {
			t.Fatalf("goal = %q, want %q", goal, want)
		}
		time.Sleep(20 * time.Millisecond) // coarse kernel timestamps tick every few ms
	}
}

// TestReadNotesOversizedKeepsPrefix: exit checks must still see the requirements at the top
// of an oversized handoff; an empty result would pass as "no requirements".
func TestReadNotesOversizedKeepsPrefix(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.md")
	head := "## 用户原话\nkeep me\n"
	if err := os.WriteFile(p, []byte(head+strings.Repeat("字", maxNotesFileBytes/3+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readNotes(p)
	if !strings.HasPrefix(got, head) || len(got) > maxNotesFileBytes || !utf8.ValidString(got) {
		t.Fatalf("got %d bytes (valid UTF-8: %v), want a valid prefix of at most %d", len(got), utf8.ValidString(got), maxNotesFileBytes)
	}
}

// TestReadNotesProtectsAgainstHugeAndBinaryFiles ensures readNotes skips
// binary payloads of any size while preserving normal markdown notes.
func TestReadNotesProtectsAgainstHugeAndBinaryFiles(t *testing.T) {
	dir := t.TempDir()

	normal := filepath.Join(dir, "normal.md")
	if err := os.WriteFile(normal, []byte("## 总目标\nnormal goal\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readNotes(normal); !strings.Contains(got, "normal goal") {
		t.Fatalf("normal notes lost: %q", got)
	}

	binary := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(binary, []byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p', 0x00}, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readNotes(binary); got != "" {
		t.Fatalf("binary file should return empty notes, got %d bytes", len(got))
	}

	huge := filepath.Join(dir, "huge.log")
	f, err := os.Create(huge)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxNotesFileBytes + 1024); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	if got := readNotes(huge); got != "" {
		t.Fatalf("oversized binary file should return empty notes, got %d bytes", len(got))
	}
}

// TestScanTaskForumNotesUTF8Truncation ensures multibyte UTF-8 characters split
// across the section byte cap do not leave invalid trailing bytes.
func TestScanTaskForumNotesUTF8Truncation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "utf8.md")
	// Construct a section slightly larger than taskForumNotesMaxSectionBytes with
	// 3-byte Chinese runes offset by 2 ASCII bytes so the cut falls mid-rune.
	body := "xx" + strings.Repeat("字", taskForumNotesMaxSectionBytes/3+20)
	if err := os.WriteFile(p, []byte("## 用户原话\n"+body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, orig := readTaskForumNotes(p)
	if orig == "" {
		t.Fatal("expected non-empty truncated section")
	}
	if len(orig) > taskForumNotesMaxSectionBytes {
		t.Fatalf("section length %d exceeds cap %d", len(orig), taskForumNotesMaxSectionBytes)
	}
	if !utf8.ValidString(orig) {
		t.Fatal("truncated section is not valid UTF-8")
	}
}

func setupSyncTaskForumBench(b *testing.B) (*Engine, int64) {
	b.Helper()
	dir := b.TempDir()
	p := newStubForumPlatform()
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e.team = &teamState{dir: dir, board: true, inject: true}
	b.Cleanup(func() { e.cancel() })

	var boardLines strings.Builder
	var totalBytes int64
	addItem := func(id int, name string, payload []byte) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			b.Fatal(err)
		}
		totalBytes += int64(len(payload))
		fmt.Fprintf(&boardLines, `{"id":%d,"what":"task %d","where":%q,"status":"在做","who":"worker","at":"01-01 00:00","sk":"discord:111","chat":"discord:111"}`+"\n", id, id, path)
	}

	// 15 markdown handoff notes (~8 KiB each).
	mdBody := "# Task\n\n## 用户原话\n- [01-01 00:00] alice: reduce readNotes allocations\n\n## 总目标\nEliminate repeated full-file reads in syncTaskForum\n\n## Details\n" + strings.Repeat("context line for handoff notes\n", 250)
	for i := 1; i <= 15; i++ {
		addItem(i, fmt.Sprintf("notes-%02d.md", i), []byte(mdBody))
	}
	// 3 large log files (4 MiB each) + 1 large binary file (4 MiB).
	log4M := bytes.Repeat([]byte("2026-01-01T00:00:00Z INFO worker heartbeat ok\n"), 91180)
	for i := 16; i <= 18; i++ {
		addItem(i, fmt.Sprintf("run-%02d.log", i), log4M)
	}
	bin4M := append([]byte{0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p'}, bytes.Repeat([]byte{0x00, 0x01, 0x02, 0x03}, 1<<20)...)
	addItem(19, "preview.mp4", bin4M)
	// 1 extra large log file (16 MiB).
	addItem(20, "main.log", bytes.Repeat(log4M, 4))

	if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(boardLines.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	// Warm up forum post creation and mark posts linked so the benchmark
	// measures steady-state syncTaskForum passes without spawning board CLI.
	e.syncTaskForum()
	rt := e.taskForumRT()
	rt.mu.Lock()
	st := e.taskForumLoadLocked()
	for _, ps := range st.Posts {
		ps.Linked = true
	}
	e.taskForumSaveLocked()
	rt.mu.Unlock()
	return e, totalBytes
}

func BenchmarkSyncTaskForumSteadyUnchanged(b *testing.B) {
	e, totalBytes := setupSyncTaskForumBench(b)
	readBefore := taskForumNotesReadBytes.Load()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		e.syncTaskForum()
	}
	readDelta := taskForumNotesReadBytes.Load() - readBefore
	b.ReportMetric(float64(totalBytes), "where-files-B")
	b.ReportMetric(float64(readDelta)/float64(b.N), "read-B/op")
}

func BenchmarkTaskForumCardAppendingLog(b *testing.B) {
	dir := b.TempDir()
	logPath := filepath.Join(dir, "main.log")
	payload := bytes.Repeat([]byte("2026-01-01T00:00:00Z INFO bridge event processed\n"), 340000) // ~16 MiB
	if err := os.WriteFile(logPath, payload, 0o600); err != nil {
		b.Fatal(err)
	}
	it := teamTaskBoardItem{ID: 501, What: "long running task", Where: logPath, Status: "在做", Who: "bot", Chat: "discord:111"}
	_ = taskForumCard(it, TaskForumTagRunning, "在做", 1900)

	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()

	readBefore := taskForumNotesReadBytes.Load()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_, _ = f.WriteString("2026-01-01T00:00:01Z INFO next event\n")
		_ = taskForumCard(it, TaskForumTagRunning, "在做", 1900)
	}
	readDelta := taskForumNotesReadBytes.Load() - readBefore
	b.ReportMetric(float64(readDelta)/float64(b.N), "read-B/op")
}
