package core

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func extClosureRel(id int, text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%s/%d-%s.md", closureOriginalDirName, id, hex.EncodeToString(sum[:8]))
}

func writeJSONLRows(t testing.TB, path string, rows []map[string]any) {
	t.Helper()
	var sb strings.Builder
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("marshal row: %v", err)
		}
		sb.Write(b)
		sb.WriteByte('\n')
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatalf("rename: %v", err)
	}
}

func TestTeamTaskBoardCacheHitAndExternalInvalidation(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	donePath := filepath.Join(dir, team.TaskBoardDoneFile)

	writeJSONLRows(t, openPath, []map[string]any{
		{
			"id":     10,
			"what":   "first task",
			"status": "working",
			"ask":    map[string]any{"title": "need input", "to": "user", "kind": "scope"},
		},
	})
	if err := os.MkdirAll(filepath.Join(dir, "asks"), 0o755); err != nil {
		t.Fatal(err)
	}
	askPath := filepath.Join(dir, "asks", "10.md")
	if err := os.WriteFile(askPath, []byte("initial question"), 0o644); err != nil {
		t.Fatal(err)
	}

	snap1, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile)
	if err != nil || snap1 == nil {
		t.Fatalf("load snap1: snap=%v err=%v", snap1, err)
	}
	snap2, err := loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile)
	if err != nil || snap2 != snap1 {
		t.Fatalf("expected cache hit returning same snapshot pointer, got snap1=%p snap2=%p err=%v", snap1, snap2, err)
	}
	if snap1.items[0].askText != "initial question" {
		t.Fatalf("unexpected askText %q", snap1.items[0].askText)
	}

	// External update to ask file refreshes askText without requiring board.jsonl rewrite.
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(askPath, []byte("updated question text"), 0o644); err != nil {
		t.Fatal(err)
	}
	items := readTeamTaskBoard(dir)
	if len(items) != 1 || items[0].askText != "updated question text" {
		t.Fatalf("expected updated askText, got %+v", items)
	}

	// Deleting ask file clears askText.
	if err := os.Remove(askPath); err != nil {
		t.Fatal(err)
	}
	items = readTeamTaskBoard(dir)
	if len(items) != 1 || items[0].askText != "" {
		t.Fatalf("expected cleared askText after remove, got %+v", items)
	}

	// External atomic replace with identical byte length still invalidates via inode/ctime/mtime.
	writeJSONLRows(t, openPath, []map[string]any{
		{
			"id":     10,
			"what":   "first task",
			"status": "updated",
		},
	})
	it := boardItemByIDInDir(dir, 10)
	if it == nil || it.Status != "updated" {
		t.Fatalf("expected updated status after external rename, got %+v", it)
	}

	// Appending to board-done.jsonl invalidates immediately.
	writeJSONLRows(t, donePath, []map[string]any{
		{"id": 20, "what": "done task", "status": "done", "done_at": "12-27 10:00"},
	})
	if got := boardItemByIDInDir(dir, 20); got == nil || got.What != "done task" {
		t.Fatalf("expected done item 20, got %+v", got)
	}
	if !boardDoneIDSet(dir)[20] {
		t.Fatalf("expected id 20 in boardDoneIDSet")
	}

	// Go write path via team.UpdateBoardRow invalidates cache immediately.
	if _, err := team.UpdateBoardRow(dir, 10, func(row map[string]json.RawMessage) (bool, error) {
		row["status"] = json.RawMessage(`"via-hook"`)
		return true, nil
	}); err != nil {
		t.Fatalf("UpdateBoardRow: %v", err)
	}
	if got := boardItemByIDInDir(dir, 10); got == nil || got.Status != "via-hook" {
		t.Fatalf("expected status via-hook after UpdateBoardRow, got %+v", got)
	}

	// Removing board.jsonl clears cached snapshot.
	if err := os.Remove(openPath); err != nil {
		t.Fatal(err)
	}
	if got := readTeamTaskBoard(dir); len(got) != 0 {
		t.Fatalf("expected empty slice after file delete, got %+v", got)
	}
}

