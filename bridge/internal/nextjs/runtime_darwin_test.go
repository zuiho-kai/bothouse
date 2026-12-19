//go:build darwin && cgo

package nextjs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunSandboxed(m)) }

func TestDurableStatements(t *testing.T) {
	const script = `(() => {
        const db = nativeDB
        db.exec("CREATE TABLE IF NOT EXISTS items(k INTEGER PRIMARY KEY, label TEXT NOT NULL, note TEXT) STRICT")
        const insert = db.prepare("INSERT INTO items VALUES (?, ?, ?)")
        const read = db.prepare("SELECT * FROM items WHERE k >= $k")
        const settings = db.prepare("SELECT journal_mode, synchronous, fullfsync, checkpoint_fullfsync, " +
            "journal_size_limit FROM pragma_journal_mode, pragma_synchronous, " +
            "pragma_fullfsync, pragma_checkpoint_fullfsync, pragma_journal_size_limit")
        const checkpoint = db.prepare("PRAGMA wal_autocheckpoint")
        return raw => {
            const req = JSON.parse(raw)
            if (req) {
                db.exec('BEGIN IMMEDIATE')
                const out = insert.run(1, req, null)
                if (out.changes !== 1 || out.lastInsertRowid !== 1) throw Error()
                insert.run(2, '', 'empty')
                db.exec('COMMIT')
            }
            const rows = read.all({k:1})
            if (read.get({k:3}) !== undefined || read.get({k:2}).label !== '') throw Error()
            return JSON.stringify({rows, hash:nativeSHA256(rows[0].label), uuid:nativeUUID(), ...settings.get(), ...checkpoint.get()})
        }
    })()`
	path := filepath.Join(t.TempDir(), "native.sqlite")
	const label = "\ufeff测试 🍀\x00'？"
	in, _ := json.Marshal(label)
	sha := sha256.Sum256([]byte(label))
	for _, request := range [][]byte{in, []byte("null")} {
		r, err := Open(path, []byte(script))
		if err != nil {
			t.Fatal(err)
		}
		reply, err := r.Call(request)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Rows []struct {
				Label string
				Note  *string
			}
			Hash, UUID          string
			Journal             string `json:"journal_mode"`
			Synchronous         int
			FullFSync           int
			CheckpointFullFSync int `json:"checkpoint_fullfsync"`
			JournalSizeLimit    int `json:"journal_size_limit"`
			AutoCheckpoint      int `json:"wal_autocheckpoint"`
		}
		if err := json.Unmarshal(reply, &out); err != nil {
			t.Fatal(err)
		}
		if out.Journal != "wal" || out.Synchronous != 2 || out.FullFSync != 0 || out.CheckpointFullFSync != 0 ||
			out.JournalSizeLimit != -1 || out.AutoCheckpoint != 1000 {
			t.Fatalf("SQLite policy differs from Node 24: %s", reply)
		}
		if out.Hash != hex.EncodeToString(sha[:]) || len(out.UUID) != 36 {
			t.Fatalf("bad result %s", reply)
		}
		if len(out.Rows) != 2 || out.Rows[0].Label != label || out.Rows[0].Note != nil {
			t.Fatalf("bad row %s", reply)
		}
		if _, err = r.Call(in); err == nil {
			t.Fatal("expected duplicate key failure")
		}
		if _, err = r.Call([]byte("null")); err != nil {
			t.Fatalf("failed transaction did not roll back: %v", err)
		}
		r.Close()
		if _, err = r.Call(in); err == nil {
			t.Fatal("closed runtime accepted a call")
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("database permissions: %v %v", info, err)
	}
}

func TestDispatch(t *testing.T) {
	if r, err := Open(":memory:", []byte("throw Error('load')")); err == nil {
		r.Close()
		t.Fatal("bad script accepted")
	}
	if r, err := Open(":memory:", []byte("throw Object.create(null)")); err == nil {
		r.Close()
		t.Fatal("accepted a failed startup when the exception could not be converted to text")
	}
	r, err := Open(":memory:", []byte("globalThis.nextDispatch = JSON.stringify; void 0"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := r.Call([]byte("ok")); err != nil || string(got) != "\"ok\"" {
		t.Fatalf("%s %v", got, err)
	}
}

func TestSharedRuntime(t *testing.T) {
	r, err := Open(":memory:", []byte(`(() => {
        nativeDB.exec("CREATE TABLE counter(id INTEGER PRIMARY KEY)")
        const add = nativeDB.prepare("INSERT INTO counter DEFAULT VALUES")
        const count = nativeDB.prepare("SELECT count(*) AS n FROM counter")
        return raw => {
            if (raw === "true") add.run()
            return JSON.stringify(count.get().n)
        }
    })()`))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if _, err := r.Call([]byte("true")); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, err := r.Call([]byte("false")); err != nil || string(got) != "64" {
		t.Fatalf("shared count %s, error %v", got, err)
	}
}
