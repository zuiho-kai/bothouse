package core

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTurnLivenessDecisionTable(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	silent := now.Add(-turnLivenessSilentAfter - time.Second)
	for _, tc := range []struct {
		name string
		p    livenessProbe
		want bool
	}{
		{"silent ten minutes", livenessProbe{now: now, lastEvent: silent}, true},
		{"exactly ten minutes", livenessProbe{now: now, lastEvent: now.Add(-turnLivenessSilentAfter)}, true},
		{"event nine minutes ago", livenessProbe{now: now, lastEvent: now.Add(-9 * time.Minute)}, false},
		{"no event yet", livenessProbe{now: now}, false},
		{"tool open", livenessProbe{now: now, lastEvent: silent, toolsOpen: 1}, false},
		{"background run", livenessProbe{now: now, lastEvent: silent, bgRun: "r1"}, false},
		{"dispatched work", livenessProbe{now: now, lastEvent: silent, delegated: true}, false},
		{"pending self timer", livenessProbe{now: now, lastEvent: silent, timer: true}, false},
	} {
		if got := turnLooksStalled(tc.p); got != tc.want {
			t.Errorf("%s: turnLooksStalled = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// captureLivenessLog sends the default logger to a buffer for the test.
func captureLivenessLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

func TestTurnLivenessShadowScan(t *testing.T) {
	const key = "discord:c1"
	type setup struct {
		silentFor time.Duration
		toolsOpen int32
		bgRun     bool
	}
	for _, tc := range []struct {
		name  string
		s     setup
		wantN int
	}{
		{"silent ten minutes logs", setup{silentFor: 11 * time.Minute}, 1},
		{"recent event does not log", setup{silentFor: 2 * time.Minute}, 0},
		{"tool running does not log", setup{silentFor: 30 * time.Minute, toolsOpen: 1}, 0},
		{"live background run does not log", setup{silentFor: 30 * time.Minute, bgRun: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLivenessLog(t)
			p := &stubPlatformEngine{n: "discord"}
			e := NewEngine("liveness", &stubAgent{}, []Platform{p}, "", LangEnglish)
			e.dataDir = t.TempDir()
			j := e.turnJournalStore()
			en, err := j.Begin(TurnJournalEntry{SessionKey: key, InteractiveKey: key, Platform: "discord",
				AgentType: "dsh", InitiatorKind: TurnInitiatorPerson, InitiatorID: "u1"})
			if err != nil {
				t.Fatal(err)
			}
			state := &interactiveState{platform: p}
			state.lastEventAt.Store(time.Now().Add(-tc.s.silentFor).UnixNano())
			state.toolsOpen.Store(tc.s.toolsOpen)
			e.interactiveMu.Lock()
			e.interactiveStates[key] = state
			e.interactiveMu.Unlock()
			if tc.s.bgRun {
				d := filepath.Join(e.backgroundRunsDir(), "run1")
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
				_ = os.WriteFile(filepath.Join(d, "session"), []byte(key), 0o644)
				_ = os.WriteFile(filepath.Join(d, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)
			}
			var reports []livenessReport
			decided := 0
			s := turnSupOf(e)
			s.onStall = func(r livenessReport) { reports = append(reports, r) }
			s.onDecide = func(TurnJournalEntry, brokenDecision) { decided++ }
			path := TurnJournalPath(e.dataDir, e.name)
			before, _ := os.ReadFile(path)
			entryBefore, _ := j.Get(en.TurnID)

			for i := 0; i < 3; i++ { // the minute scan runs again: one line per silence
				superviseScan(e)
			}
			time.Sleep(50 * time.Millisecond) // superviseOne runs in goroutines; none may start

			if len(reports) != tc.wantN {
				t.Fatalf("reports = %d, want %d", len(reports), tc.wantN)
			}
			if n := strings.Count(logs.String(), "turn liveness: would break"); n != tc.wantN {
				t.Fatalf("log lines = %d, want %d:\n%s", n, tc.wantN, logs.String())
			}
			if tc.wantN > 0 {
				line := logs.String()
				t.Logf("log: %s", line)
				for _, f := range []string{"turn=" + en.TurnID, "session=" + key, "platform=discord", "agent=dsh", "silent_for=", "last_event=", "acting=false"} {
					if !strings.Contains(line, f) {
						t.Errorf("log line lacks %q:\n%s", f, line)
					}
				}
				if reports[0].acting {
					t.Error("shadow mode reported acting")
				}
			}
			// shadow mode: nothing acted
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Errorf("journal file changed:\nbefore %s\nafter  %s", before, after)
			}
			entryAfter, ok := j.Get(en.TurnID)
			if !ok || !reflect.DeepEqual(entryBefore, entryAfter) {
				t.Errorf("journal entry changed: %+v -> %+v", entryBefore, entryAfter)
			}
			if j.Active(key) != en.TurnID {
				t.Error("turn no longer active")
			}
			if decided != 0 {
				t.Errorf("decision table ran %d times", decided)
			}
			s.mu.Lock()
			pending := len(s.timers) + len(s.busy)
			s.mu.Unlock()
			if pending != 0 {
				t.Errorf("resume pending: timers/busy = %d", pending)
			}
			p.mu.Lock()
			sent := len(p.sent)
			p.mu.Unlock()
			if sent != 0 {
				t.Errorf("sent %d messages", sent)
			}
			if state.lastEventAt.Load() == 0 || state.turnCancelled {
				t.Error("turn state touched")
			}
		})
	}
}

// A turn that produced an event and then went quiet again is logged again; a turn that ended
// is forgotten.
func TestTurnLivenessLogsEachSilenceOnce(t *testing.T) {
	const key = "discord:c2"
	captureLivenessLog(t)
	e := NewEngine("liveness2", &stubAgent{}, []Platform{&stubPlatformEngine{n: "discord"}}, "", LangEnglish)
	e.dataDir = t.TempDir()
	j := e.turnJournalStore()
	en, err := j.Begin(TurnJournalEntry{SessionKey: key, InteractiveKey: key, Platform: "discord"})
	if err != nil {
		t.Fatal(err)
	}
	state := &interactiveState{}
	state.lastEventAt.Store(time.Now().Add(-20 * time.Minute).UnixNano())
	e.interactiveStates[key] = state
	n := 0
	s := turnSupOf(e)
	s.onStall = func(livenessReport) { n++ }

	superviseLiveness(e)
	superviseLiveness(e)
	if n != 1 {
		t.Fatalf("first silence: %d lines, want 1", n)
	}
	state.lastEventAt.Store(time.Now().Add(-12 * time.Minute).UnixNano()) // an event, then quiet again
	superviseLiveness(e)
	superviseLiveness(e)
	if n != 2 {
		t.Fatalf("second silence: %d lines, want 2", n)
	}
	if err := j.Delete(en.TurnID); err != nil {
		t.Fatal(err)
	}
	superviseLiveness(e)
	s.mu.Lock()
	left := len(s.silent)
	s.mu.Unlock()
	if left != 0 {
		t.Fatalf("ended turn still remembered: %d", left)
	}
}
