package devin

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func seedDevinSessions(tb testing.TB, count int) string {
	tb.Helper()
	cliDir := tb.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(cliDir, devinDBFile))
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, model TEXT)`,
		`CREATE TABLE message_nodes (row_id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT NOT NULL,
			node_id INTEGER NOT NULL, parent_node_id INTEGER, chat_message TEXT NOT NULL,
			created_at INTEGER NOT NULL, metadata TEXT)`,
	} {
		if _, err := db.Exec(q); err != nil {
			tb.Fatal(err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	for i := 0; i < count; i++ {
		sid := fmt.Sprintf("sess-%04d", i)
		if _, err := tx.Exec(`INSERT INTO sessions (id) VALUES (?)`, sid); err != nil {
			tb.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO message_nodes (session_id, node_id, chat_message, created_at) VALUES (?, 1, ?, ?)`,
			sid, devinRespB, devinDay); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return cliDir
}

func TestUsageLogDevinSteadyFilesAvoidsRequery(t *testing.T) {
	cliDir := seedDevinSessions(t, 200)
	src := &UsageLogSource{Dir: cliDir}

	files, err := src.Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 200 {
		t.Fatalf("initial Files() = %d, want 200", len(files))
	}

	var benchErr error
	res := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			got, err := src.Files()
			if err != nil || len(got) != 200 {
				benchErr = fmt.Errorf("Files() len=%d err=%v", len(got), err)
				b.Fatalf("%v", benchErr)
			}
		}
	})
	if benchErr != nil {
		t.Fatal(benchErr)
	}
	if res.AllocedBytesPerOp() > 16*1024 {
		t.Errorf("steady devin Files() over 200 sessions allocated %d B/op (want <= 16 KiB)", res.AllocedBytesPerOp())
	}
}

func BenchmarkUsageLogDevinFilesSteady(b *testing.B) {
	cliDir := seedDevinSessions(b, 200)
	src := &UsageLogSource{Dir: cliDir}
	if _, err := src.Files(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := src.Files()
		if err != nil || len(got) != 200 {
			b.Fatalf("Files() len=%d err=%v", len(got), err)
		}
	}
}

func TestUsageLogDevinLocatorWAL(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir)
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	addNode(t, db, devinSID, devinRespA1, devinDay)
	src := &UsageLogSource{Dir: dir}
	if files, err := src.Files(); err != nil || len(files) != 1 {
		t.Fatalf("initial files: %v, %v", files, err)
	}
	addNode(t, db, devinSIDUnown, devinOther, devinDay)
	files, err := src.FilesForSessions(map[string]bool{devinSIDUnown: true})
	if err != nil || len(files) != 1 || src.SessionID(files[0]) != devinSIDUnown {
		t.Fatalf("new WAL session: %v, %v", files, err)
	}
}
