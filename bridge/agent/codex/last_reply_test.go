package codex

import (
	"context"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// Commentary stays visible in normal chat. A background consumer needs a
// separate final reply, including an explicit empty reply if none arrived.
func TestLastReplyExcludesCommentary(t *testing.T) {
	for _, tc := range []struct {
		name, phase, answer string
	}{
		{"commentary only", "", ""},
		{"commentary then final", "final_answer", "33,264"},
		{"legacy unphased final", "", "33,264"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := &codexSession{ctx: context.Background(), events: make(chan core.Event, 8)}
			app := &appServerSession{currentTurn: "t", events: make(chan core.Event, 8)}
			send := func(text, phase string) {
				item := map[string]any{"type": "agent_message", "text": text}
				if phase != "" {
					item["phase"] = phase
				}
				exec.handleEvent(map[string]any{"type": "item.completed", "item": item})
				item["type"] = "agentMessage"
				app.handleItemCompleted(item)
			}
			send("checking", "commentary")
			if tc.answer != "" {
				send(tc.answer, tc.phase)
			}
			exec.handleEvent(map[string]any{"type": "turn.completed"})
			app.completeTurn()
			for name, events := range map[string]chan core.Event{"exec": exec.events, "appserver": app.events} {
				var chat string
				var result core.Event
				for len(events) > 0 {
					event := <-events
					switch event.Type {
					case core.EventText:
						chat += event.Content
					case core.EventResult:
						result = event
					}
				}
				if chat != "checking"+tc.answer {
					t.Errorf("%s chat = %q", name, chat)
				}
				if last, ok := result.Metadata[core.MetaLastReply].(string); !ok || last != tc.answer {
					t.Errorf("%s last reply = %q, present = %t, want %q", name, last, ok, tc.answer)
				}
			}
		})
	}
}
