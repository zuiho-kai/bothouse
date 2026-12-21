package core

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type nextRelayPlatform struct{ stubPlatformEngine }

func (*nextRelayPlatform) NextReplyAllowed(*Message) bool { return true }

func TestNextRelayLastReply(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native bool
		answer string
		result Event
		want   string
	}{
		{"final only", true, "33,264", Event{Metadata: map[string]any{MetaLastReply: "33,264"}}, "33,264"},
		{"no final", true, "", Event{Metadata: map[string]any{MetaLastReply: ""}}, "(empty response)"},
		{"no metadata", true, "33,264", Event{}, "checking33,264"},
		{"blocked without replacement", true, "", Event{Metadata: map[string]any{MetaStopBlockedReply: true}}, "(empty response)"},
		{"terminal content", true, "", Event{Content: "33,264"}, "33,264"},
		{"ordinary relay", false, "33,264", Event{Metadata: map[string]any{MetaLastReply: "33,264"}}, "checking33,264"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTeamRelaySession()
			a := &controllableAgent{nextSession: s}
			p := &nextRelayPlatform{stubPlatformEngine{n: "stub"}}
			e := NewEngine("worker", a, []Platform{p}, "", LangEnglish)
			t.Cleanup(e.cancel)
			ctx, cancel := context.WithTimeout(e.ctx, time.Second)
			defer cancel()
			order := &nativeOrder{e: e, source: p, platform: p, msg: Message{Platform: p.Name(), SessionKey: "stub:room"}}
			if tc.native {
				ctx = context.WithValue(ctx, nativeOrderKey{}, order)
			}
			s.events <- Event{Type: EventText, Content: "checking"}
			if tc.name == "terminal content" {
				s.events <- Event{Type: EventResult, Content: "compacting", Metadata: map[string]any{MetaContextCompacted: true}}
			}
			if tc.answer != "" {
				s.events <- Event{Type: EventText, Content: tc.answer}
			}
			result := tc.result
			result.Type, result.UsageKnown, result.OutputTokens = EventResult, true, 5
			s.events <- result
			got, err := e.handleTrackedRelay(ctx, "worker", "stub:room", "stub:room", "count", a, e.sessions, "relay:next:example:1", true, nil, nil)
			if err != nil || got != tc.want {
				t.Fatalf("result = %q, %v, want %q", got, err, tc.want)
			}
			if tc.native && order.usage["output"] != 5 {
				t.Fatalf("missing terminal usage: %v", order.usage)
			}
		})
	}
}

func TestNextRelayStopWithBufferedCommentaryOnly(t *testing.T) {
	order := &nativeOrder{step: &nextStep{}}
	ctx := context.WithValue(context.Background(), nativeOrderKey{}, order)
	events := make(chan Event, 2)
	events <- Event{Type: EventText, Content: "checking"}
	events <- Event{Type: EventResult, UsageKnown: true, InputTokens: 11, CacheReadInputTokens: 25, CacheCreationInputTokens: 4, OutputTokens: 7, ReasoningOutputTokens: 3, Metadata: map[string]any{MetaLastReply: "", MetaTurnCostUSD: 0.04}}
	_, got, received := relayTakeBuffered(ctx, order, events, nil, "", false)
	if order.step.Usage["input"] != 40 || order.step.Usage["output"] != 7 || order.step.Usage["reasoning"] != 3 || order.step.Cost == nil || *order.step.Cost != 0.04 {
		t.Fatalf("missing buffered usage: %+v", order.step)
	}
	if !received || got != "(empty response)" {
		t.Fatalf("buffered result = %q, received = %t", got, received)
	}
}

func TestNextCommandResultLog(t *testing.T) {
	synthetic, real, success, failure := 1, 42, true, false
	for _, tc := range []struct {
		agent        string
		code         *int
		ok           *bool
		want, absent string
	}{
		{"claudecode", &synthetic, &failure, "tool_error=true", "exit="},
		{"codex", &real, &failure, "exit=42", "tool_error="},
		{"codex", nil, &success, "tool_error=false", "exit="},
		{"codex", nil, nil, "outcome=unknown", "exit="},
	} {
		var buf strings.Builder
		order := nativeOrder{step: &nextStep{Agent: tc.agent, Role: "review"}}
		order.logCommandResult(slog.New(slog.NewTextHandler(&buf, nil)), Event{
			ToolInput: "private-command", ToolResult: "private-output", ToolExitCode: tc.code, ToolSuccess: tc.ok,
		})
		line := buf.String()
		if !strings.Contains(line, tc.want) || strings.Contains(line, tc.absent) ||
			strings.Contains(line, "private-") || !strings.Contains(line, "trimmed_result_bytes=14") {
			t.Errorf("%s want %s without %s or payload, got %q", tc.agent, tc.want, tc.absent, line)
		}
	}
}