func TestTeamTaskBoardCacheCloneIsolation(t *testing.T) {
	dir := t.TempDir()
	writeJSONLRows(t, filepath.Join(dir, team.TaskBoardFile), []map[string]any{
		{
			"id":         1,
			"what":       "isolated",
			"status":     "open",
			"depends_on": []int{2, 3},
			"pr_merge":   map[string]string{"100": "merged"},
			"ask":        map[string]any{"title": "orig", "to": "lead"},
			"milestones": map[string]any{
				"items":   []map[string]any{{"id": 1, "name": "m1"}},
				"reports": []string{"r1"},
			},
		},
	})

	items := readTeamTaskBoard(dir)
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	items[0].Status = "mutated"
	items[0].DependsOn[0] = 999
	items[0].PRMerge["100"] = "corrupted"
	items[0].Ask.Title = "corrupted"
	items[0].Milestones.Items[0].Name = "corrupted"
	items[0].Milestones.Reports[0] = "corrupted"

	again := boardItemByIDInDir(dir, 1)
	if again == nil {
		t.Fatal("expected item 1")
	}
	if again.Status != "open" || again.DependsOn[0] != 2 || again.PRMerge["100"] != "merged" ||
		again.Ask.Title != "orig" || again.Milestones.Items[0].Name != "m1" || again.Milestones.Reports[0] != "r1" {
		t.Fatalf("cached snapshot was mutated through returned copy: %+v", again)
	}
}

func TestBoardItemByIDShortCircuitsDoneFile(t *testing.T) {
	dir := t.TempDir()
	writeJSONLRows(t, filepath.Join(dir, team.TaskBoardFile), []map[string]any{
		{"id": 1, "what": "open item", "status": "open"},
	})
	writeJSONLRows(t, filepath.Join(dir, team.TaskBoardDoneFile), []map[string]any{
		{"id": 2, "what": "done item", "status": "done"},
	})

	if got := boardItemByIDInDir(dir, 1); got == nil || got.What != "open item" {
		t.Fatalf("expected open item 1, got %+v", got)
	}

	// Verify board-done.jsonl was not even loaded into the cache for open item lookup.
	doneKey := filepath.Clean(dir) + "\x00" + team.TaskBoardDoneFile
	teamTaskBoardCache.mu.Lock()
	_, doneLoaded := teamTaskBoardCache.entries[doneKey]
	teamTaskBoardCache.mu.Unlock()
	if doneLoaded {
		t.Fatalf("expected board-done.jsonl not to be touched when id is found in board.jsonl")
	}

	// Looking up id 2 falls back to board-done.jsonl.
	if got := boardItemByIDInDir(dir, 2); got == nil || got.What != "done item" {
		t.Fatalf("expected done item 2, got %+v", got)
	}
}

