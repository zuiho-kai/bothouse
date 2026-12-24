package discord

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/model"

	"github.com/chenhg5/cc-connect/core"
)

func TestProgressSteps_EmptyToolInputAcrossCardViews(t *testing.T) {
	for _, state := range []core.ProgressCardState{core.ProgressCardStateRunning, core.ProgressCardStateCompleted} {
		items := []model.ProgressCardEntry{
			{Kind: model.ProgressEntryToolUse, Tool: "bash"},
			{Kind: model.ProgressEntryToolResult, Tool: "bash", Status: "completed"},
			{Kind: model.ProgressEntryToolResult, Tool: "bash", Status: "completed"},
			{Kind: model.ProgressEntryToolUse, Tool: "read"},
		}
		// The live writer supplies cumulative steps independently of retained items.
		encoded, err := json.Marshal(core.ProgressCardPayload{Items: items, Agent: "ACP", Lang: "zh", State: state, Steps: 2})
		if err != nil {
			t.Fatal(err)
		}
		raw := core.ProgressCardPayloadPrefix + string(encoded)
		payload, ok := core.ParseProgressCardPayload(raw)
		if !ok {
			t.Fatal("tool metadata lost during transport")
		}
		for _, view := range []cardView{cardViewBrief, cardViewDetail} {
			card := buildDiscordProgressEmbedView(payload, view)
			if !strings.Contains(card.Description, "第 2 步") {
				t.Fatalf("wrong card: %+v", card)
			}
			if view == cardViewBrief && !strings.Contains(card.Description, "read") {
				t.Fatalf("tool status lost: %s", card.Description)
			}
			if view == cardViewBrief && strings.Count(card.Description, "read") != 1 {
				t.Fatalf("duplicate result became another step: %s", card.Description)
			}
			t.Logf("state=%s view=%v: %s", state, view, card.Description)
		}
	}
}

func TestProgressTurnEndedKeepsToolOutcome(t *testing.T) {
	for _, tc := range []struct {
		state               core.ProgressCardState
		title, tool, footer string
		color               int
	}{
		{core.ProgressCardStateCompleted, "本轮结束", "❌ Bash · 失败", "完整答复", 0x95A5A6},
		{core.ProgressCardStateSilent, "本轮结束", "❌ Bash · 失败", "没有下一条消息", 0x95A5A6},
		{core.ProgressCardStateFailed, "失败", "❌ Bash · 失败", "错误详情", 0xED4245},
	} {
		payload := &core.ProgressCardPayload{Agent: "Codex", Lang: "zh", State: tc.state, Steps: 1,
			Items: []model.ProgressCardEntry{{Kind: model.ProgressEntryToolResult, Tool: "Bash", Status: "failed"}},
		}
		card := buildDiscordProgressEmbedView(payload, cardViewBrief)
		if card.Title != "Codex · "+tc.title || card.Color != tc.color || !strings.Contains(card.Description, tc.tool) ||
			card.Footer == nil || !strings.Contains(card.Footer.Text, tc.footer) {
			t.Errorf("%s: title=%q color=%#x description=%q footer=%v", tc.state, card.Title, card.Color, card.Description, card.Footer)
		}
	}
}
