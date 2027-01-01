package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupUsagePerfFixtures(tb testing.TB, dshSlugs, dshPerSlug, codexDays, codexPerDay, claudeProjs, claudePerProj int) (dataDir, dshHome, codexHome, claudeDir, activeDSH, activeCodex, activeClaude string) {
	tb.Helper()
	dataDir = tb.TempDir()
	dshHome = tb.TempDir()
	codexHome = tb.TempDir()
	claudeDir = tb.TempDir()

	// DSH sessions
	for s := 0; s < dshSlugs; s++ {
		slug := fmt.Sprintf("slug-%02d", s)
		for i := 0; i < dshPerSlug; i++ {
			sid := fmt.Sprintf("dsh-%02d-%04d", s, i)
			if s == 0 && i == 0 {
				activeDSH = sid
			}
			p := filepath.Join(dshHome, "sessions", slug, sid, "session.v4.jsonl")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				tb.Fatal(err)
			}
			content := fmt.Sprintf(`{"type":"session","id":%q,"parentSession":""}`+"\n"+
				`{"type":"assistant/message","time":1798700000000,"data":{"message":{"id":"m1","source":{"model":"claude-opus-5-5"}},"usage":{"inputTokens":100,"outputTokens":20,"cacheReadTokens":0,"cacheWriteTokens":0}}}`+"\n", sid)
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				tb.Fatal(err)
			}
		}
	}

	// Codex sessions
	for d := 0; d < codexDays; d++ {
		dayDir := filepath.Join(codexHome, "sessions", "2026", "10", fmt.Sprintf("%02d", d+1))
		if err := os.MkdirAll(dayDir, 0o700); err != nil {
			tb.Fatal(err)
		}
		for i := 0; i < codexPerDay; i++ {
			sid := fmt.Sprintf("01a16d1a-ecfa-7d41-%04d-%012d", d, i)
			if d == 0 && i == 0 {
				activeCodex = sid
			}
			p := filepath.Join(dayDir, "rollout-2026-10-01T00-00-00-"+sid+".jsonl")
			if err := os.WriteFile(p, []byte(codexTurnCtx+"\n"+codexTokenOne+"\n"), 0o600); err != nil {
				tb.Fatal(err)
			}
		}
	}

	// ClaudeCode sessions
	for pr := 0; pr < claudeProjs; pr++ {
		projDir := filepath.Join(claudeDir, fmt.Sprintf("-tmp-proj-%02d", pr))
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			tb.Fatal(err)
		}
		for i := 0; i < claudePerProj; i++ {
			sid := fmt.Sprintf("d52451e4-5186-497b-%04d-%012d", pr, i)
			if pr == 0 && i == 0 {
				activeClaude = sid
			}
			p := filepath.Join(projDir, sid+".jsonl")
			if err := os.WriteFile(p, []byte(claudeLine1+"\n"), 0o600); err != nil {
				tb.Fatal(err)
			}
		}
	}

	// Bridge session store owning the 3 active sessions
	if err := os.MkdirAll(filepath.Join(dataDir, "sessions"), 0o700); err != nil {
		tb.Fatal(err)
	}
	sessJSON := fmt.Sprintf(`{"sessions":{"s1":{"agent_session_id":%q},"s2":{"agent_session_id":%q},"s3":{"agent_session_id":%q}}}`, activeDSH, activeCodex, activeClaude)
	if err := os.WriteFile(filepath.Join(dataDir, "sessions", "worker_a1b2c3d4.json"), []byte(sessJSON), 0o600); err != nil {
		tb.Fatal(err)
	}
	return
}