func TestClosureOriginalLazyAndExternalized(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	extDir := filepath.Join(dir, closureOriginalDirName)
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}

	smallText := "short inline original"
	largeText := strings.Repeat("oversized-legacy-payload-", 400) // ~10 KB > 4096
	extText := strings.Repeat("externalized-CRLF\r\nCR\rLF\n中文🚀-", 200)
	extRel := extClosureRel(3, extText)
	if err := os.WriteFile(filepath.Join(dir, extRel), []byte(extText), 0o644); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(dir, "secret.md")
	if err := os.WriteFile(outsidePath, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	rows := []map[string]any{
		{"id": 1, "what": "small", "closure_original": smallText},
		{"id": 2, "what": "legacy-large", "closure_original": largeText},
		{"id": 3, "what": "external", "closure_original_file": extRel},
		{"id": 4, "what": "traversal", "closure_original_file": "../secret.md"},
		{"id": 5, "what": "abs", "closure_original_file": outsidePath},
		{"id": 6, "what": "nested", "closure_original_file": closureOriginalDirName + "/sub/a.md"},
	}
	writeJSONLRows(t, openPath, rows)

	it1 := boardItemByIDInDir(dir, 1)
	if got, err := it1.closureOriginal(); err != nil || !it1.hasClosureOriginal() || it1.ClosureOriginal != smallText || got != smallText {
		t.Fatalf("small inline mismatch: got=%q err=%v item=%+v", got, err, it1)
	}

	it2 := boardItemByIDInDir(dir, 2)
	if !it2.hasClosureOriginal() {
		t.Fatalf("expected hasClosureOriginal=true for oversized inline row")
	}
	if got, err := it2.closureOriginal(); err != nil || got != largeText {
		t.Fatalf("inline snapshot closureOriginal mismatch: got %d bytes err=%v, want %d", len(got), err, len(largeText))
	}

	// Rewriting board.jsonl with shifted rows must leave already-fetched snapshot immutable.
	shifted := append([]map[string]any{{"id": 99, "what": "padding-row-shifting-offsets"}}, rows...)
	writeJSONLRows(t, openPath, shifted)
	if got, err := it2.closureOriginal(); err != nil || got != largeText {
		t.Fatalf("snapshot closureOriginal after rewrite failed: got %d bytes err=%v, want %d", len(got), err, len(largeText))
	}

	it3 := boardItemByIDInDir(dir, 3)
	if got, err := it3.closureOriginal(); err != nil || !it3.hasClosureOriginal() || got != extText {
		t.Fatalf("externalized closure_original mismatch (CRLF/CR/non-ASCII): err=%v len=%d want=%d", err, len(got), len(extText))
	}

	for _, badID := range []int{4, 5, 6} {
		it := boardItemByIDInDir(dir, badID)
		if got, err := it.closureOriginal(); err == nil || got != "" {
			t.Fatalf("expected unsafe path id=%d rejected with error, got %q err=%v", badID, got, err)
		}
	}

	// Symlink file escape rejection.
	if runtime.GOOS != "windows" {
		symFile := filepath.Join(extDir, "7-sym.md")
		if err := os.Symlink(outsidePath, symFile); err != nil {
			t.Fatal(err)
		}
		if got, err := readExternalClosureOriginal(dir, closureOriginalDirName+"/7-sym.md"); err == nil || got != "" {
			t.Fatalf("expected symlink file rejected, got err=%v %q", err, got)
		}

		// Symlinked closure-originals directory rejection.
		dir2 := t.TempDir()
		realExt := filepath.Join(dir2, "real-ext")
		if err := os.MkdirAll(realExt, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realExt, "8-a.md"), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realExt, filepath.Join(dir2, closureOriginalDirName)); err != nil {
			t.Fatal(err)
		}
		if got, err := readExternalClosureOriginal(dir2, closureOriginalDirName+"/8-a.md"); err == nil || got != "" {
			t.Fatalf("expected symlink dir rejected, got err=%v %q", err, got)
		}
	}
}

func TestReadRawBoardRowByIDAndSnapshotSemantics(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 11, "what": "check", "closure_original": "secret", "closure_original_file": "closure-originals/11-abc.md"},
	})

	checker := workspaceStateChecker{Engine: &Engine{team: &teamState{dir: dir}}}
	row, err := checker.taskBoardSnapshot(11)
	if err != nil || row == nil || row["active"] != true || row["source"] != openPath {
		t.Fatalf("taskBoardSnapshot failed: row=%v err=%v", row, err)
	}
	if _, hasInline := row["closure_original"]; hasInline {
		t.Fatalf("expected closure_original stripped from snapshot")
	}
	if _, hasFile := row["closure_original_file"]; hasFile {
		t.Fatalf("expected closure_original_file stripped from snapshot")
	}

	// Malformed JSON later in file must still surface an error.
	if err := os.WriteFile(openPath, []byte(`{"id":11,"what":"ok"}`+"\n"+"{broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checker.taskBoardSnapshot(11); err == nil {
		t.Fatalf("expected malformed JSON error from taskBoardSnapshot")
	}
}

