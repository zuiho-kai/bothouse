package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

type suppressTestPlatform struct {
	style string
}

func (s *suppressTestPlatform) Name() string                             { return "test" }
func (s *suppressTestPlatform) Start(MessageHandler) error               { return nil }
func (s *suppressTestPlatform) Reply(context.Context, any, string) error { return nil }
func (s *suppressTestPlatform) Send(context.Context, any, string) error  { return nil }
func (s *suppressTestPlatform) Stop() error                              { return nil }
func (s *suppressTestPlatform) ProgressStyle() string                    { return s.style }

func TestSuppressStandaloneToolResultEvent(t *testing.T) {
	if SuppressStandaloneToolResultEvent(&stubPlatformNoProgress{}) {
		t.Fatal("platform without ProgressStyleProvider should not suppress")
	}
	if !SuppressStandaloneToolResultEvent(&suppressTestPlatform{style: "legacy"}) {
		t.Fatal("legacy ProgressStyleProvider should suppress standalone tool results")
	}
	if SuppressStandaloneToolResultEvent(&suppressTestPlatform{style: "compact"}) {
		t.Fatal("compact should not suppress (writer absorbs tool results)")
	}
	if SuppressStandaloneToolResultEvent(&suppressTestPlatform{style: "card"}) {
		t.Fatal("card should not suppress")
	}
}

// stubPlatformNoProgress is a minimal Platform without ProgressStyleProvider.
type stubPlatformNoProgress struct{}

func (stubPlatformNoProgress) Name() string                             { return "plain" }
func (stubPlatformNoProgress) Start(MessageHandler) error               { return nil }
func (stubPlatformNoProgress) Reply(context.Context, any, string) error { return nil }
func (stubPlatformNoProgress) Send(context.Context, any, string) error  { return nil }
func (stubPlatformNoProgress) Stop() error                              { return nil }

type progressHintReplyCtx struct {
	style   string
	payload bool
}

func (r progressHintReplyCtx) progressStyleHint() string { return r.style }

func (r progressHintReplyCtx) supportsProgressCardPayloadHint() bool { return r.payload }

type previewCapturePlatform struct {
	started []string
	updated []string
}

type teamProgressPlatform struct {
	previewCapturePlatform
	explicit bool
}

func (p *teamProgressPlatform) ProgressStyle() string             { return progressStyleCard }
func (p *teamProgressPlatform) SupportsProgressCardPayload() bool { return true }
func (p *teamProgressPlatform) ProgressStyleExplicit() bool       { return p.explicit }

func TestQuietMainTeamProgressKeepsCardAndHidesThinking(t *testing.T) {
	p := &teamProgressPlatform{}
	e := &Engine{team: &teamState{}, workspaceChatForTest: func(string) bool { return false }}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	quietMainTeamProgress(e, "discord:main", p, w)
	if w.style != progressStyleCard || !w.usePayload || !w.hideThink {
		t.Fatalf("main team progress = style %q payload %v hideThink %v, want card/true/true", w.style, w.usePayload, w.hideThink)
	}

	e.workspaceChatForTest = func(string) bool { return true }
	w = newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	quietMainTeamProgress(e, "discord:workspace", p, w)
	if w.style != progressStyleCard || !w.usePayload {
		t.Fatalf("workspace progress = style %q payload %v, want card/true", w.style, w.usePayload)
	}

	e.workspaceChatForTest = func(string) bool { return false }
	p.explicit = true
	w = newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	quietMainTeamProgress(e, "discord:main", p, w)
	if w.style != progressStyleCard || !w.usePayload {
		t.Fatalf("explicit card progress = style %q payload %v, want card/true", w.style, w.usePayload)
	}
}

func (p *previewCapturePlatform) Name() string                             { return "bridge" }
func (p *previewCapturePlatform) Start(MessageHandler) error               { return nil }
func (p *previewCapturePlatform) Reply(context.Context, any, string) error { return nil }
func (p *previewCapturePlatform) Send(context.Context, any, string) error  { return nil }
func (p *previewCapturePlatform) Stop() error                              { return nil }

func (p *previewCapturePlatform) SendPreviewStart(_ context.Context, _ any, content string) (any, error) {
	p.started = append(p.started, content)
	return "preview-1", nil
}

func (p *previewCapturePlatform) UpdateMessage(_ context.Context, _ any, content string) error {
	p.updated = append(p.updated, content)
	return nil
}

