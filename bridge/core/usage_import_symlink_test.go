package core

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsageImportDanglingSymlinkSkipsOnceAndRecovers(t *testing.T) {
	dataDir, home := t.TempDir(), t.TempDir()
	writeSessionStore(t, dataDir, "worker_0f1e2d3c.json", codexSID)

	targetDir := t.TempDir()
	targetFile := filepath.Join(targetDir, "rollout-target.jsonl")
	linkPath := filepath.Join(home, "sessions", "2026", "10", "24", "rollout-2026-10-24T08-50-46-"+codexSID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetFile, linkPath); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	ledger := NewUsageLedger(dataDir, nil)
	im := NewUsageImporter(dataDir, ledger, CodexUsageSource{Home: home})

	for i := 0; i < 3; i++ {
		if err := im.Sync(); err != nil {
			t.Fatalf("sync #%d returned error for dangling symlink: %v", i+1, err)
		}
	}
	if got := strings.Count(logBuf.String(), "dangling symlink"); got != 1 {
		t.Fatalf("dangling symlink warning count = %d, want 1; logs:\n%s", got, logBuf.String())
	}

	// Restore the symlink target and confirm the file is automatically re-included.
	writeLines(t, targetFile, codexTurnCtx, codexTokenOne)
	if err := im.Sync(); err != nil {
		t.Fatalf("sync after target recovery failed: %v", err)
	}
	rows := usageRows(t, ledger, "roles")
	if len(rows) != 1 || rows[0].Role != "worker" || rows[0].Input != 38847 {
		t.Fatalf("recovered import rows = %+v, want worker with input 38847", rows)
	}
}
