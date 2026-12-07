package core

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// 2026-12-07 17:00 / 17:36: a cron run that fired while the bridge drained for a restart was
// held in the turn journal (the next process ran it), but the job reported "produced an empty
// response", posted a warning and woke the failure self-check. A held run is not a failure.
func TestCronJob_RestartHeldRunIsNotEmptyResponse(t *testing.T) {
	for _, mode := range []string{"", "new_per_run"} {
		t.Run("mode="+mode, func(t *testing.T) {
			sess := &capacityScriptSession{events: make(chan Event, 8), script: []string{"done"}}
			p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
			e := NewEngine("test", &resultAgent{session: sess}, []Platform{p}, "", LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.dataDir = t.TempDir()
			mark := RestartDrainPath(e.dataDir)
			if err := os.MkdirAll(filepath.Dir(mark), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(mark, []byte(strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)), 0o600); err != nil {
				t.Fatal(err)
			}

			err := e.ExecuteCronJob(&CronJob{ID: "60cc2f25", SessionKey: "test:c1", Prompt: "整点", SessionMode: mode})
			if err != nil {
				t.Fatalf("ExecuteCronJob() = %v, want nil for a run held for the restart", err)
			}
			if n := sess.sends(); n != 0 {
				t.Fatalf("sends = %d, want 0: a held run must not start the agent", n)
			}
			j := e.turnJournalStore()
			if j == nil {
				t.Fatal("no turn journal")
			}
			held := 0
			for _, en := range j.List() {
				if en.Held {
					held++
				}
			}
			if held != 1 {
				t.Fatalf("held journal entries = %d, want 1", held)
			}
		})
	}
}