func TestSnapshotClosureOriginalIsolatedAfterEqualLengthRewrite(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	origV1 := strings.Repeat("A", 5000)
	origV2 := strings.Repeat("B", 5000)

	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 1, "what": "v1", "goal": true, "goal_version": 1, "bound": "b1", "closure_original": origV1},
	})
	it1 := boardItemByIDInDir(dir, 1)
	if it1 == nil {
		t.Fatal("missing v1 item")
	}

	// Equal-length rewrite with a new version and new closure_original.
	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 1, "what": "v2", "goal": true, "goal_version": 2, "bound": "b2", "closure_original": origV2},
	})

	if got, err := it1.closureOriginal(); err != nil || got != origV1 {
		t.Fatalf("stale snapshot mixed new closure_original: version=%d what=%s gotLen=%d err=%v first=%q",
			it1.GoalVersion, it1.What, len(got), err, got[:min(1, len(got))])
	}
	it2 := boardItemByIDInDir(dir, 1)
	if it2 == nil || it2.GoalVersion != 2 {
		t.Fatalf("fresh snapshot mismatch: %+v", it2)
	}
	if got2, err := it2.closureOriginal(); err != nil || got2 != origV2 {
		t.Fatalf("fresh snapshot closureOriginal mismatch: len=%d err=%v", len(got2), err)
	}
	engine := &Engine{team: &teamState{dir: dir}}
	receiptV1 := newGoalReceipt(engine, it1, &pendingReport{Key: "r1"})
	if receiptV1 == nil || receiptV1.Original != origV1 || !receiptV1.matches(it1) || receiptV1.matches(it2) {
		t.Fatalf("goal receipt version binding failed: receipt=%+v", receiptV1)
	}
}

func TestSnapshotClosureOriginalSurvivesArchive(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	donePath := filepath.Join(dir, team.TaskBoardDoneFile)
	orig := strings.Repeat("C", 5000)

	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 1, "what": "open-what", "goal": true, "goal_version": 1, "closure_original": orig},
	})
	it1 := boardItemByIDInDir(dir, 1)
	if it1 == nil {
		t.Fatal("missing open item")
	}

	// Archive moves the open board into board-done.jsonl.
	if err := os.Rename(openPath, donePath); err != nil {
		t.Fatal(err)
	}

	if got, err := it1.closureOriginal(); err != nil || got != orig {
		t.Fatalf("snapshot lost closure_original after archive: gotLen=%d wantLen=%d err=%v", len(got), len(orig), err)
	}
	itDone := boardItemByIDInDir(dir, 1)
	if itDone == nil {
		t.Fatal("missing archived item in board-done.jsonl")
	}
	if got, err := itDone.closureOriginal(); err != nil || got != orig {
		t.Fatalf("archived item closureOriginal mismatch: gotLen=%d wantLen=%d err=%v", len(got), len(orig), err)
	}
}