func TestBuildAndParseProgressCardPayload(t *testing.T) {
	payload := BuildProgressCardPayload([]string{" step1 ", "", "step2"}, true)
	if payload == "" {
		t.Fatal("BuildProgressCardPayload returned empty string")
	}
	if !strings.HasPrefix(payload, ProgressCardPayloadPrefix) {
		t.Fatalf("payload = %q, want prefix %q", payload, ProgressCardPayloadPrefix)
	}

	parsed, ok := ParseProgressCardPayload(payload)
	if !ok {
		t.Fatalf("ParseProgressCardPayload should succeed, payload=%q", payload)
	}
	if len(parsed.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(parsed.Entries))
	}
	if parsed.Entries[0] != "step1" || parsed.Entries[1] != "step2" {
		t.Fatalf("entries = %#v, want [step1 step2]", parsed.Entries)
	}
	if !parsed.Truncated {
		t.Fatal("parsed.Truncated = false, want true")
	}
	if len(parsed.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(parsed.Items))
	}
	if parsed.Items[0].Kind != ProgressEntryInfo || parsed.Items[0].Text != "step1" {
		t.Fatalf("items[0] = %#v, want info/step1", parsed.Items[0])
	}
}

func TestCompactProgressWriter_UsesReplyContextHints(t *testing.T) {
	p := &previewCapturePlatform{}
	replyCtx := progressHintReplyCtx{
		style:   progressStyleCard,
		payload: true,
	}

	w := newCompactProgressWriter(context.Background(), p, replyCtx, "codex", LangEnglish, nil)
	if !w.enabled {
		t.Fatal("progress writer should be enabled")
	}
	if !w.usePayload {
		t.Fatal("progress writer should use payload when reply context advertises it")
	}
	if got := w.style; got != progressStyleCard {
		t.Fatalf("style = %q, want %q", got, progressStyleCard)
	}

	if !w.AppendEvent(ProgressEntryThinking, "planning bridge progress", "", "planning bridge progress") {
		t.Fatal("AppendEvent() = false, want true")
	}
	if len(p.started) != 1 {
		t.Fatalf("started = %d, want 1", len(p.started))
	}
	if !strings.HasPrefix(p.started[0], ProgressCardPayloadPrefix) {
		t.Fatalf("preview start payload = %q, want progress payload prefix", p.started[0])
	}

	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize() = false, want true")
	}
	if len(p.updated) != 1 {
		t.Fatalf("updated = %d, want 1", len(p.updated))
	}

	parsed, ok := ParseProgressCardPayload(p.updated[0])
	if !ok {
		t.Fatalf("ParseProgressCardPayload() failed for %q", p.updated[0])
	}
	if parsed.State != ProgressCardStateCompleted {
		t.Fatalf("state = %q, want %q", parsed.State, ProgressCardStateCompleted)
	}
}

func TestBuildAndParseProgressCardPayloadV2(t *testing.T) {
	payload := BuildProgressCardPayloadV2([]ProgressCardEntry{
		{Kind: ProgressEntryThinking, Text: " plan "},
		{Kind: ProgressEntryToolUse, Tool: "Bash", Text: "pwd"},
	}, false, "Codex", LangChinese, ProgressCardStateRunning)
	if payload == "" {
		t.Fatal("BuildProgressCardPayloadV2 returned empty string")
	}

	parsed, ok := ParseProgressCardPayload(payload)
	if !ok {
		t.Fatalf("ParseProgressCardPayload should succeed, payload=%q", payload)
	}
	if parsed.Version != 2 {
		t.Fatalf("version = %d, want 2", parsed.Version)
	}
	if parsed.Agent != "Codex" {
		t.Fatalf("agent = %q, want Codex", parsed.Agent)
	}
	if parsed.Lang != string(LangChinese) {
		t.Fatalf("lang = %q, want %q", parsed.Lang, LangChinese)
	}
	if parsed.State != ProgressCardStateRunning {
		t.Fatalf("state = %q, want %q", parsed.State, ProgressCardStateRunning)
	}
	if len(parsed.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(parsed.Items))
	}
	if parsed.Items[1].Kind != ProgressEntryToolUse || parsed.Items[1].Tool != "Bash" {
		t.Fatalf("items[1] = %#v, want tool_use/Bash", parsed.Items[1])
	}
}