// TestTurnSpendMeterAvoidsFullDirectoryGlob verifies that turnSpendMeter.read
// with a known session id does not scan every session directory on each tick.
func TestTurnSpendMeterAvoidsFullDirectoryGlob(t *testing.T) {
	_, dshHome, codexHome, claudeDir, activeDSH, activeCodex, activeClaude := setupUsagePerfFixtures(t, 15, 15, 10, 15, 5, 30)
	sources := []UsageLogSource{
		&DSHUsageSource{Homes: []string{dshHome}},
		CodexUsageSource{Home: codexHome},
		ClaudeCodeUsageSource{Dir: claudeDir},
	}
	cfg := &turnSpendSetup{
		sources: sources,
		prices:  UsagePricesWithDefaults(nil),
		caps:    TurnSpendCaps{Workspace: 10},
	}
	meter := newTurnSpendMeter(cfg, time.Now().Add(-time.Hour))
	ids := map[string]bool{activeClaude: true}
	meter.read(ids, true)

	avgBytes := measureAllocBytes(20, func() {
		meter.read(ids, false)
	})
	// Full glob across 225 DSH + 150 Codex + 150 Claude files allocates > 400 KiB/call.
	if avgBytes > 64<<10 {
		t.Errorf("turnSpendMeter.read allocated %d B/call for 1 session across 525 files (want <= 64 KiB)", avgBytes)
	}

	// Verify newly appended usage for DSH subagent, Claude subagent, and Codex is still picked up.
	dshSubDir := filepath.Join(dshHome, "sessions", "slug-00", "dsh-sub-001")
	if err := os.MkdirAll(dshSubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nowMS := time.Now().UnixMilli()
	dshSubLog := filepath.Join(dshSubDir, "session.v4.jsonl")
	subContent := fmt.Sprintf(`{"type":"session","id":"dsh-sub-001","parentSession":%q}`+"\n"+
		`{"type":"assistant/message","time":%d,"data":{"message":{"id":"m-sub","source":{"model":"claude-opus-5-5"}},"usage":{"inputTokens":100000,"outputTokens":10000,"cacheReadTokens":0,"cacheWriteTokens":0}}}`+"\n", activeDSH, nowMS)
	if err := os.WriteFile(dshSubLog, []byte(subContent), 0o600); err != nil {
		t.Fatal(err)
	}

	dshMeter := newTurnSpendMeter(cfg, time.Now().Add(-time.Minute))
	got := dshMeter.read(map[string]bool{activeDSH: true}, false)
	if got <= 0 {
		t.Fatalf("expected DSH subagent spend > 0, got %v", got)
	}

	claudeSub := filepath.Join(claudeDir, "-tmp-proj-00", activeClaude, "subagents", "agent-sub1.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeSub), 0o700); err != nil {
		t.Fatal(err)
	}
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	claudeSubLine := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":"msg_sub_1","model":"claude-opus-5-5","usage":{"input_tokens":100000,"output_tokens":10000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`+"\n", nowISO)
	if err := os.WriteFile(claudeSub, []byte(claudeSubLine), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeMeter := newTurnSpendMeter(cfg, time.Now().Add(-time.Minute))
	if gotClaude := claudeMeter.read(map[string]bool{activeClaude: true}, false); gotClaude <= 0 {
		t.Fatalf("expected Claude subagent spend > 0, got %v", gotClaude)
	}

	codexLog := filepath.Join(codexHome, "sessions", "2026", "10", "01", "rollout-2026-10-01T00-00-00-"+activeCodex+".jsonl")
	codexNewLine := fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":200000,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":5000,"total_tokens":205000},"last_token_usage":{"input_tokens":100000,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":2000,"total_tokens":102000}}}}`+"\n", nowISO)
	f, err := os.OpenFile(codexLog, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(codexNewLine)
	_ = f.Close()
	codexMeter := newTurnSpendMeter(cfg, time.Now().Add(-time.Minute))
	if gotCodex := codexMeter.read(map[string]bool{activeCodex: true}, false); gotCodex <= 0 {
		t.Fatalf("expected Codex spend > 0, got %v", gotCodex)
	}
}

// TestUsageImporterSyncSkipsRescanWhenUnchanged verifies that UsageImporter.Sync
// avoids full directory globs and redundant state rewrites when nothing changed,
// while still importing new files and appended lines immediately.
func TestUsageImporterSyncSkipsRescanWhenUnchanged(t *testing.T) {
	dataDir, dshHome, codexHome, claudeDir, _, _, activeClaude := setupUsagePerfFixtures(t, 15, 15, 10, 15, 5, 30)
	ledger := NewUsageLedger(dataDir, nil)
	im := NewUsageImporter(dataDir, ledger,
		&DSHUsageSource{Homes: []string{dshHome}},
		CodexUsageSource{Home: codexHome},
		ClaudeCodeUsageSource{Dir: claudeDir},
	)
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	avgBytes := measureAllocBytes(15, func() {
		if err := im.Sync(); err != nil {
			t.Fatal(err)
		}
	})
	if avgBytes > 96<<10 {
		t.Errorf("steady UsageImporter.Sync() allocated %d B/call across 525 unchanged files (want <= 96 KiB)", avgBytes)
	}

	// Verify appending to an existing file and adding a new session file are still picked up.
	claudeLog := filepath.Join(claudeDir, "-tmp-proj-00", activeClaude+".jsonl")
	writeLines(t, claudeLog, claudeLine2)
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	rows := usageRows(t, ledger, "models")
	foundNew := false
	for _, r := range rows {
		if r.Model == "claude-opus-5-5" && r.Responses >= 2 {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("appended claude line not imported after cached sync: %+v", rows)
	}
}

// TestUsageSourcesConcurrentCacheSafety exercises cached Files() and
// FilesForSessions() across concurrent callers.
func TestUsageSourcesConcurrentCacheSafety(t *testing.T) {
	_, dshHome, codexHome, claudeDir, activeDSH, activeCodex, activeClaude := setupUsagePerfFixtures(t, 4, 5, 3, 4, 2, 5)
	dshSrc := &DSHUsageSource{Homes: []string{dshHome}}
	codexSrc := CodexUsageSource{Home: codexHome}
	claudeSrc := ClaudeCodeUsageSource{Dir: claudeDir}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if _, err := dshSrc.Files(); err != nil {
					t.Errorf("dsh Files: %v", err)
				}
				if _, err := dshSrc.FilesForSessions(map[string]bool{activeDSH: true}); err != nil {
					t.Errorf("dsh FilesForSessions: %v", err)
				}
				if _, err := codexSrc.Files(); err != nil {
					t.Errorf("codex Files: %v", err)
				}
				if _, err := codexSrc.FilesForSessions(map[string]bool{activeCodex: true}); err != nil {
					t.Errorf("codex FilesForSessions: %v", err)
				}
				if _, err := claudeSrc.Files(); err != nil {
					t.Errorf("claude Files: %v", err)
				}
				if _, err := claudeSrc.FilesForSessions(map[string]bool{activeClaude: true}); err != nil {
					t.Errorf("claude FilesForSessions: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}

// TestUsageCacheInvalidationEdgeCases verifies cache invalidation across
// interleaved Files()/FilesForSessions() calls and alternate log filenames.
func TestUsageCacheInvalidationEdgeCases(t *testing.T) {
	// 1. Deleting a Claude project between Files() and FilesForSessions() must
	// still invalidate the next Files() call.
	claudeDir := t.TempDir()
	projDir := filepath.Join(claudeDir, "-tmp-proj-del")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sid := "d52451e4-5186-497b-9999-000000000001"
	logPath := filepath.Join(projDir, sid+".jsonl")
	if err := os.WriteFile(logPath, []byte(claudeLine1+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeSrc := ClaudeCodeUsageSource{Dir: claudeDir}
	if files, err := claudeSrc.Files(); err != nil || len(files) != 1 {
		t.Fatalf("initial claude Files() = %v, %v", files, err)
	}
	if err := os.RemoveAll(projDir); err != nil {
		t.Fatal(err)
	}
	if _, err := claudeSrc.FilesForSessions(map[string]bool{sid: true}); err != nil {
		t.Fatalf("FilesForSessions after delete: %v", err)
	}
	if files, err := claudeSrc.Files(); err != nil || len(files) != 0 {
		t.Fatalf("expected 0 claude files after project removal + locator call, got %v, %v", files, err)
	}

	// 2. Active DSH session gaining an alternate compression log filename must be
	// discovered by FilesForSessions(), and removal must drop the vanished path.
	dshHome := t.TempDir()
	sessDir := filepath.Join(dshHome, "sessions", "slug-00", "dsh-alt-001")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	plainLog := filepath.Join(sessDir, "session.v4.jsonl")
	if err := os.WriteFile(plainLog, []byte(`{"type":"session","id":"dsh-alt-001","parentSession":""}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dshSrc := &DSHUsageSource{Homes: []string{dshHome}}
	ids := map[string]bool{"dsh-alt-001": true}
	if files, err := dshSrc.FilesForSessions(ids); err != nil || len(files) != 1 {
		t.Fatalf("initial dsh FilesForSessions = %v, %v", files, err)
	}
	zstdLog := filepath.Join(sessDir, "session.v4.jsonl.zstd")
	if err := os.WriteFile(zstdLog, []byte("stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	if files, err := dshSrc.FilesForSessions(ids); err != nil || len(files) != 2 {
		t.Fatalf("expected 2 dsh logs after adding .zstd alongside plain log, got %v, %v", files, err)
	}
	if err := os.Remove(plainLog); err != nil {
		t.Fatal(err)
	}
	if files, err := dshSrc.FilesForSessions(ids); err != nil || len(files) != 1 || files[0] != zstdLog {
		t.Fatalf("expected only .zstd log after removing plain log, got %v, %v", files, err)
	}
}

func BenchmarkTurnSpendMeterReadUnchanged(b *testing.B) {
	_, dshHome, codexHome, claudeDir, _, _, activeClaude := setupUsagePerfFixtures(b, 15, 15, 10, 15, 5, 30)
	cfg := &turnSpendSetup{
		sources: []UsageLogSource{
			&DSHUsageSource{Homes: []string{dshHome}},
			CodexUsageSource{Home: codexHome},
			ClaudeCodeUsageSource{Dir: claudeDir},
		},
		prices: UsagePricesWithDefaults(nil),
		caps:   TurnSpendCaps{Workspace: 10},
	}
	meter := newTurnSpendMeter(cfg, time.Now().Add(-time.Hour))
	ids := map[string]bool{activeClaude: true}
	meter.read(ids, true)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		meter.read(ids, false)
	}
}

func BenchmarkUsageImporterSyncUnchanged(b *testing.B) {
	dataDir, dshHome, codexHome, claudeDir, _, _, _ := setupUsagePerfFixtures(b, 15, 15, 10, 15, 5, 30)
	ledger := NewUsageLedger(dataDir, nil)
	im := NewUsageImporter(dataDir, ledger,
		&DSHUsageSource{Homes: []string{dshHome}},
		CodexUsageSource{Home: codexHome},
		ClaudeCodeUsageSource{Dir: claudeDir},
	)
	if err := im.Sync(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := im.Sync(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestUsageImportDotProject(t *testing.T) {
	data, projects := t.TempDir(), t.TempDir()
	writeSessionStore(t, data, ".worker_12345678.json", claudeSID)
	writeLines(t, filepath.Join(projects, "project", claudeSID+".jsonl"), claudeLine1)
	ledger := NewUsageLedger(data, nil)
	if err := NewUsageImporter(data, ledger, ClaudeCodeUsageSource{Dir: projects}).Sync(); err != nil {
		t.Fatal(err)
	}
	if rows := usageRows(t, ledger, "roles"); len(rows) != 1 || rows[0].Role != ".worker" {
		t.Fatalf("dot project not imported: %+v", rows)
	}
}

func TestUsageImportDSHCompressionSwitch(t *testing.T) {
	data, home := t.TempDir(), t.TempDir()
	writeSessionStore(t, data, "worker_12345678.json", dshSID)
	compressed := dshLog(home, dshSubSID)
	plain := filepath.Join(filepath.Dir(compressed), "session.v4.jsonl")
	writeLines(t, plain, dshSubHdr, dshMsg1)
	ledger := NewUsageLedger(data, nil)
	src := &DSHUsageSource{Homes: []string{home}}
	im := NewUsageImporter(data, ledger, src)
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	appendFrame(t, compressed, dshSubHdr+"\n"+dshMsg2+"\n")
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	if rows := usageRows(t, ledger, "roles"); len(rows) != 1 || rows[0].Responses != 2 {
		t.Errorf("missed subagent log: %+v", rows)
	}
	if files, err := src.FilesForSessions(map[string]bool{dshSID: true}); err != nil || len(files) != 2 {
		t.Errorf("missing parent log must not hide child: %v %v", files, err)
	}
	if err := os.Rename(plain, plain+".old"); err != nil {
		t.Fatal(err)
	}
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
}

func TestUsageImportEqualSizeReplacement(t *testing.T) {
	data, projects := t.TempDir(), t.TempDir()
	writeSessionStore(t, data, "worker_12345678.json", claudeSID)
	log := filepath.Join(projects, "project", claudeSID+".jsonl")
	writeLines(t, log, claudeLine2)
	ledger := NewUsageLedger(data, nil)
	im := NewUsageImporter(data, ledger, ClaudeCodeUsageSource{Dir: projects})
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(claudeLine2, "msg_2", "msg_3", 1)
	if err := AtomicWriteFile(log, []byte(next+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	if rows := usageRows(t, ledger, "roles"); len(rows) != 1 || rows[0].Responses != 2 {
		t.Fatalf("missed replacement: %+v", rows)
	}
}

func TestUsageCodexLocatorNewDayAndArchive(t *testing.T) {
	src := CodexUsageSource{Home: t.TempDir()}
	ids := map[string]bool{codexSID: true}
	year := filepath.Join(src.Home, "sessions", "2026")
	writeLines(t, filepath.Join(year, "10", "01", "rollout-other.jsonl"), codexTurnCtx)
	if files, err := src.FilesForSessions(ids); err != nil || len(files) != 0 {
		t.Fatalf("initial files: %v %v", files, err)
	}
	name := "rollout-x-" + codexSID + ".jsonl"
	path := filepath.Join(year, "10", "02", name)
	writeLines(t, path, codexTurnCtx, codexTokenOne)
	if files, err := src.FilesForSessions(ids); err != nil || len(files) != 1 || files[0] != path {
		t.Fatalf("new day: %v %v", files, err)
	}
	archive := filepath.Join(src.Home, "archived_sessions", name)
	if err := os.MkdirAll(filepath.Dir(archive), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, archive); err != nil {
		t.Fatal(err)
	}
	if files, err := src.FilesForSessions(ids); err != nil || len(files) != 1 || files[0] != archive {
		t.Fatalf("archive: %v %v", files, err)
	}
}
