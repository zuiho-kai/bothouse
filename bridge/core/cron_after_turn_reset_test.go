package core

import (
	"strings"
	"sync"
	"testing"
)

// resetInTurnSession: the agent runs `session new --after-turn` during its turn, then replies.
type resetInTurnSession struct {
	events  chan Event
	reply   string
	reset   func()
	turnRan sync.Once
}

func (s *resetInTurnSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.turnRan.Do(func() {
		if s.reset != nil {
			s.reset()
		}
		s.events <- Event{Type: EventResult, Content: s.reply, Done: true}
	})
	return nil
}
func (s *resetInTurnSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *resetInTurnSession) Events() <-chan Event                             { return s.events }
func (s *resetInTurnSession) CurrentSessionID() string                         { return "agent-old" }
func (s *resetInTurnSession) Alive() bool                                      { return true }
func (s *resetInTurnSession) Close() error                                     { return nil }

// 2026-12-04 06:52 cron 3ef8b484 (影子判断收盘复盘): the model ran `session new --after-turn`
// on the "context near limit" hint, its review went out, then the reset cleared the session
// history and the job reported "produced an empty response". The reset must not change the
// verdict: a reply that went out is a run that worked, NO_REPLY is a quiet run (as without a
// reset, where it never failed); the next message gets a fresh session.
func TestCronJob_AfterTurnResetDoesNotFakeEmptyResponse(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		reset       bool
		wantErr     bool
	}{
		{"reset+reply", "收盘复盘：半导体看错了，原因是…", true, false},
		{"reset+NO_REPLY", "NO_REPLY", true, false},
		{"NO_REPLY", "NO_REPLY", false, false},
		{"plain reply", "收盘复盘：今天都对。", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const key = "test:c1"
			sess := &resetInTurnSession{events: make(chan Event, 4), reply: tc.reply}
			p := &cronCapPlatform{stubPlatformEngine{n: "test"}}
			e := NewEngine("test", &resultAgent{session: sess}, []Platform{p}, "", LangEnglish)
			t.Cleanup(func() { _ = e.Stop() })
			e.dataDir = t.TempDir()
			oldID := e.sessions.GetOrCreateActive(key).ID
			if tc.reset {
				sess.reset = func() {
					if r, err := e.QueueSessionReset(key); err != nil || !r.Queued {
						t.Errorf("QueueSessionReset = %+v, %v; want queued", r, err)
					}
				}
			}

			err := e.ExecuteCronJob(&CronJob{ID: "3ef8b484", SessionKey: key, Prompt: "收盘复盘"})
			if tc.wantErr != (err != nil && strings.Contains(err.Error(), "empty response")) {
				t.Fatalf("ExecuteCronJob() = %v, want empty-response error %t", err, tc.wantErr)
			}
			if !tc.wantErr && tc.reply != "NO_REPLY" && !strings.Contains(joined(&p.stubPlatformEngine), tc.reply) {
				t.Fatalf("reply not delivered: %q", p.getSent())
			}
			if moved := e.sessions.ActiveSessionID(key) != oldID; moved != tc.reset {
				t.Fatalf("session moved to a fresh one = %t, want %t", moved, tc.reset)
			}
			waitFor(t, "turn journal closed", func() bool { j := e.turnJournalStore(); return j == nil || len(j.List()) == 0 })
		})
	}
}