func TestParseProgressCardPayloadRejectsInvalid(t *testing.T) {
	if _, ok := ParseProgressCardPayload("plain text"); ok {
		t.Fatal("expected parse failure for plain text")
	}
	if _, ok := ParseProgressCardPayload(ProgressCardPayloadPrefix + "{not-json"); ok {
		t.Fatal("expected parse failure for invalid json")
	}
	if _, ok := ParseProgressCardPayload(ProgressCardPayloadPrefix + `{"entries":[]}`); ok {
		t.Fatal("expected parse failure for empty entries")
	}
}

func TestCompactProgressWriter_AppliesTransformToCardPayloadEntries(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "feishu"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "codex", LangEnglish, func(s string) string {
		return strings.ReplaceAll(s, "/root/code/demo/src/app.ts:42", "📄 `src/app.ts:42`")
	})

	if ok := w.AppendStructured(ProgressCardEntry{
		Kind: ProgressEntryThinking,
		Text: "Inspect /root/code/demo/src/app.ts:42",
	}, "Inspect /root/code/demo/src/app.ts:42"); !ok {
		t.Fatal("AppendStructured() = false, want true")
	}

	starts := p.getPreviewStarts()
	if len(starts) != 1 {
		t.Fatalf("preview starts = %d, want 1", len(starts))
	}
	payload, ok := ParseProgressCardPayload(starts[0])
	if !ok {
		t.Fatalf("ParseProgressCardPayload(%q) failed", starts[0])
	}
	if len(payload.Items) != 1 {
		t.Fatalf("payload items = %d, want 1", len(payload.Items))
	}
	if got := payload.Items[0].Text; got != "Inspect 📄 `src/app.ts:42`" {
		t.Fatalf("payload item text = %q, want transformed text", got)
	}
}

type stubThrottledProgressPlatform struct {
	stubCompactProgressPlatform
	throttle time.Duration
}

func (p *stubThrottledProgressPlatform) ProgressUpdateInterval() time.Duration {
	return p.throttle
}

func TestCompactProgressWriter_ThrottlesRapidUpdates(t *testing.T) {
	defer func(old int) { progressCardMaxEntries = old }(progressCardMaxEntries)
	progressCardMaxEntries = 10 // upstream multi-line card behavior
	p := &stubThrottledProgressPlatform{
		stubCompactProgressPlatform: stubCompactProgressPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			style:              "card",
			supportPayload:     true,
		},
		throttle: 50 * time.Millisecond,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangEnglish, nil)

	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryThinking, Text: "step 1"}, "step 1")
	if len(p.getPreviewStarts()) != 1 {
		t.Fatal("first update should create the preview message")
	}

	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryToolUse, Tool: "Bash", Text: "pwd"}, "pwd")
	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryToolResult, Tool: "Bash", Text: "ok"}, "ok")
	editsBeforeThrottle := len(p.getPreviewEdits())
	if editsBeforeThrottle > 0 {
		t.Fatalf("rapid updates within throttle window should be skipped, got %d edits", editsBeforeThrottle)
	}

	time.Sleep(60 * time.Millisecond)
	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryThinking, Text: "step 4"}, "step 4")
	editsAfterWait := len(p.getPreviewEdits())
	if editsAfterWait != 1 {
		t.Fatalf("update after throttle interval should go through, got %d edits", editsAfterWait)
	}

	ok := w.Finalize(ProgressCardStateCompleted)
	if !ok {
		t.Fatal("Finalize should succeed")
	}
	finalEdits := p.getPreviewEdits()
	last := finalEdits[len(finalEdits)-1]
	payload, parsed := ParseProgressCardPayload(last)
	if !parsed {
		t.Fatalf("final edit should be a valid payload, got %q", last)
	}
	if payload.State != ProgressCardStateCompleted {
		t.Fatalf("state = %q, want completed", payload.State)
	}
	if len(payload.Items) != 4 {
		t.Fatalf("items = %d, want 4 (all buffered items)", len(payload.Items))
	}
}

func TestCompactProgressWriter_DoesNotTransformToolResults(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "feishu"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "codex", LangEnglish, func(s string) string {
		return strings.ReplaceAll(s, "/root/code/demo/src/app.ts:42", "📄 `src/app.ts:42`")
	})

	raw := "/root/code/demo/src/app.ts:42"
	if ok := w.AppendStructured(ProgressCardEntry{
		Kind: ProgressEntryToolResult,
		Text: raw,
	}, raw); !ok {
		t.Fatal("AppendStructured() = false, want true")
	}

	starts := p.getPreviewStarts()
	if len(starts) != 1 {
		t.Fatalf("preview starts = %d, want 1", len(starts))
	}
	payload, ok := ParseProgressCardPayload(starts[0])
	if !ok {
		t.Fatalf("ParseProgressCardPayload(%q) failed", starts[0])
	}
	if got := payload.Items[0].Text; got != raw {
		t.Fatalf("tool result text = %q, want raw %q", got, raw)
	}
}

