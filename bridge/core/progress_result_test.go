package core

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestProgressCardResultSettlement(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  Event
		resume bool
		want   ProgressCardState
	}{
		{"reply", Event{Content: "done"}, false, ProgressCardStateCompleted},
		{"cancelled", Event{Content: "stopped"}, false, ProgressCardStateAborted},
		{"silent", Event{Content: "NO_REPLY"}, false, ProgressCardStateSilent},
		{"error", Event{Content: "failed", Error: errors.New("broken request")}, false, ProgressCardStateFailed},
		{"error flag", Event{Content: "failed", Metadata: map[string]any{MetaResultIsError: true}}, false, ProgressCardStateFailed},
		{"quota", Event{Content: "quota", Metadata: map[string]any{MetaQuotaExhausted: ""}}, false, ProgressCardStateFailed},
		{"retry", Event{Content: "invalid session", Metadata: map[string]any{MetaResultIsError: true}}, true, ProgressCardStateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &stubCompactProgressPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}, style: "card", supportPayload: true}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangChinese)
			t.Cleanup(e.cancel)
			key := "test:card-result"
			session := e.sessions.GetOrCreateActive(key)
			as := newControllableSession("card-result")
			state := &interactiveState{agentSession: as, platform: p, replyCtx: "ctx", resumeArmed: tc.resume}
			if tc.want == ProgressCardStateAborted {
				state.turnCancelled = true
				state.noteOutcome(outcomeStopped(outcomeReasonUserStop))
			}
			e.interactiveStates[key] = state
			as.events <- Event{Type: EventThinking, Content: "working"}
			as.events <- Event{Type: EventResult, Done: false}
			event := tc.event
			event.Type, event.Done = EventResult, true
			as.events <- event
			e.processInteractiveEvents(state, session, e.sessions, key, "m", time.Now(), nil, nil, state.replyCtx)
			if tc.resume && state.endedOutcome().Reason != outcomeReasonResumeFailed {
				t.Fatalf("retry not taken: %+v", state.endedOutcome())
			}
			var states []ProgressCardState
			for _, raw := range append(p.getPreviewStarts(), p.getPreviewEdits()...) {
				if card, ok := ParseProgressCardPayload(raw); ok {
					states = append(states, card.State)
				}
			}
			if !slices.Equal(states, []ProgressCardState{ProgressCardStateRunning, tc.want}) {
				t.Fatalf("card states %v, want running then %s", states, tc.want)
			}

			// A resumed turn must not clear the previous card's failure
			// just because the agent returned a terminal result.
			prior := failedCard(t, p)
			keepBrokenCard(e, "prior", prior)
			settleBrokenCards(e, "prior", state.endedOutcome())
			stopBrokenCards(e)
			wantPrior := ProgressCardStateCompleted
			if tc.want == ProgressCardStateFailed || tc.want == ProgressCardStateAborted {
				wantPrior = ProgressCardStateFailed
			}
			if prior.state != wantPrior {
				t.Fatalf("previous card %s, want %s", prior.state, wantPrior)
			}
		})
	}
}
