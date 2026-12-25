package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func forumTestStore(t *testing.T) (*CronStore, string) {
	t.Helper()
	wiki := fakeWiki(t, "")
	if err := os.WriteFile(filepath.Join(wiki, mainWikiMark), []byte("gone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewCronStore(filepath.Join(t.TempDir(), "data with spaces"))
	if err != nil {
		t.Fatal(err)
	}
	return store, wiki
}

func TestForumNightWithoutEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake interpreter uses sh")
	}
	store, wiki := forumTestStore(t)
	root := store.forumDataDir()
	stubPythonEnv(t)
	py := filepath.Join(root, "test interpreter")
	if err := os.WriteFile(py, []byte(`#!/bin/sh
set -eu
test "$1 $2 $3" = "-X utf8 -I"
test "$4" = "$BOTHOUSE_DATA_DIR/gate/score_night.py"
test "$MEMVOTE_DIR" = "$BOTHOUSE_DATA_DIR/gate"
printf '%s\n' "$GATE_WIKI" >> "$BOTHOUSE_DATA_DIR/ran"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	pathPython312 = func() string { return py }
	cs := NewCronScheduler(store)
	cs.UseNextClock(newTestNextClock(t))
	defer cs.Stop()
	if err := cs.Start(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if added, err := AddForumCronJob(CronOfScheduler(cs)); err != nil || added != want {
			t.Fatalf("added=%v err=%v", added, err)
		}
	}
	job := store.List()[0]
	if !job.isForumNight() || cs.NextRun(job.ID).IsZero() {
		t.Fatalf("new job: %+v", job)
	}
	cs.runTick(job.ID, cs.entries[job.ID], cs.NextRun(job.ID))
	if got := store.Get(job.ID); got.LastRun.IsZero() || got.LastError != "" {
		t.Fatalf("scheduled run: %+v", got)
	}
	if err := cs.RunJobNow(job.ID); err != nil {
		t.Fatal(err)
	}
	cs.runs.Wait()
	if b, err := os.ReadFile(filepath.Join(root, "ran")); err != nil || string(b) != strings.Repeat(wiki+"\n", 2) {
		t.Fatalf("runs: %q err=%v last=%+v", b, err, store.Get(job.ID))
	}
	if err := os.WriteFile(py, []byte("#!/bin/sh\necho failed >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cs.runJob(store.Get(job.ID), false)
	if got := store.Get(job.ID); got.FailStreak != 1 || !strings.Contains(got.LastError, "failed") {
		t.Fatalf("failure was not recorded: %+v", got)
	}
}

func TestForumNightUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name, last, suffix               string
		enabled, wantEnabled, wantSystem bool
	}{
		{"missing", `project "gone" not found`, "", false, true, true},
		{"active", "", "", true, true, true},
		{"paused", "", "", false, false, true},
		{"other failure", "exit status 1", "", false, false, true},
		{"custom shell", `project "gone" not found`, " && echo other", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, wiki := forumTestStore(t)
			root := store.forumDataDir()
			script := filepath.Join(root, "gate", "score_night.py")
			j := &CronJob{ID: "old", Project: "gone", SessionKey: "discord:abc", Mute: true, Enabled: tc.enabled,
				Description: forumCronDesc, CronExpr: "30 5 * * *", LastError: tc.last,
				Exec: oldForumCommand("gone", wiki, script, "/old python") + tc.suffix}
			if tc.last != "" {
				j.FailStreak = 9
			}
			if err := store.Add(j); err != nil {
				t.Fatal(err)
			}
			cs := NewCronScheduler(store)
			cs.UseNextClock(newTestNextClock(t))
			defer cs.Stop()
			if err := cs.Start(); err != nil {
				t.Fatal(err)
			}
			reloaded, err := NewCronStore(root)
			if err != nil {
				t.Fatal(err)
			}
			got := reloaded.Get("old")
			if got == nil || got.isForumNight() != tc.wantSystem || got.Enabled != tc.wantEnabled ||
				got.LastError != tc.last || cs.NextRun("old").IsZero() == tc.wantEnabled {
				t.Fatalf("after upgrade: %+v", got)
			}
			if !tc.wantSystem {
				if err := cs.RunJobNow("old"); !errors.Is(err, ErrCronProjectNotFound) {
					t.Fatalf("ordinary job lost project validation: %v", err)
				}
			}
			if tc.name == "missing" {
				if err := cs.DisableJob("old"); err != nil {
					t.Fatal(err)
				}
				if err := store.migrateForumNight(); err != nil || store.Get("old").Enabled {
					t.Fatalf("second startup undid pause: %v", err)
				}
			}
		})
	}
}

func TestForumNightWizardSocket(t *testing.T) {
	store, _ := forumTestStore(t)
	cs := NewCronScheduler(store)
	defer cs.Stop()
	api := &APIServer{cron: cs, engines: map[string]*Engine{"only": nil}}
	payload, err := json.Marshal(CronAddRequest{SessionKey: forumNightSession, Exec: forumNightExec,
		Description: forumCronDesc, Mute: true, CronExpr: "30 5 * * *"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	api.handleCronAdd(rec, httptest.NewRequest(http.MethodPost, "/cron/add", bytes.NewReader(payload)))
	if rec.Code != http.StatusOK || !store.List()[0].isForumNight() {
		t.Fatalf("socket add: %d %s", rec.Code, rec.Body.String())
	}
}