type sizedCardPlatform struct {
	stubCompactProgressPlatform
	hide bool
}

func (p *sizedCardPlatform) ProgressCardEntries() int       { return 4 }
func (p *sizedCardPlatform) ProgressCardLineLen() int       { return 200 }
func (p *sizedCardPlatform) ProgressCardHideThinking() bool { return p.hide }

func TestCompactProgressWriter_SizerKeepsRecentStepsAndHidesThinking(t *testing.T) {
	p := &sizedCardPlatform{
		stubCompactProgressPlatform: stubCompactProgressPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			style:              "card",
			supportPayload:     true,
		},
		hide: true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	if ok := w.AppendEvent(ProgressEntryThinking, "secret plan", "", "secret plan"); !ok {
		t.Fatal("hidden thinking should be swallowed, not fall back to chat")
	}
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		w.Append(s)
	}
	w.Finalize(ProgressCardStateCompleted)
	edits := p.getPreviewEdits()
	payload, ok := ParseProgressCardPayload(edits[len(edits)-1])
	if !ok {
		t.Fatal("final edit is not a payload")
	}
	if payload.LineLen != 200 || len(payload.Items) != 4 || payload.Items[0].Text != "b" {
		t.Fatalf("payload = %+v, want the last 4 steps with line_len 200", payload)
	}
	for _, it := range payload.Items {
		if strings.Contains(it.Text, "secret") {
			t.Fatal("thinking leaked into the card")
		}
	}
}

func TestCompactProgressWriter_HiddenThinkingNeverFallsBackWhenCardFailed(t *testing.T) {
	p := &sizedCardPlatform{
		stubCompactProgressPlatform: stubCompactProgressPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			style:              "card",
			supportPayload:     true,
		},
		hide: true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	w.failed = true
	if ok := w.AppendEvent(ProgressEntryThinking, "secret plan", "", "secret plan"); !ok {
		t.Fatal("hidden thinking must be swallowed even after the card failed")
	}
	if ok := w.Append("narration"); ok {
		t.Fatal("other entries should still fall back once the card failed")
	}
}

// The harness's model-only notes in a tool result never reach the card
// (user 2026-10-23 screenshot: "Async agent launched successfully. (This tool
// result is internal metadata — never quote … agentId: …)").
func TestCompactProgressWriter_StripsModelOnlyToolText(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "discord"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangEnglish, nil)
	raw := "Async agent launched successfully. (This tool result is internal metadata — never quote it to the user.)\n" +
		"agentId: a1b2c3d4\noutput_file: /tmp/claude/tasks/a1b2c3d4.output\n" +
		"<system-reminder>keep working</system-reminder>\nThe agent is working in the background."
	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryToolResult, Tool: "Agent", Text: raw}, raw)
	w.Finalize(ProgressCardStateCompleted)
	edits := p.getPreviewEdits()
	last := ""
	if len(edits) > 0 {
		last = edits[len(edits)-1]
	} else if starts := p.getPreviewStarts(); len(starts) > 0 {
		last = starts[len(starts)-1]
	}
	payload, ok := ParseProgressCardPayload(last)
	if !ok || len(payload.Items) != 1 {
		t.Fatalf("payload = %q", last)
	}
	got := payload.Items[0].Text
	for _, leak := range []string{"internal metadata", "never quote", "agentId", "a1b2c3d4", "output_file", "system-reminder", "keep working"} {
		if strings.Contains(got, leak) {
			t.Fatalf("card shows %q: %q", leak, got)
		}
	}
	for _, want := range []string{"Async agent launched successfully.", "The agent is working in the background."} {
		if !strings.Contains(got, want) {
			t.Fatalf("card lost %q: %q", want, got)
		}
	}
}