func TestExternalClosureOriginalErrorsDoNotFallbackToWhat(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	extDir := filepath.Join(dir, closureOriginalDirName)
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}

	orig := strings.Repeat("line1\r\nline2\rline3\n中文🚀\r\n", 220)
	rel := extClosureRel(5, orig)
	extPath := filepath.Join(dir, rel)
	if err := os.WriteFile(extPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 5, "short": "goal-title", "what": "short-fallback-what", "goal": true, "goal_version": 1, "bound": "b1", "depends_on": []int{9}, "closure_original_file": rel},
	})

	it := boardItemByIDInDir(dir, 5)
	if it == nil {
		t.Fatal("missing item 5")
	}
	got, err := it.closureOriginal()
	if err != nil || got != orig {
		t.Fatalf("expected byte-exact external closure_original, err=%v len=%d want=%d", err, len(got), len(orig))
	}
	engine := &Engine{team: &teamState{dir: dir}}
	goodReceipt := newGoalReceipt(engine, it, &pendingReport{Key: "rep"})
	if goodReceipt == nil || goodReceipt.Original != orig || !goodReceipt.matches(it) {
		t.Fatalf("expected valid external closure_original to match receipt")
	}

	// Corrupt external file content: digest check must reject it and callers must not fall back to What.
	if err := os.WriteFile(extPath, []byte(strings.Replace(orig, "line1", "TAMPR", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := it.closureOriginal(); err == nil {
		t.Fatalf("expected digest mismatch error for tampered external closure_original")
	}
	if goodReceipt.matches(it) {
		t.Fatalf("expected tampered external closure_original not to match receipt")
	}
	tamperedReceipt := newGoalReceipt(engine, it, &pendingReport{Key: "rep2"})
	if tamperedReceipt == nil || tamperedReceipt.Original == it.What || tamperedReceipt.matches(it) {
		t.Fatalf("expected tampered receipt not to fall back to What, got %+v", tamperedReceipt)
	}
	if prompt := goalStepPrompt(*it); strings.Contains(prompt, "short-fallback-what") || !strings.Contains(prompt, "目标原文读取失败") {
		t.Fatalf("expected goalStepPrompt to report load error instead of falling back to What: %s", prompt)
	}

	// Delete external file: must fail closed and never silently degrade to What.
	if err := os.Remove(extPath); err != nil {
		t.Fatal(err)
	}
	if _, err := it.closureOriginal(); err == nil {
		t.Fatalf("expected error when external closure_original file is missing")
	}
	missingReceipt := newGoalReceipt(engine, it, &pendingReport{Key: "rep3"})
	if missingReceipt == nil || missingReceipt.Original == it.What || missingReceipt.matches(it) {
		t.Fatalf("expected missing external file not to fall back to What, got %+v", missingReceipt)
	}
	if prompt := goalStepPrompt(*it); strings.Contains(prompt, "short-fallback-what") || !strings.Contains(prompt, "目标原文读取失败") {
		t.Fatalf("expected goalStepPrompt to report load error instead of falling back to What when file missing: %s", prompt)
	}
}

func TestReadRawBoardRowByIDDecoupledFromTypedSchema(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	checker := workspaceStateChecker{Engine: &Engine{team: &teamState{dir: dir}}}

	// Valid JSON with an untyped/string field on an unrelated row must not block reading target row.
	content := `{"id":11,"what":"target","chat":"discord:100"}` + "\n" +
		`{"id":99,"what":"legacy","at_ts":"2026-12-27T00:00:00Z"}` + "\n"
	if err := os.WriteFile(openPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	row, err := checker.taskBoardSnapshot(11)
	if err != nil || row == nil || row["what"] != "target" {
		t.Fatalf("expected valid JSON with unrelated untyped field to succeed, got row=%v err=%v", row, err)
	}
	// Target row itself having a string at_ts must also remain readable via raw snapshot.
	row99, err := checker.taskBoardSnapshot(99)
	if err != nil || row99 == nil || row99["what"] != "legacy" {
		t.Fatalf("expected valid JSON target row with untyped field to succeed, got row=%v err=%v", row99, err)
	}

	// Truly malformed JSON must still fail strictly.
	badContent := `{"id":11,"what":"target","chat":"discord:100"}` + "\n" + "{broken\n"
	if err := os.WriteFile(openPath, []byte(badContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checker.taskBoardSnapshot(11); err == nil {
		t.Fatalf("expected truly malformed JSON to fail strictly")
	}
}

func TestTeamTaskBoardCacheConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	openPath := filepath.Join(dir, team.TaskBoardFile)
	donePath := filepath.Join(dir, team.TaskBoardDoneFile)
	if err := os.MkdirAll(filepath.Join(dir, "asks"), 0o755); err != nil {
		t.Fatal(err)
	}
	largePayload := strings.Repeat("concurrent-closure-", 300)

	writeJSONLRows(t, openPath, []map[string]any{
		{"id": 1, "what": "item-1", "status": "v0", "closure_original": largePayload, "ask": map[string]any{"title": "q", "to": "lead"}},
		{"id": 2, "what": "item-2", "status": "v0"},
	})
	writeJSONLRows(t, donePath, []map[string]any{
		{"id": 100, "what": "done-100", "status": "done"},
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Concurrent external writer.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 40; i++ {
			writeJSONLRows(t, openPath, []map[string]any{
				{"id": 1, "what": "item-1", "status": fmt.Sprintf("v%d", i), "closure_original": largePayload, "ask": map[string]any{"title": "q", "to": "lead"}},
				{"id": 2, "what": "item-2", "status": fmt.Sprintf("v%d", i)},
			})
			_ = os.WriteFile(filepath.Join(dir, "asks", "1.md"), []byte(fmt.Sprintf("ask-%d", i)), 0o644)
			f, err := os.OpenFile(donePath, os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = fmt.Fprintf(f, `{"id":%d,"what":"done-%d","status":"done"}`+"\n", 100+i, 100+i)
				_ = f.Close()
			}
		}
		close(stop)
	}()

	// Concurrent readers across all hot read paths.
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				items := readTeamTaskBoard(dir)
				for _, it := range items {
					if it.ID == 1 {
						if got, err := it.closureOriginal(); err != nil || got != largePayload {
							t.Errorf("concurrent closureOriginal mismatch: len=%d err=%v", len(got), err)
							return
						}
					}
				}
				lookup := newBoardDirLookup()
				_ = lookup.byID(dir, 1)
				_ = lookup.byID(dir, 100)
				_ = boardDoneIDSet(dir)
				_, _, _, _ = readRawBoardRowByID(dir, 2)
			}
		}()
	}

	wg.Wait()
	if got := boardItemByIDInDir(dir, 1); got == nil || got.Status != "v40" {
		t.Fatalf("expected final status v40, got %+v", got)
	}
	if !boardDoneIDSet(dir)[140] {
		t.Fatalf("expected final done id 140 present")
	}
}

func legacyUncachedReadBoardFile(dir, name string) []teamTaskBoardItem {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, teamBoardMaxRowBytes)
	var items []teamTaskBoardItem
	for sc.Scan() {
		var it teamTaskBoardItem
		if json.Unmarshal(sc.Bytes(), &it) == nil && it.ID > 0 {
			items = append(items, it)
		}
	}
	return items
}

func legacyUncachedBoardItemByID(dir string, id int) *teamTaskBoardItem {
	for _, list := range [][]teamTaskBoardItem{
		legacyUncachedReadBoardFile(dir, team.TaskBoardFile),
		legacyUncachedReadBoardFile(dir, team.TaskBoardDoneFile),
	} {
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].ID == id {
				it := list[i]
				return &it
			}
		}
	}
	return nil
}

