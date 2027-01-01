package antigravity

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func measureAllocBytesAgy(runs int, fn func()) uint64 {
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

func setupAgyBrainFixture(tb testing.TB, count int) (dir, activeSID string) {
	tb.Helper()
	dir = tb.TempDir()
	for i := 0; i < count; i++ {
		sid := fmt.Sprintf("11111111-2222-3333-4444-%012d", i)
		if i == 0 {
			activeSID = sid
		}
		p := agyTranscript(dir, sid)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			tb.Fatal(err)
		}
		line := agyResp1 + "\n"
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return dir, activeSID
}

// TestUsageLogAntigravitySteadyFilesAvoidsFullGlob verifies that calling Files()
// repeatedly when brain/ has not changed does not re-glob all brain directories.
func TestUsageLogAntigravitySteadyFilesAvoidsFullGlob(t *testing.T) {
	dir, _ := setupAgyBrainFixture(t, 400)
	src := &UsageLogSource{Dir: dir}

	files, err := src.Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 400 {
		t.Fatalf("got %d files, want 400", len(files))
	}

	avgBytes := measureAllocBytesAgy(20, func() {
		got, err := src.Files()
		if err != nil || len(got) != 400 {
			t.Fatalf("steady Files: len=%d err=%v", len(got), err)
		}
	})
	// Full glob over 400 brain dirs allocates > 300 KiB/call; cached steady read should be tiny.
	if avgBytes > 32<<10 {
		t.Errorf("steady Files() over 400 brain dirs allocated %d B/call (want <= 32 KiB)", avgBytes)
	}
}

// TestUsageLogAntigravityFilesCacheInvalidation verifies new brain dirs,
// delayed transcript creation inside an existing brain dir, and deletion are observed.
func TestUsageLogAntigravityFilesCacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	src := &UsageLogSource{Dir: dir}

	sid1 := "aaaaaaaa-1111-2222-3333-000000000001"
	sid2 := "aaaaaaaa-1111-2222-3333-000000000002"
	sid3 := "aaaaaaaa-1111-2222-3333-000000000003"
	appendLines(t, agyTranscript(dir, sid1), agyResp1)

	got, err := src.Files()
	if err != nil || len(got) != 1 {
		t.Fatalf("initial Files: %v err=%v", got, err)
	}

	// Create sid2 dir before its transcript.jsonl exists (pending brain dir).
	if err := os.MkdirAll(filepath.Join(dir, "brain", sid2), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err = src.Files()
	if err != nil || len(got) != 1 {
		t.Fatalf("pending dir Files: %v err=%v", got, err)
	}

	// Now create transcript.jsonl inside sid2 without touching brain/ mtime.
	appendLines(t, agyTranscript(dir, sid2), agyResp1)
	got, err = src.Files()
	if err != nil || len(got) != 2 {
		t.Fatalf("after transcript created in pending dir: %v err=%v", got, err)
	}

	// Add sid3 directly with transcript.jsonl.
	appendLines(t, agyTranscript(dir, sid3), agyResp1)
	got, err = src.Files()
	if err != nil || len(got) != 3 {
		t.Fatalf("after adding sid3: %v err=%v", got, err)
	}

	// Delete sid1 directory.
	if err := os.RemoveAll(filepath.Join(dir, "brain", sid1)); err != nil {
		t.Fatal(err)
	}
	got, err = src.Files()
	if err != nil || len(got) != 2 {
		t.Fatalf("after removing sid1: %v err=%v", got, err)
	}
}

// TestUsageLogAntigravityTurnSpendUsesDirectLookup verifies that UsageImporter
// and turn spend metering do not glob all brain directories when looking up
// specific active session IDs.
func TestUsageLogAntigravityTurnSpendUsesDirectLookup(t *testing.T) {
	dir, activeSID := setupAgyBrainFixture(t, 400)
	writeGenMetadata(t, dir, activeSID, genMeta(agyModelOne, 24556, 1320))
	src := &UsageLogSource{Dir: dir}
	dataDir := t.TempDir()
	appendLines(t, filepath.Join(dataDir, "sessions", "worker_12345678.json"),
		`{"sessions":{"s1":{"id":"s1","agent_session_id":"`+activeSID+`"}}}`)
	ledger := core.NewUsageLedger(dataDir, nil)
	im := core.NewUsageImporter(dataDir, ledger, src)
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	avgSync := measureAllocBytesAgy(10, func() {
		if err := im.Sync(); err != nil {
			t.Fatal(err)
		}
	})
	if avgSync > 64<<10 {
		t.Errorf("steady Sync() with 400 brain dirs allocated %d B/call (want <= 64 KiB)", avgSync)
	}
}

func BenchmarkUsageLogAntigravityFilesSteady(b *testing.B) {
	dir, _ := setupAgyBrainFixture(b, 500)
	src := &UsageLogSource{Dir: dir}
	if _, err := src.Files(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		files, err := src.Files()
		if err != nil || len(files) != 500 {
			b.Fatalf("len=%d err=%v", len(files), err)
		}
	}
}

func TestUsageImportMovedTranscript(t *testing.T) {
	dir, sid := setupAgyBrainFixture(t, 1)
	data := t.TempDir()
	appendLines(t, filepath.Join(data, "sessions", "worker_12345678.json"), `{"sessions":{"s1":{"agent_session_id":"`+sid+`"}}}`)
	src := &UsageLogSource{Dir: dir}
	im := core.NewUsageImporter(data, core.NewUsageLedger(data, nil), src)
	if err := im.Sync(); err != nil {
		t.Fatal(err)
	}
	path := agyTranscript(dir, sid)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := im.Sync(); err != nil {
		t.Fatalf("moved transcript: %v", err)
	}
}
