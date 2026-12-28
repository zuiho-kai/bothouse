package core

import (
	"strings"
	"testing"
)

// Claude can report an authentication error as a result rather than EventError.
type scheduledFailureSession struct{ *resultAgentSession }

func (s scheduledFailureSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	s.events <- Event{Type: EventResult, Content: s.result, Done: true, Metadata: map[string]any{MetaResultIsError: true}}
	return nil
}

func TestTimerJobOriginInSharedChannel(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	timerEngine := NewEngine("wiki-role", &resultAgent{session: scheduledFailureSession{newResultAgentSession("OAuth session expired")}}, []Platform{p}, "", LangEnglish)
	t.Cleanup(timerEngine.cancel)
	timerEngine.SetTeam("", "Wiki maintainer", false)
	chatEngine := NewEngine("help-role", &resultAgent{session: newResultAgentSession("Ready")}, []Platform{p}, "", LangEnglish)
	t.Cleanup(chatEngine.cancel)
	const sessionKey = "discord:shared"
	if err := timerEngine.ExecuteTimerJob(&TimerJob{ID: "job-a", Project: "wiki-role", SessionKey: sessionKey, Prompt: "repair wiki", Description: "Wiki repair"}); err != nil {
		t.Fatal(err)
	}
	if err := chatEngine.ExecuteTimerJob(&TimerJob{ID: "job-b", Project: "help-role", SessionKey: sessionKey, Prompt: "send status", Description: "Status"}); err != nil {
		t.Fatal(err)
	}

	sent := p.getSent()
	const start = "⏰ [Wiki maintainer · wiki-role/timer/job-a] Wiki repair"
	if len(sent) != 4 || sent[0] != start || !strings.HasPrefix(sent[1], start+"\nOAuth session expired") || sent[2] != "⏰ [help-role/timer/job-b] Status" || sent[3] != "Ready" {
		t.Fatalf("shared channel got %q", sent)
	}
	if p.resolvedSessionKey != sessionKey {
		t.Fatalf("destination changed to %q", p.resolvedSessionKey)
	}
}