func setupSyntheticLargeBoard(b *testing.B, slimmed bool) string {
	b.Helper()
	dir := b.TempDir()
	extDir := filepath.Join(dir, closureOriginalDirName)
	if slimmed {
		if err := os.MkdirAll(extDir, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	blob := strings.Repeat("task-context-and-requirements-line-0123456789\n", 2600) // ~120 KB

	writeFile := func(name string, startID, count, largeEvery int) {
		var sb strings.Builder
		for i := 0; i < count; i++ {
			id := startID + i
			row := map[string]any{
				"id":         id,
				"what":       fmt.Sprintf("Synthetic task #%d for board benchmark", id),
				"short":      fmt.Sprintf("task-%d", id),
				"status":     "working",
				"who":        "worker",
				"chat":       "discord:1000000000",
				"dispatcher": "lead",
				"at":         "12-27 12:00",
			}
			if largeEvery > 0 && i%largeEvery == 0 {
				if slimmed {
					rel := extClosureRel(id, blob)
					if err := os.WriteFile(filepath.Join(dir, rel), []byte(blob), 0o644); err != nil {
						b.Fatal(err)
					}
					row["closure_original_file"] = rel
				} else {
					row["closure_original"] = blob
				}
			}
			raw, _ := json.Marshal(row)
			sb.Write(raw)
			sb.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(sb.String()), 0o644); err != nil {
			b.Fatal(err)
		}
	}

	// ~190 open rows (~11 MB unslimmed) + 3150 done rows (~20 MB unslimmed) = ~31 MB total.
	writeFile(team.TaskBoardFile, 3151, 190, 2)
	writeFile(team.TaskBoardDoneFile, 1, 3150, 20)
	return dir
}

func BenchmarkBoardLookupBeforeVsAfter(b *testing.B) {
	unslimmedDir := setupSyntheticLargeBoard(b, false)
	slimmedDir := setupSyntheticLargeBoard(b, true)

	b.Run("Uncached_SingleLookup_Unslimmed31MB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if it := legacyUncachedBoardItemByID(unslimmedDir, 3200); it == nil {
				b.Fatal("missing")
			}
		}
	})

	b.Run("Cached_SingleLookup_Unslimmed31MB", func(b *testing.B) {
		_ = boardItemByIDInDir(unslimmedDir, 3200)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if it := boardItemByIDInDir(unslimmedDir, 3200); it == nil {
				b.Fatal("missing")
			}
		}
	})

	b.Run("Cached_SingleLookup_Slimmed", func(b *testing.B) {
		_ = boardItemByIDInDir(slimmedDir, 3200)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if it := boardItemByIDInDir(slimmedDir, 3200); it == nil {
				b.Fatal("missing")
			}
		}
	})

	b.Run("Cached_Batch500Lookups_InboxPattern", func(b *testing.B) {
		_ = boardItemByIDInDir(slimmedDir, 3200)
		_ = boardItemByIDInDir(slimmedDir, 500)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lookup := newBoardDirLookup()
			for j := 0; j < 500; j++ {
				id := 1 + (j*7)%3340
				if it := lookup.byID(slimmedDir, id); it == nil {
					b.Fatalf("missing %d", id)
				}
			}
		}
	})

	b.Run("Uncached_Concurrent_Unslimmed31MB", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if it := legacyUncachedBoardItemByID(unslimmedDir, 3200); it == nil {
					b.Fatal("missing")
				}
			}
		})
	})

	b.Run("Cached_Concurrent_Slimmed", func(b *testing.B) {
		_ = boardItemByIDInDir(slimmedDir, 3200)
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if it := boardItemByIDInDir(slimmedDir, 3200); it == nil {
					b.Fatal("missing")
				}
			}
		})
	})

	b.Run("ColdParse_Unslimmed31MB", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			invalidateTeamTaskBoardCache(unslimmedDir)
			if _, err := loadTeamTaskBoardSnapshot(unslimmedDir, team.TaskBoardFile); err != nil {
				b.Fatal(err)
			}
			if _, err := loadTeamTaskBoardSnapshot(unslimmedDir, team.TaskBoardDoneFile); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ColdParse_Slimmed", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			invalidateTeamTaskBoardCache(slimmedDir)
			if _, err := loadTeamTaskBoardSnapshot(slimmedDir, team.TaskBoardFile); err != nil {
				b.Fatal(err)
			}
			if _, err := loadTeamTaskBoardSnapshot(slimmedDir, team.TaskBoardDoneFile); err != nil {
				b.Fatal(err)
			}
		}
	})
}
