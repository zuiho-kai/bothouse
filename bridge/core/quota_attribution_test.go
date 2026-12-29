package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDisplayModelName(t *testing.T) {
	for in, want := range map[string]string{
		`["relay-proxy-deepseek","deepseek-v4.1-flash"]`: "relay-proxy-deepseek/deepseek-v4.1-flash",
		"claude-opus": "claude-opus",
		" [not json ": "[not json",
		`["", "m"]`:   "m",
	} {
		if got := displayModelName(in); got != want {
			t.Errorf("displayModelName(%q) = %q, want %q", in, got, want)
		}
	}
}

type quotaModelAgent struct{ *controllableAgent }

func (a *quotaModelAgent) GetModel() string { return `["prov","model-x"]` }

func TestQuotaAndErrorMessageAttribution(t *testing.T) {
	e := NewEngine("whale", &quotaModelAgent{}, nil, "", LangChinese)
	if got, want := e.quotaExhaustedMessage("10pm (Asia/Tokyo)", nil, nil), "⚠️ whale (prov/model-x) 额度已用完，10pm (Asia/Tokyo) 恢复"; got != want {
		t.Fatalf("quota message = %q, want %q", got, want)
	}
	if got, want := e.quotaExhaustedMessage("", nil, nil), "⚠️ whale (prov/model-x) 额度已用完"; got != want {
		t.Fatalf("quota message without reset = %q, want %q", got, want)
	}
	got := e.agentErrorMessage("boom")
	if !strings.HasPrefix(got, "[whale] ") || !strings.Contains(got, "boom") {
		t.Fatalf("error message = %q", got)
	}
}

// A turn the adapter marked as quota-exhausted ends normally with one
// attributed notice, whether it ends in a result (Claude Code) or an error
// (Codex); the CLI's raw text is never relayed.
func TestCUJ_QuotaExhaustedTurnEndsOnceWithAttributedNotice(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   Event
	}{
		{"result", Event{Type: EventResult, Content: "You've hit your session limit · resets 10pm (Asia/Tokyo)", SessionID: "quota-thread", Done: true,
			Metadata: WithQuotaExhausted(nil, "10pm (Asia/Tokyo)")}},
		{"error", Event{Type: EventError, Error: errors.New("You've hit your usage limit. Try again at 10pm (Asia/Tokyo)."),
			Metadata: WithQuotaExhausted(nil, "10pm (Asia/Tokyo)")}},
		{"error-with-answer", Event{Type: EventError, Content: "partial quota answer", Error: errors.New("antigravity: stream turn failed (ERROR)"),
			ErrorKind: ErrorKindPermanent, ErrorStatus: 429, Metadata: WithQuotaExhausted(nil, "10pm (Asia/Tokyo)")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			as := &errorQuotaSession{inputTestSession: &inputTestSession{
				events: make(chan Event, 16), prompts: make(chan string, 16), id: "quota-thread",
			}}
			a := &errorQuotaAgent{&controllableAgent{nextSession: as}}
			p := &stubPlatformEngine{n: "discord"}
			e := NewEngine("whale", a, []Platform{p}, "", LangChinese)
			e.SetReplyFooterEnabled(false)
			s := e.sessions.GetOrCreateActive(inputTestKey)
			t.Cleanup(func() { e.cancel(); inputWait(t, func() bool { return !s.Busy() }); _ = e.Stop() })
			send := func(id string) {
				e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: id, UserID: "human", Content: id, Mentioned: true, ReplyCtx: "local"})
			}
			send("first")
			inputPrompt(t, &inputTestAgent{session: as.inputTestSession})
			as.events <- tc.ev
			inputWait(t, func() bool { return !s.Busy() })
			out := strings.Join(p.getSent(), "\n")
			want := "whale (gemini-4-argon-medium) 额度已用完，10pm (Asia/Tokyo) 恢复"
			if strings.Count(out, want) != 1 || strings.Contains(out, "hit your") || strings.Contains(out, "❌") {
				t.Fatalf("sent = %q, want one %q and no raw CLI text", out, want)
			}
			if tc.ev.Type == EventError && tc.ev.Content != "" {
				if strings.Count(out, tc.ev.Content) != 1 || strings.Index(out, tc.ev.Content) > strings.Index(out, want) || strings.Contains(out, tc.ev.Error.Error()) {
					t.Fatalf("answer must precede one quota notice without the generic error: %q", out)
				}
			}
			// The turn is closed, but the provider stays cooling until its reset:
			// a teammate bot waits. (A person's message retries once instead,
			// quota_wake_test.go.)
			p.clearSent()
			e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: "second", UserID: "bot", FromBot: true, Content: "second", Mentioned: true, ReplyCtx: "local"})
			inputWait(t, func() bool { return !s.Busy() && len(p.getSent()) > 0 })
			select {
			case prompt := <-as.prompts:
				t.Fatalf("cooling provider received %q", prompt)
			default:
			}
			if out := strings.Join(p.getSent(), "\n"); !strings.Contains(out, "冷却") {
				t.Fatalf("cooldown notice missing: %q", out)
			}
			// Advance the deadline instead of paying for a retry during cooldown.
			quotaDomainsMu.Lock()
			e.saveDomainLocked(e.quotaScopeFor(e.agent, modelOf(e.agent)).key(), time.Now().Add(-time.Second))
			quotaDomainsMu.Unlock()
			p.clearSent()
			send("third")
			inputPrompt(t, &inputTestAgent{session: as.inputTestSession})
			as.events <- Event{Type: EventResult, Content: "next-answer", SessionID: as.id, Done: true}
			inputWait(t, func() bool { return !s.Busy() })
			if out := strings.Join(p.getSent(), "\n"); !strings.Contains(out, "next-answer") || strings.Contains(out, "额度已用完") {
				t.Fatalf("next turn sent = %q", out)
			}
		})
	}
}

