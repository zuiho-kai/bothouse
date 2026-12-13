package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Regression from the independent PR808 review: both event readers forwarded
// workspace reports even when the task lacked message.send.
func TestProactiveWorkspaceExitSendScope(t *testing.T) {
	for _, tc := range []struct{ background, allowSend bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		background := tc.background
		name := "foreground"
		if background {
			name = "background"
		}
		if tc.allowSend {
			name += "/allowed"
		} else {
			name += "/denied"
		}
		t.Run(name, func(t *testing.T) {
			e, _, platform := exitFixture(t, mapParent{"ws1": "chat1"})
			e.name = "source"
			exitBoardItem(t, e, 7, "independent authorization check")
			cardPlatform := newProgressPlatform()
			progress, err := NewPublicProgress(t.TempDir(), e.name, []Platform{cardPlatform})
			if err != nil {
				t.Fatal(err)
			}
			run := progress.begin(cardPlatform, exitWSKey, LangEnglish, nil)
			id, err := progress.Report(PublicProgressRequest{Project: e.name, SessionKey: exitWSKey, Run: run, Seq: 1, Kind: "start", Title: "authorization check", Summary: "start"})
			if err != nil {
				t.Fatal(err)
			}
			e.publicProgress = progress
			scopes := []string{"task.resume"}
			if tc.allowSend {
				scopes = append(scopes, "message.send")
			}
			_, d := authorizeFixtureTask(t, e, id, scopes)
			ref := &AuthorizationTurn{Project: e.name, TaskID: id, DecisionID: d.ID}
			ctx, err := e.turnOutputContext(ref)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkProactiveExecution(ctx, "message.send"); (err == nil) != tc.allowSend {
				t.Fatal("fixture send permission differs from scenario")
			}
			backend := &abortTurnSession{events: make(chan Event, 1)}
			state := &interactiveState{agentSession: backend, agent: e.agent, platform: platform, replyCtx: exitWSKey, authorization: ref}
			session := e.sessions.GetOrCreateActive(exitWSKey)
			done := make(chan struct{})
			if background {
				e.startUnsolicitedReader(state, session, e.sessions, exitWSKey, "")
				defer e.stopUnsolicitedReader(state)
				state.mu.Lock()
				done = state.unsolicitedDone
				state.mu.Unlock()
			} else {
				go func() {
					defer close(done)
					e.processInteractiveEvents(state, session, e.sessions, exitWSKey, "", time.Now(), nil, nil, exitWSKey)
				}()
			}
			// The exit command runs inside the turn (th back is a tool call), while the turn's state
			// is still registered; once the turn ends the idle close may drop it at any moment.
			e.platformReady = map[Platform]bool{platform: true}
			e.interactiveMu.Lock()
			e.interactiveStates[e.interactiveKeyForSessionKey(exitWSKey)] = state
			e.interactiveMu.Unlock()
			if _, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无"); err != nil {
				t.Fatal(err)
			}
			posted := platform.sentTo("discord:chat1")
			if len(posted) != 0 {
				t.Fatalf("unverified workspace report reached chat: %q", posted)
			}
			record := e.heldReportFor(7)
			if tc.allowSend && (record == nil || record.Authorization == nil || *record.Authorization != *ref) {
				t.Fatalf("held report lost its original authorization: %+v", record)
			}
			if !tc.allowSend && record != nil {
				t.Fatalf("unauthorized report entered acceptance: %+v", record)
			}
			backend.events <- Event{Type: EventResult, Done: true, Content: "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无"}
			close(backend.events)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("reader timeout")
			}
			// #699 C: the reply itself is never forwarded, only the command's post.
			if got := platform.sentTo("discord:chat1"); len(got) != len(posted) {
				t.Fatalf("a reply was forwarded: %q", got[len(posted):])
			}
			if tc.allowSend {
				if err := e.deliverHeldReport(record.Key, "核实通过", false); err != nil {
					t.Fatalf("authorized report delivery failed: %v", err)
				}
			}
			if got := platform.sentTo("discord:chat1"); (len(got) > 0) != tc.allowSend {
				t.Fatalf("accepted report output differs from message.send=%v: %q", tc.allowSend, got)
			}
		})
	}
}

type revokeAfterExitSendPlatform struct {
	stubPlatformEngine
	calls  int
	revoke func() error
}

func (p *revokeAfterExitSendPlatform) Send(context.Context, any, string) error {
	p.calls++
	return p.revoke()
}

func TestProactiveLegacyExitRechecksEachChunk(t *testing.T) {
	e, a, d, ctx := proactiveOutputFixture(t)
	defer e.Stop()
	p := &revokeAfterExitSendPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, revoke: func() error { return a.Revoke(d.ID, "human:stop") }}
	e.postExitOriginal(ctx, p, "chat", "chat", "ws", "role", team.ExitKindReport, strings.Repeat("x", maxPlatformMessageLen*3), "room", "")
	if p.calls != 1 {
		t.Fatalf("revoked exit sent %d chunks, want only the first", p.calls)
	}
}

func TestProactiveExitCannotCreateUnboundLeadTurn(t *testing.T) {
	e, _, _, ctx := proactiveOutputFixture(t)
	defer e.Stop()
	if e.wakeChatLeadContext(ctx, &stubPlatformEngine{n: "discord"}, "chat", "ws", "role", team.ExitKindReport, "result", "room", nil, false, "") {
		t.Fatal("proactive handback created an unbound timer turn")
	}
}