// A turn with no thinking or tool events (a plain Q&A) posts no card, and
// one with a single thinking event gets a card that closes as completed.
func TestCompactProgressWriter_CardOnlyAfterFirstEvent(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "discord"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "claudecode", LangChinese, nil)
	w.Finalize(ProgressCardStateCompleted)
	if n := len(p.getPreviewStarts()); n != 0 {
		t.Fatalf("zero-event turn: preview starts = %d, want 0", n)
	}

	w = newCompactProgressWriter(context.Background(), p, "ctx", "claudecode", LangChinese, nil)
	if !w.AppendEvent(ProgressEntryThinking, "想一想", "", "💭 想一想") {
		t.Fatal("AppendEvent(thinking) = false, want true")
	}
	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize() = false, want true")
	}
	if n := len(p.getPreviewStarts()); n != 1 {
		t.Fatalf("thinking turn: preview starts = %d, want 1", n)
	}
	p.previewMu.Lock()
	last := p.previewEdits[len(p.previewEdits)-1]
	p.previewMu.Unlock()
	payload, ok := ParseProgressCardPayload(last)
	if !ok || payload.State != ProgressCardStateCompleted {
		t.Fatalf("final edit = %q, want a completed card payload", last)
	}
}

// #2121: the wait line ticks every 2s on the card; it must not be copied into the task post
// as a new message each time, while a real stage note still is.
func TestCompactProgressWaitLineNotCopiedAsNote(t *testing.T) {
	p := &stubThrottledProgressPlatform{
		stubCompactProgressPlatform: stubCompactProgressPlatform{
			stubPlatformEngine: stubPlatformEngine{n: "discord"},
			style:              "card",
			supportPayload:     true,
		},
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "cc", LangChinese, nil)
	var notes []string
	w.onNote = func(k taskPostKind, s string) {
		if (taskPoster{}).admits(k, s) {
			notes = append(notes, s)
		}
	}
	w.AppendStructured(ProgressCardEntry{Kind: ProgressEntryInfo, Text: "半身镜头已修"}, "半身镜头已修")
	for _, s := range []string{"在等模型 24 秒", "在等模型 26 秒", "在等模型 28 秒"} {
		w.ShowSubAgentWait(s)
	}
	if len(notes) != 1 || notes[0] != "半身镜头已修" {
		t.Fatalf("notes copied to the post = %q", notes)
	}
}

func TestClearSubAgentWaitAtStepZeroKeepsCardAlive(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "cloud_web"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "antigravity", LangChinese, nil)
	if !w.ShowSubAgentWait("在等模型 24 秒") {
		t.Fatal("ShowSubAgentWait = false, want true")
	}
	if !w.ClearSubAgentWait() {
		t.Fatal("ClearSubAgentWait at step 0 = false, want true")
	}
	if w.failed {
		t.Fatal("ClearSubAgentWait at step 0 marked card failed (freezes card at step 0)")
	}
	if !w.AppendEvent(ProgressEntryToolUse, "ls", "Bash", "🔧 Bash") {
		t.Fatal("AppendEvent after ClearSubAgentWait = false, want true")
	}
	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize after ClearSubAgentWait = false, want true")
	}
	p.previewMu.Lock()
	last := p.previewEdits[len(p.previewEdits)-1]
	p.previewMu.Unlock()
	payload, ok := ParseProgressCardPayload(last)
	if !ok || payload.State != ProgressCardStateCompleted || payload.Steps != 1 {
		t.Fatalf("final payload = %+v (ok=%v), want completed steps=1", payload, ok)
	}
}

func TestClearSubAgentWaitWithMaxEntriesOneRestoresPreviousItem(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "cloud_web"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "codex", LangChinese, nil)
	w.maxEntries = 1
	if !w.AppendEvent(ProgressEntryToolUse, "read report", "Read", "🔧 Read") {
		t.Fatal("initial AppendEvent = false, want true")
	}
	if !w.ShowSubAgentWait("在等模型 24 秒") || !w.ShowSubAgentWait("在等模型 26 秒") {
		t.Fatal("ShowSubAgentWait ticks failed")
	}
	if !w.ClearSubAgentWait() {
		t.Fatal("ClearSubAgentWait after maxEntries=1 eviction = false, want true")
	}
	if w.failed {
		t.Fatal("ClearSubAgentWait marked card failed after maxEntries=1 eviction")
	}
	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize without further tools = false, want true")
	}
	p.previewMu.Lock()
	last := p.previewEdits[len(p.previewEdits)-1]
	p.previewMu.Unlock()
	payload, ok := ParseProgressCardPayload(last)
	if !ok || payload.State != ProgressCardStateCompleted || payload.Steps != 1 || len(payload.Items) == 0 || payload.Items[0].Tool != "Read" {
		t.Fatalf("final payload = %+v (ok=%v), want completed steps=1 with restored Read item", payload, ok)
	}
}