func TestQuotaErrorText(t *testing.T) {
	for msg, want := range map[string]bool{
		"resource_exhausted: quota exceeded": true,
		"insufficient_quota":                 true,
		"Error: 用户额度不足, 剩余额度: $-0.116014 (request id: abc)":  true,
		"json-rpc -32603: Internal error: turn failed: 余额不足": true,
		"insufficient balance":                  true,
		"permission denied":                     false,
		"insufficient permissions to read file": false,
		"write /tmp/a: insufficient disk space": false,
		"write /tmp/a: disk quota exceeded":     false,
		"stream turn failed":                    false,
	} {
		if got := quotaErrorText(msg); got != want {
			t.Errorf("quotaErrorText(%q) = %v, want %v", msg, got, want)
		}
	}
}

// #3145: a relay answers quota exhaustion as a plain json-rpc internal error
// (「用户额度不足, 剩余额度: $-0.11…」), without the adapter's structured mark.
// The user still gets the attributed quota notice, never the raw rpc text.
func TestCUJ_UnmarkedQuotaErrorShowsFriendlyNotice(t *testing.T) {
	as := &errorQuotaSession{inputTestSession: &inputTestSession{
		events: make(chan Event, 16), prompts: make(chan string, 16), id: "quota-text-thread",
	}}
	a := &errorQuotaAgent{&controllableAgent{nextSession: as}}
	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("whale", a, []Platform{p}, "", LangChinese)
	e.SetReplyFooterEnabled(false)
	s := e.sessions.GetOrCreateActive(inputTestKey)
	t.Cleanup(func() { e.cancel(); inputWait(t, func() bool { return !s.Busy() }); _ = e.Stop() })
	e.ReceiveMessage(p, &Message{SessionKey: inputTestKey, Platform: p.Name(), MessageID: "first", UserID: "human", Content: "first", Mentioned: true, ReplyCtx: "local"})
	inputPrompt(t, &inputTestAgent{session: as.inputTestSession})
	as.events <- Event{Type: EventError, SessionID: "quota-text-thread",
		Error: errors.New("json-rpc -32603: Internal error: turn failed: some-relay: 用户额度不足, 剩余额度: $-0.116014 (request id: 1a2b3c)")}
	inputWait(t, func() bool { return !s.Busy() })
	out := strings.Join(p.getSent(), "\n")
	if !strings.Contains(out, "额度已用完") {
		t.Fatalf("friendly quota notice missing: %q", out)
	}
	for _, raw := range []string{"json-rpc", "-32603", "-0.116014", "1a2b3c", "request id"} {
		if strings.Contains(out, raw) {
			t.Fatalf("raw provider detail %q leaked into chat: %q", raw, out)
		}
	}
}
