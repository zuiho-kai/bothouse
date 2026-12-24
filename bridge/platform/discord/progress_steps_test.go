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

func TestProgressToolOutcomeAcrossViews(t *testing.T) {
	ok, bad, zero, nonzero := true, false, 0, 1
	for _, tc := range []struct {
		item          model.ProgressCardEntry
		brief, detail string
	}{
		{model.ProgressCardEntry{}, "⚪ Bash · 结果未知", "结果未知"},
		{model.ProgressCardEntry{Status: "completed"}, "⚪ Bash · 结果未知", "结果未知"},
		{model.ProgressCardEntry{Status: "success"}, "✅ Bash · 成功", "成功"},
		{model.ProgressCardEntry{Success: &ok}, "✅ Bash · 成功", "成功"},
		{model.ProgressCardEntry{ExitCode: &zero}, "✅ Bash · 成功", "成功 · exit 0"},
		{model.ProgressCardEntry{Success: &bad, Status: "completed"}, "❌ Bash · 失败", "失败"},
		{model.ProgressCardEntry{Success: &ok, ExitCode: &nonzero}, "❌ Bash · 失败", "失败 · exit 1"},
		{model.ProgressCardEntry{ExitCode: &zero, Status: "error"}, "❌ Bash · 失败", "失败 · exit 0"},
	} {
		tc.item.Kind, tc.item.Tool = model.ProgressEntryToolResult, "Bash"
		payload := &core.ProgressCardPayload{Agent: "Codex", Lang: "zh", State: core.ProgressCardStateRunning, Steps: 1, Items: []model.ProgressCardEntry{tc.item}}
		brief := buildDiscordProgressEmbedView(payload, cardViewBrief).Description
		detail := buildDiscordProgressEmbedView(payload, cardViewDetail).Description
		if !strings.Contains(brief, tc.brief) || !strings.Contains(detail, "Bash — "+tc.detail) {
			t.Errorf("want %q, %q, got %q, %q", tc.brief, tc.detail, brief, detail)
		}
	}
}
