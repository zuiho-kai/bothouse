//go:build !windows

package core

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// #2897: DSH (an ACP server that advertises session/resume) has no ResumesSession row
// in cliTraitTable, so every resume of a DSH turn went to a fresh session with the
// original text re-sent (2885 e2e: bridge.log "turn resume: resuming" resumable=false
// on both discord and cloud_web). The running session's own capability now counts.

// acpLikeAgent plays an ACP CLI the trait table does not know ("dsh"): its sessions
// report CanResume, and StartSession with a saved id can fail (session/resume error).
type acpLikeAgent struct {
	resumeAgent
	failResume bool
}

func (a *acpLikeAgent) Name() string { return "dsh" }
func (a *acpLikeAgent) StartSession(ctx context.Context, resume string) (AgentSession, error) {
	if resume != "" && a.failResume {
		a.mu.Lock()
		a.starts = append(a.starts, resume)
		a.mu.Unlock()
		return nil, errors.New("acp: session/resume: session is not resumable")
	}
	s, err := a.resumeAgent.StartSession(ctx, resume)
	if err != nil {
		return nil, err
	}
	return &canResumeSession{s.(*resumeAgentSession)}, nil
}

type canResumeSession struct{ *resumeAgentSession }

func (s *canResumeSession) CanResume() bool { return true }

func runACPResume(t *testing.T, canResume, failResume bool) (*acpLikeAgent, *cronHistoryPlatform) {
	t.Helper()
	shortenTurnResume(t)
	dataDir := t.TempDir()
	seedJournal(t, dataDir, []TurnJournalEntry{userEntry("test:c1", "把报告写完")}, func(_ int, x *TurnJournalEntry) {
		x.AgentType, x.AgentSessionID, x.AgentCanResume = "dsh", "old-sid", canResume
		x.LastStep = "Bash: go test"
	})
	p := &cronHistoryPlatform{historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}}
	a := &acpLikeAgent{resumeAgent: resumeAgent{script: []string{"done"}}, failResume: failResume}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	e.SetDataDir(dataDir)
	strayScanned.Store(dataDir, struct{}{})
	t.Cleanup(func() { e.Stop() })
	e.sessions.GetOrCreateActive("test:c1").SetAgentSessionID("old-sid", "dsh")
	e.ResumeInterruptedTurns()
	waitFor(t, "resumed reply", func() bool { return strings.Contains(joined(&p.stubPlatformEngine), "reply:done") })
	return a, p
}

func TestTurnResume2897_RuntimeResumableSessionContinuesOldSession(t *testing.T) {
	a, _ := runACPResume(t, true, false)
	sent, by, starts := a.snapshot()
	t.Logf("starts=%q sent on=%q", starts, by)
	if len(sent) != 1 || by[0] != "old-sid" || len(starts) != 1 || starts[0] != "old-sid" {
		t.Fatalf("sends %q on %q (starts %q): want one send on the resumed old-sid", sent, by, starts)
	}
	if strings.Contains(sent[0], "原消息全文") || !strings.Contains(sent[0], "Bash: go test") {
		t.Fatalf("a resumed session gets the short resume prompt, not the original again:\n%s", sent[0])
	}
}

// Without the capability (an older journal entry, or a CLI that cannot resume) it is
// as before: a fresh session and the original message in full.
func TestTurnResume2897_WithoutCapabilityResendsOriginal(t *testing.T) {
	a, _ := runACPResume(t, false, false)
	sent, _, _ := a.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0], "原消息全文") || !strings.Contains(sent[0], "把报告写完") {
		t.Fatalf("sent %q: want the original message in full", sent)
	}
}

// session/resume failing at start falls back to a fresh session (engine_turn.go); the
// resume prompt assumed the old context, so the fresh session must get the original.
func TestTurnResume2897_ResumeFailsAtStartSendsOriginal(t *testing.T) {
	a, _ := runACPResume(t, true, true)
	sent, by, starts := a.snapshot()
	t.Logf("starts=%q sent on=%q", starts, by)
	if len(starts) != 2 || starts[0] != "old-sid" || starts[1] != "" || len(sent) != 1 {
		t.Fatalf("starts %q, sends %q: want a failed resume of old-sid then one fresh session", starts, sent)
	}
	if !strings.Contains(sent[0], "原消息全文") || !strings.Contains(sent[0], "把报告写完") {
		t.Fatalf("fresh session after a failed resume lacks the original message:\n%s", sent[0])
	}
}

func TestTurnResume2897_JournalRecordsCanResume(t *testing.T) {
	var en TurnJournalEntry
	journalAgentFields(&en, &canResumeSession{&resumeAgentSession{id: "sid"}})
	if !en.AgentCanResume || en.AgentSessionID != "sid" {
		t.Fatalf("entry %+v: want AgentCanResume and the session id", en)
	}
	var plain TurnJournalEntry
	journalAgentFields(&plain, &resumeAgentSession{id: "sid"})
	if plain.AgentCanResume || turnResumesSession(TurnJournalEntry{AgentType: "dsh"}) || !turnResumesSession(TurnJournalEntry{AgentType: "dsh", AgentCanResume: true}) {
		t.Fatalf("capability must come only from a ResumableSession")
	}
}
