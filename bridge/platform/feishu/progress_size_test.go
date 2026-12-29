package feishu

import (
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core/model"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
)

func newOptionsPlatform(t *testing.T, opts map[string]any) *Platform {
	t.Helper()
	opts["app_id"], opts["app_secret"] = "cli_size", "s"
	anyP, err := newPlatform("feishu", lark.FeishuBaseUrl, opts)
	if err != nil {
		t.Fatalf("newPlatform: %v", err)
	}
	return anyP.(*interactivePlatform).Platform
}

func TestFeishuProgressCardSizeOptions(t *testing.T) {
	p := newOptionsPlatform(t, map[string]any{
		"progress_card_entries": int64(6), "progress_line_len": int64(10), "progress_hide_thinking": true,
	})
	if p.ProgressCardEntries() != 6 || p.ProgressCardLineLen() != 10 || !p.ProgressCardHideThinking() {
		t.Fatalf("sizer = %d %d %v", p.ProgressCardEntries(), p.ProgressCardLineLen(), p.ProgressCardHideThinking())
	}
	if p.ProgressUpdateInterval() != feishuProgressUpdateInterval {
		t.Fatalf("interval = %v", p.ProgressUpdateInterval())
	}
	// By default keep enough entries to fill the Details panel without unbounded payload growth.
	d := newOptionsPlatform(t, map[string]any{"progress_card_entries": "x", "progress_line_len": int64(-3)})
	if d.ProgressCardEntries() != feishuProgressKeepAllEntries || d.ProgressCardEntries() > feishuProgressDetailElements*2 || d.ProgressCardLineLen() != 0 || d.ProgressCardHideThinking() {
		t.Fatalf("defaults = %d %d %v (want <= %d)", d.ProgressCardEntries(), d.ProgressCardLineLen(), d.ProgressCardHideThinking(), feishuProgressDetailElements*2)
	}
}

func TestFeishuProgressCardFitsLargeTurn(t *testing.T) {
	items := make([]model.ProgressCardEntry, 0, 300)
	for range 150 {
		items = append(items,
			model.ProgressCardEntry{Kind: model.ProgressEntryToolUse, Tool: "Read", Text: "report.txt"},
			model.ProgressCardEntry{Kind: model.ProgressEntryToolResult, Tool: "Read", Text: strings.Repeat("进度", 5000)},
		)
	}
	card := buildProgressCardJSON(&core.ProgressCardPayload{Items: items, Lang: "zh", State: core.ProgressCardStateRunning}, true)
	if len(card) > maxRichCardJSONBytes || !strings.Contains(card, "仅显示最近更新") {
		t.Fatalf("large progress card should fit and show a truncation notice, got %d bytes", len(card))
	}
}

func TestFeishuProgressLinesCutToLineLen(t *testing.T) {
	long := "第一行很长很长很长很长\n第二行"
	items := normalizeProgressItems(&core.ProgressCardPayload{
		Items: []model.ProgressCardEntry{{Kind: model.ProgressEntryToolUse, Tool: "Bash", Text: long}}, LineLen: 8,
	})
	if got := items[0].Text; got != "第一行很长很长…" {
		t.Fatalf("cut item = %q", got)
	}
	legacy := normalizeProgressItems(&core.ProgressCardPayload{Entries: []string{"💭 " + strings.Repeat("想", 20)}, LineLen: 5})
	if got := legacy[0].Text; got != "💭 想想…" || legacy[0].Kind != model.ProgressEntryThinking {
		t.Fatalf("cut legacy entry = %q (%v)", got, legacy[0].Kind)
	}
	whole := normalizeProgressItems(&core.ProgressCardPayload{Items: []model.ProgressCardEntry{{Text: long}}})
	if whole[0].Text != long {
		t.Fatalf("LineLen 0 changed the text: %q", whole[0].Text)
	}
}

// User 11-30: a workspace's card opens its 细节 panel, so every step shows from the first one.
func TestWorkspaceCardOpensDetails(t *testing.T) {
	p := &Platform{}
	p.StartCardsDetailed(replyContext{chatID: "oc_ws"})
	if !p.cardsDetailed("oc_ws") || p.cardsDetailed("oc_chat") {
		t.Fatal("only the workspace chat opens its cards detailed")
	}
	payload := &core.ProgressCardPayload{Items: []model.ProgressCardEntry{{Kind: model.ProgressEntryToolUse, Tool: "Bash", Text: "ls"}}, Lang: "zh", State: core.ProgressCardStateRunning}
	if !strings.Contains(buildProgressCardJSONView(payload, true, true), `"expanded":true`) {
		t.Fatal("workspace card: 细节 panel not expanded")
	}
	if strings.Contains(buildProgressCardJSONView(payload, true, false), `"expanded":true`) {
		t.Fatal("chat card: 细节 panel must stay folded")
	}
}

func TestProgressToolOutcomeAcrossViews(t *testing.T) {
	ok, bad, zero, nonzero := true, false, 0, 1
	for _, tc := range []struct {
		item model.ProgressCardEntry
		dot  string
	}{
		{model.ProgressCardEntry{}, "⚪"},
		{model.ProgressCardEntry{Status: "completed"}, "⚪"},
		{model.ProgressCardEntry{Status: "success"}, "🟢"},
		{model.ProgressCardEntry{Success: &ok}, "🟢"},
		{model.ProgressCardEntry{ExitCode: &zero}, "🟢"},
		{model.ProgressCardEntry{Success: &bad, Status: "completed"}, "🔴"},
		{model.ProgressCardEntry{Success: &ok, ExitCode: &nonzero}, "🔴"},
		{model.ProgressCardEntry{ExitCode: &zero, Status: "error"}, "🔴"},
	} {
		tc.item.Kind, tc.item.Tool = model.ProgressEntryToolResult, "Bash"
		card := buildProgressCardJSON(&core.ProgressCardPayload{Items: []model.ProgressCardEntry{tc.item}, Lang: "zh", State: core.ProgressCardStateRunning}, true)
		if strings.Count(card, tc.dot) != 2 {
			t.Errorf("want %s in brief and detail, got %s", tc.dot, card)
		}
	}
}
