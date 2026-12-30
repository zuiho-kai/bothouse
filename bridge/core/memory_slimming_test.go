package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
	"github.com/klauspost/compress/zstd"
)

func appendZstdFrame(t *testing.T, path string, payload []byte) int64 {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	frame := enc.EncodeAll(payload, nil)
	_ = enc.Close()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if _, err := f.Write(frame); err != nil {
		f.Close()
		t.Fatalf("write %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return fi.Size()
}

func TestDSHUsageSourceIncrementalAndFirstLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.v4.jsonl.zstd")

	hdr := `{"type":"session","id":"child-1","parentSession":"root-1"}` + "\n"
	msg1 := `{"type":"assistant/message","time":1798506000000,"data":{"message":{"id":"m1","source":{"model":"test-model"}},"usage":{"inputTokens":10,"outputTokens":20,"cacheReadTokens":5,"cacheWriteTokens":2}}}` + "\n"
	// Pad frame 2 with a large non-usage payload to ensure incremental tail read works across multiple frames.
	pad := `{"type":"event","payload":"` + strings.Repeat("x", 128*1024) + `"}` + "\n"
	msg2 := `{"type":"assistant/message","time":1798506300000,"data":{"message":{"id":"m2","source":{"model":"test-model"}},"usage":{"inputTokens":30,"outputTokens":40}}}` + "\n"

	off1 := appendZstdFrame(t, path, []byte(hdr+msg1))
	off2 := appendZstdFrame(t, path, []byte(pad))

	// dshFirstLine reads only the leading frame(s) and extracts the session header.
	first, err := dshFirstLine(path)
	if err != nil {
		t.Fatalf("dshFirstLine: %v", err)
	}
	if !bytes.Contains(first, []byte(`"parentSession":"root-1"`)) {
		t.Fatalf("unexpected first line: %q", string(first))
	}

	src := &DSHUsageSource{}
	st := &UsageFileState{}
	recs, err := src.ReadUsage(path, "root-1", st)
	if err != nil {
		t.Fatalf("first ReadUsage: %v", err)
	}
	if len(recs) != 1 || recs[0].Input != 10 || recs[0].Output != 20 {
		t.Fatalf("unexpected first records: %+v", recs)
	}
	if st.Offset != off2 {
		t.Fatalf("expected offset=%d after frame 2, got %d (off1=%d)", off2, st.Offset, off1)
	}

	// Unchanged file (size == offset) must return empty without re-reading frames.
	recs, err = src.ReadUsage(path, "root-1", st)
	if err != nil || len(recs) != 0 {
		t.Fatalf("unchanged ReadUsage: recs=%+v err=%v", recs, err)
	}

	// Append a third frame and verify only the new tail frame is decoded.
	off3 := appendZstdFrame(t, path, []byte(msg2))
	recs, err = src.ReadUsage(path, "root-1", st)
	if err != nil {
		t.Fatalf("tail ReadUsage: %v", err)
	}
	if len(recs) != 1 || recs[0].Input != 30 || recs[0].Output != 40 {
		t.Fatalf("unexpected tail records: %+v", recs)
	}
	if st.Offset != off3 {
		t.Fatalf("expected offset=%d, got %d", off3, st.Offset)
	}

	// File rewritten/truncated smaller than offset resets offset and re-reads cleanly.
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	offReset := appendZstdFrame(t, path, []byte(hdr+msg2))
	recs, err = src.ReadUsage(path, "root-1", st)
	if err != nil {
		t.Fatalf("rewritten ReadUsage: %v", err)
	}
	if len(recs) != 1 || recs[0].Input != 30 {
		t.Fatalf("unexpected rewritten records: %+v", recs)
	}
	if st.Offset != offReset {
		t.Fatalf("expected reset offset=%d, got %d", offReset, st.Offset)
	}
}

func TestUsageImporterCachesSessionRolesAndState(t *testing.T) {
	dataDir := t.TempDir()
	sessDir := filepath.Join(dataDir, "sessions")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	storePath := filepath.Join(sessDir, "alpha_12345678.json")
	writeStore := func(agentSID string) {
		payload := fmt.Sprintf(`{"sessions":{"s1":{"id":"s1","agent_session_id":%q}}}`, agentSID)
		if err := os.WriteFile(storePath, []byte(payload), 0o644); err != nil {
			t.Fatalf("write store: %v", err)
		}
	}
	writeStore("agent-a")

	ledger := NewUsageLedger(dataDir, nil)
	im := NewUsageImporter(dataDir, ledger)

	roles := im.sessionRolesCached()
	if roles["agent-a"] != "alpha" {
		t.Fatalf("expected agent-a -> alpha, got %+v", roles)
	}
	// Second call with unchanged file reuses cached map.
	roles2 := im.sessionRolesCached()
	if roles2["agent-a"] != "alpha" {
		t.Fatalf("expected cached agent-a -> alpha, got %+v", roles2)
	}

	// Updating the store file (different size/mtime) invalidates that file's entry.
	writeStore("agent-b-updated")
	roles3 := im.sessionRolesCached()
	if roles3["agent-b-updated"] != "alpha" || roles3["agent-a"] != "" {
		t.Fatalf("expected refreshed roles after store update, got %+v", roles3)
	}

	// Sync with zero dirty changes must not rewrite import-state.json.
	if err := im.Sync(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if _, err := os.Stat(im.statePath()); !os.IsNotExist(err) {
		t.Fatalf("expected no import-state.json written when nothing changed, err=%v", err)
	}
}

func TestUsageLedgerSkipsTurnsWhenUngroupedAndCachesIncrementalTurns(t *testing.T) {
	dataDir := t.TempDir()
	ledger := NewUsageLedger(dataDir, nil)
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	if err := ledger.Upsert([]UsageRecord{{
		Key:       "k1",
		Time:      t0,
		Role:      "alpha",
		SessionID: "sess-1",
		Model:     "m1",
		Input:     100,
		Output:    50,
		Known:     true,
	}}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// Place a directory that cannot be read as a turn file name? Even simpler:
	// put a valid turn file and verify QueryMember with group="daily" does NOT
	// populate turnsCache, while group="members" loads it incrementally.
	turnsDir := filepath.Join(dataDir, "usage", "turns")
	if err := writeUsageTurn(turnsDir, usageTurn{
		Role:      "alpha",
		SessionID: "sess-1",
		Member:    "discord:u1",
		Start:     t0.Add(-time.Minute),
		End:       t0.Add(time.Minute),
	}); err != nil {
		t.Fatalf("writeUsageTurn: %v", err)
	}

	day := time.Date(2026, 12, 29, 0, 0, 0, 0, time.Local)
	rows, err := ledger.QueryMember(day, day, "daily", "", "", "")
	if err != nil {
		t.Fatalf("QueryMember daily: %v", err)
	}
	if len(rows) != 1 || rows[0].Input != 100 {
		t.Fatalf("unexpected daily rows: %+v", rows)
	}
	if len(ledger.turns.byFile) != 0 {
		t.Fatalf("daily query without member filter should not scan turns dir; cached=%d", len(ledger.turns.byFile))
	}

	// Member grouping loads turns and attributes usage to discord:u1.
	mRows, err := ledger.QueryMember(day, day, "members", "", "", "")
	if err != nil {
		t.Fatalf("QueryMember members: %v", err)
	}
	if len(mRows) != 1 || mRows[0].Member != "discord:u1" || mRows[0].Input != 100 {
		t.Fatalf("unexpected members rows: %+v", mRows)
	}
	if len(ledger.turns.byFile) != 1 {
		t.Fatalf("expected 1 cached turn file, got %d", len(ledger.turns.byFile))
	}

	// Add a second record and turn file; incremental cache should pick it up.
	t1 := t0.Add(10 * time.Minute)
	if err := ledger.Upsert([]UsageRecord{{
		Key:       "k2",
		Time:      t1,
		Role:      "alpha",
		SessionID: "sess-2",
		Model:     "m1",
		Input:     200,
		Output:    80,
		Known:     true,
	}}); err != nil {
		t.Fatalf("upsert 2: %v", err)
	}
	if err := writeUsageTurn(turnsDir, usageTurn{
		Role:      "alpha",
		SessionID: "sess-2",
		Member:    "discord:u2",
		Start:     t1.Add(-time.Minute),
		End:       t1.Add(time.Minute),
	}); err != nil {
		t.Fatalf("writeUsageTurn 2: %v", err)
	}

	mRows2, err := ledger.QueryMember(day, day, "members", "", "", "")
	if err != nil {
		t.Fatalf("QueryMember members 2: %v", err)
	}
	if len(mRows2) != 2 {
		t.Fatalf("expected 2 member buckets after incremental turn, got %+v", mRows2)
	}
	if len(ledger.turns.byFile) != 2 {
		t.Fatalf("expected 2 cached turn files, got %d", len(ledger.turns.byFile))
	}
}

func TestSessionHistoryDiskBackedAndMemoryCapped(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "alpha_deadbeef.json")
	sm := NewSessionManager(storePath)
	s := sm.GetOrCreateActive("chat:1")

	// Write enough history to exceed sessionHistoryMemCap (64 KiB).
	bigMsg := strings.Repeat("a", 20*1024)
	for i := 0; i < 4; i++ {
		s.AddHistory("user", fmt.Sprintf("u%d-%s", i, bigMsg))
		s.AddHistory("assistant", fmt.Sprintf("r%d-short", i))
	}
	sm.Save()

	// After flush exceeding sessionHistoryMemCap, in-memory History slice must be folded to disk summary.
	s.mu.Lock()
	inMemLen := len(s.History)
	diskCount := s.histDiskCount
	s.mu.Unlock()
	if inMemLen != 0 || diskCount != 8 {
		t.Fatalf("expected flushed history folded to disk (inMem=0, disk=8), got inMem=%d disk=%d", inMemLen, diskCount)
	}

	// Summary & O(1) accessors must stay exact.
	if s.HistoryLen() != 8 {
		t.Fatalf("HistoryLen=%d, want 8", s.HistoryLen())
	}
	count, last := s.HistorySummary()
	if count != 8 || last == nil || last.Role != "assistant" || last.Content != "r3-short" {
		t.Fatalf("HistorySummary=(%d, %+v)", count, last)
	}
	if len(s.AssistantReplyTimes()) != 4 {
		t.Fatalf("AssistantReplyTimes len=%d, want 4", len(s.AssistantReplyTimes()))
	}
	if s.EstimateHistoryTokens("") <= 0 {
		t.Fatalf("expected positive token estimate")
	}

	// On-demand GetHistory and GetHistoryPage must return all 8 entries in order.
	all := s.GetHistory(0)
	if len(all) != 8 || all[0].Role != "user" || all[7].Content != "r3-short" {
		t.Fatalf("GetHistory(0) len=%d first=%+v last=%+v", len(all), all[0], all[len(all)-1])
	}
	page, start, total, outOfRange := s.GetHistoryPage(3, -1)
	if len(page) != 3 || start != 5 || total != 8 || outOfRange || page[2].Content != "r3-short" {
		t.Fatalf("GetHistoryPage(3,-1) len=%d start=%d total=%d outOfRange=%v", len(page), start, total, outOfRange)
	}

	// Reload in a fresh SessionManager: startup scan must NOT retain message bodies in RAM.
	sm2 := NewSessionManager(storePath)
	s2 := sm2.GetOrCreateActive("chat:1")
	s2.mu.Lock()
	reloadedInMem := len(s2.History)
	reloadedDisk := s2.histDiskCount
	s2.mu.Unlock()
	if reloadedInMem != 0 || reloadedDisk != 8 {
		t.Fatalf("reloaded session should keep history on disk (inMem=0, disk=8), got inMem=%d disk=%d", reloadedInMem, reloadedDisk)
	}
	if len(s2.AssistantReplyTimes()) != 4 {
		t.Fatalf("reloaded AssistantReplyTimes len=%d, want 4", len(s2.AssistantReplyTimes()))
	}
	// Appending a new entry after reload preserves both disk and new in-memory entries.
	s2.AddHistory("user", "after-reload")
	if s2.HistoryLen() != 9 {
		t.Fatalf("HistoryLen after append=%d, want 9", s2.HistoryLen())
	}
	if got := s2.GetHistory(2); len(got) != 2 || got[0].Content != "r3-short" || got[1].Content != "after-reload" {
		t.Fatalf("GetHistory(2) after append=%+v", got)
	}
	sm2.Save()
	if got := s2.GetHistory(0); len(got) != 9 || got[8].Content != "after-reload" {
		t.Fatalf("GetHistory(0) after save len=%d", len(got))
	}

	// ClearHistory removes both in-memory and disk-backed history cleanly.
	s2.ClearHistory()
	sm2.Save()
	if s2.HistoryLen() != 0 || len(s2.GetHistory(0)) != 0 {
		t.Fatalf("expected empty history after clear, len=%d", s2.HistoryLen())
	}
}

func TestMarkInterruptedReadsDiskFoldedHistory(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "beta_deadbeef.json")
	sm := NewSessionManager(storePath)
	s := sm.GetOrCreateActive("chat:interrupted")

	bigMsg := strings.Repeat("b", 24*1024)
	for i := 0; i < 3; i++ {
		s.AddHistory("user", fmt.Sprintf("user-ask-%d %s", i, bigMsg))
		s.AddHistory("assistant", fmt.Sprintf("reply-%d", i))
	}
	sm.Save()

	s.mu.Lock()
	if len(s.History) != 0 || s.histDiskCount != 6 {
		s.mu.Unlock()
		t.Fatalf("expected folded history (inMem=0, disk=6), got inMem=%d disk=%d", len(s.History), s.histDiskCount)
	}
	s.mu.Unlock()

	// Folding all entries to disk must not break markInterrupted().
	s.markInterrupted()
	if s.Interrupted == nil || !strings.HasPrefix(s.Interrupted.Ask, "user-ask-2 ") {
		t.Fatalf("markInterrupted after folding = %+v, want prefix user-ask-2", s.Interrupted)
	}

	// Reload into a fresh SessionManager and append only an assistant message in RAM.
	sm2 := NewSessionManager(storePath)
	s2 := sm2.GetOrCreateActive("chat:interrupted")
	s2.AddHistory("assistant", "tail-assistant-only")
	if s2.HistoryLen() != 7 {
		t.Fatalf("HistoryLen=%d, want 7", s2.HistoryLen())
	}
	s2.markInterrupted()
	if s2.Interrupted == nil || !strings.HasPrefix(s2.Interrupted.Ask, "user-ask-2 ") {
		t.Fatalf("markInterrupted with assistant-only RAM tail = %+v, want prefix user-ask-2", s2.Interrupted)
	}
}

func TestCompactDeliveredReport(t *testing.T) {
	largeOrig := strings.Repeat("O", 4096)

	// Undelivered report must keep all fields intact for retries.
	pending := &pendingReport{
		Key:             "k-pending",
		Body:            "body",
		Wake:            &TimerJob{ID: "w1", Prompt: "wake"},
		Authorization:   &AuthorizationTurn{},
		PendingDocument: "doc",
		Closure:         &goalReceipt{goalDecision: goalDecision{Result: "final"}, Board: 10, Original: largeOrig, Report: "final report"},
	}
	compactDeliveredReport(pending, map[int]bool{})
	if pending.Wake == nil || pending.Authorization == nil || pending.PendingDocument == "" || pending.Closure.Original == "" {
		t.Fatalf("undelivered report should not be compacted: %+v", pending)
	}

	// Delivered report with GoalPending=true must also keep Closure.Original until goal finishes.
	goalPending := &pendingReport{
		Key:             "k-goal-pending",
		Body:            "body",
		DeliveredAt:     time.Now(),
		GoalPending:     true,
		Wake:            &TimerJob{ID: "w2", Prompt: "wake"},
		PendingDocument: "doc",
		Closure:         &goalReceipt{goalDecision: goalDecision{Result: "final"}, Board: 10, Original: largeOrig, Report: "final report"},
	}
	compactDeliveredReport(goalPending, map[int]bool{})
	if goalPending.Closure.Original == "" || goalPending.Wake == nil {
		t.Fatalf("GoalPending report should not be compacted: %+v", goalPending)
	}

	// Delivered final report compacts heavy pre-delivery fields while keeping visible summary fields.
	done := &pendingReport{
		Key:             "k-done",
		Body:            "visible body",
		Headline:        "visible headline",
		Verdict:         "ok",
		DeliveredAt:     time.Now(),
		GoalPending:     false,
		Wake:            &TimerJob{ID: "w3", Prompt: "wake"},
		Authorization:   &AuthorizationTurn{},
		PendingDocument: "doc",
		Closure:         &goalReceipt{goalDecision: goalDecision{Result: "final"}, Board: 10, Original: largeOrig, Report: "final report"},
	}
	compactDeliveredReport(done, map[int]bool{10: true})
	if done.Wake != nil || done.Authorization != nil || done.PendingDocument != "" || done.Closure.Original != "" {
		t.Fatalf("delivered final report was not compacted: %+v", done)
	}
	if done.Body != "visible body" || done.Headline != "visible headline" || done.Verdict != "ok" || done.Closure.Report != "final report" {
		t.Fatalf("delivered report lost visible fields: %+v", done)
	}

	// Delivered batch stage proof keeps Closure.Original while parent goal is open (or when openBoards is nil).
	stageOpen := &pendingReport{
		Key:             "k-stage-open",
		Kind:            team.ExitKindReport,
		Batch:           true,
		DeliveredAt:     time.Now(),
		Wake:            &TimerJob{ID: "w4", Prompt: "wake"},
		PendingDocument: "doc",
		Closure:         &goalReceipt{goalDecision: goalDecision{Result: "stage"}, Board: 42, Original: largeOrig, Report: "k-stage-open"},
	}
	compactDeliveredReport(stageOpen, map[int]bool{42: true})
	if stageOpen.Wake != nil || stageOpen.PendingDocument != "" {
		t.Fatalf("stage proof should still clear Wake/PendingDocument: %+v", stageOpen)
	}
	if stageOpen.Closure.Original != largeOrig {
		t.Fatalf("active stage proof must preserve Closure.Original for split-step recovery")
	}

	stageFailSafe := &pendingReport{
		Key:         "k-stage-failsafe",
		Kind:        team.ExitKindReport,
		Batch:       true,
		DeliveredAt: time.Now(),
		Closure:     &goalReceipt{goalDecision: goalDecision{Result: "stage"}, Board: 42, Original: largeOrig, Report: "k-stage-failsafe"},
	}
	compactDeliveredReport(stageFailSafe, nil)
	if stageFailSafe.Closure.Original != largeOrig {
		t.Fatalf("stage proof must preserve Closure.Original when openBoards is nil")
	}

	// Once parent goal is closed (not in openBoards), stage proof Closure.Original is compacted.
	stageClosed := &pendingReport{
		Key:         "k-stage-closed",
		Kind:        team.ExitKindReport,
		Batch:       true,
		DeliveredAt: time.Now(),
		Closure:     &goalReceipt{goalDecision: goalDecision{Result: "stage"}, Board: 99, Original: largeOrig, Report: "k-stage-closed"},
	}
	compactDeliveredReport(stageClosed, map[int]bool{42: true})
	if stageClosed.Closure.Original != "" {
		t.Fatalf("closed-goal stage proof should compact Closure.Original, got len=%d", len(stageClosed.Closure.Original))
	}
}

func TestResetActiveSessionAndDropEmptyRespectDiskFoldedHistory(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "sessions.json")
	sm := NewSessionManager(storePath)

	s := sm.GetOrCreateActive("u1")
	big := strings.Repeat("h", 40*1024)
	s.AddHistory("user", big)
	s.AddHistory("assistant", big)
	sm.Save()

	smReloaded := NewSessionManager(storePath)
	reloaded := smReloaded.GetOrCreateActive("u1")
	if reloaded.HistoryLen() != 2 || len(reloaded.History) != 0 {
		t.Fatalf("expected disk-folded history (disk=2, mem=0), got total=%d mem=%d", reloaded.HistoryLen(), len(reloaded.History))
	}

	smReloaded.mu.Lock()
	dropped := smReloaded.dropEmptySessionLocked(reloaded)
	smReloaded.mu.Unlock()
	if dropped {
		t.Fatalf("dropEmptySessionLocked must not drop a session with disk-folded history")
	}

	if _, ok := smReloaded.resetActiveSession("u1", reloaded, "", true, true); !ok {
		t.Fatalf("resetActiveSession failed")
	}
	if reloaded.HistoryLen() != 0 {
		t.Fatalf("resetActiveSession should clear disk-folded history metadata, got %d", reloaded.HistoryLen())
	}
}

func TestSessionRolesIncludesTopLevelPastAgentIDs(t *testing.T) {
	dataDir := t.TempDir()
	sessDir := filepath.Join(dataDir, "sessions")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"past_agent_session_ids":["past-top-1"],"sessions":{"s1":{"agent_session_id":"cur-1","past_agent_session_ids":["past-inner-1"]}}}`
	if err := os.WriteFile(filepath.Join(sessDir, "alpha_0.json"), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	roles := SessionRoles(dataDir)
	for _, id := range []string{"past-top-1", "cur-1", "past-inner-1"} {
		if roles[id] != "alpha" {
			t.Fatalf("roles[%q] = %q, want %q", id, roles[id], "alpha")
		}
	}
}
