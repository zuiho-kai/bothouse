package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	progressStyleLegacy  = "legacy"
	progressStyleCompact = "compact"
	progressStyleCard    = "card"

	// ProgressCardPayloadPrefix marks a structured payload for card-style progress.
	ProgressCardPayloadPrefix = "__cc_connect_progress_card_v1__:"

	// Keep a margin below platform hard limit for markdown wrappers/code fences.
	compactProgressMaxChars = maxPlatformMessageLen - 200

	// Bound each platform progress-card API call so a hung upstream request
	// does not block the whole turn forever.
	compactProgressAPITimeout = 15 * time.Second
)

type ProgressCardState string

const (
	ProgressCardStateRunning   ProgressCardState = "running"
	ProgressCardStateCompleted ProgressCardState = "completed"
	ProgressCardStateFailed    ProgressCardState = "failed"
	// ProgressCardStateSilent: the turn ended without a reply (NO_REPLY), so the card must not
	// promise one in the next message (agentm jingyu 2026-11-05: timer turn, "完整答复见下一条消息", none came).
	ProgressCardStateSilent ProgressCardState = "silent"
	// ProgressCardStateAborted: the turn was interrupted (/stop, or a new message the gate judged
	// as "stop"), so the card reads "已打断" and does not point to an error message that never
	// comes (#1129, user 2026-11-06: card said 失败 + 见下一条错误详情, only「已打断」followed).
	ProgressCardStateAborted ProgressCardState = "aborted"
)

// ProgressCardPayload carries structured progress entries for platforms that
// render custom progress cards.
type ProgressCardPayload struct {
	Version   int                 `json:"version,omitempty"`
	Agent     string              `json:"agent,omitempty"`
	Lang      string              `json:"lang,omitempty"`
	State     ProgressCardState   `json:"state,omitempty"`
	Entries   []string            `json:"entries,omitempty"` // legacy fallback
	Items     []ProgressCardEntry `json:"items,omitempty"`   // ordered typed events
	Truncated bool                `json:"truncated"`
	// maomao fork: one-line progress — tool steps so far and seconds since the turn started.
	Steps      int `json:"steps,omitempty"`
	ElapsedSec int `json:"elapsed_sec,omitempty"`
	// maomao fork: set when the bot is configured for a multi-line card (ProgressCardSizer).
	LineLen int `json:"line_len,omitempty"`
}

// BuildProgressCardPayloadV2 encodes ordered typed progress events.
func BuildProgressCardPayloadV2(items []ProgressCardEntry, truncated bool, agent string, lang Language, state ProgressCardState) string {
	return buildProgressCardPayload(items, truncated, agent, lang, state, 0, 0, 0)
}

func buildProgressCardPayload(items []ProgressCardEntry, truncated bool, agent string, lang Language, state ProgressCardState, steps, elapsedSec, lineLen int) string {
	cleaned := make([]ProgressCardEntry, 0, len(items))
	for _, item := range items {
		text := strings.TrimSpace(item.Text)
		if text == "" && item.Kind != ProgressEntryToolUse && item.Kind != ProgressEntryToolResult {
			continue
		}
		kind := item.Kind
		if kind == "" {
			kind = ProgressEntryInfo
		}
		cleaned = append(cleaned, ProgressCardEntry{
			Kind:     kind,
			Text:     text,
			Tool:     strings.TrimSpace(item.Tool),
			Status:   strings.TrimSpace(item.Status),
			ExitCode: item.ExitCode,
			Success:  item.Success,
		})
	}
	if len(cleaned) == 0 {
		return ""
	}
	if state == "" {
		state = ProgressCardStateRunning
	}
	payload := ProgressCardPayload{
		Version:    2,
		Agent:      strings.TrimSpace(agent),
		Lang:       string(lang),
		State:      state,
		Items:      cleaned,
		Truncated:  truncated,
		Steps:      steps,
		ElapsedSec: elapsedSec,
		LineLen:    lineLen,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return ProgressCardPayloadPrefix + string(b)
}

// ParseProgressCardPayload decodes a structured progress payload.
func ParseProgressCardPayload(content string) (*ProgressCardPayload, bool) {
	if !strings.HasPrefix(content, ProgressCardPayloadPrefix) {
		return nil, false
	}
	raw := strings.TrimPrefix(content, ProgressCardPayloadPrefix)
	var payload ProgressCardPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, false
	}
	legacy := make([]string, 0, len(payload.Entries))
	for _, entry := range payload.Entries {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			legacy = append(legacy, entry)
		}
	}
	items := make([]ProgressCardEntry, 0, len(payload.Items))
	for _, item := range payload.Items {
		item.Text = strings.TrimSpace(item.Text)
		item.Tool = strings.TrimSpace(item.Tool)
		item.Status = strings.TrimSpace(item.Status)
		if item.Text == "" && item.Kind != ProgressEntryToolUse && item.Kind != ProgressEntryToolResult {
			continue
		}
		if item.Kind == "" {
			item.Kind = ProgressEntryInfo
		}
		items = append(items, item)
	}
	if len(items) == 0 && len(legacy) > 0 {
		for _, entry := range legacy {
			items = append(items, ProgressCardEntry{
				Kind: inferLegacyEntryKind(entry),
				Text: entry,
			})
		}
	}
	if len(items) == 0 && len(legacy) == 0 {
		return nil, false
	}
	if payload.State == "" {
		payload.State = ProgressCardStateRunning
	}
	payload.Items = items
	payload.Entries = legacy
	if len(payload.Entries) == 0 && len(payload.Items) > 0 {
		payload.Entries = make([]string, 0, len(payload.Items))
		for _, item := range payload.Items {
			payload.Entries = append(payload.Entries, item.Text)
		}
	}
	return &payload, true
}

func inferLegacyEntryKind(entry string) ProgressCardEntryKind {
	switch {
	case strings.HasPrefix(entry, "💭"):
		return ProgressEntryThinking
	case strings.HasPrefix(entry, "🔧"), strings.Contains(entry, "**Tool #"):
		return ProgressEntryToolUse
	case strings.HasPrefix(entry, "🧾"):
		return ProgressEntryToolResult
	case strings.HasPrefix(entry, "❌"):
		return ProgressEntryError
	default:
		return ProgressEntryInfo
	}
}

// compactProgressWriter coalesces intermediate progress (thinking/tool-use)
// into one editable message for platforms that support message updates.
type compactProgressWriter struct {
	// hidden: a scheduled turn in a chat channel (no user waiting): steps go nowhere, no card
	// is posted (hideForScheduled).
	hidden bool

	ctx       context.Context
	platform  Platform
	replyCtx  any
	transform func(string) string

	starter PreviewStarter
	updater MessageUpdater
	handle  any

	enabled    bool
	failed     bool
	style      string
	usePayload bool

	content    string
	entries    []string
	items      []ProgressCardEntry
	state      ProgressCardState
	agentName  string
	lang       Language
	truncated  bool
	lastSent   string
	maxEntries int
	lineLen    int
	hideThink  bool
	steps      int
	startedAt  time.Time
	// maomao fork: called with every item the card shows (the channel task
	// board's "当前步骤"); nil = none.
	onStep func(ProgressCardEntry)
	// maomao fork: the same card in the thread of the task card this turn works on (user 10-30
	// 「点开这个任务子频道可以看到他具体在干什么」); mirrorFor finds it once that card has a thread.
	mirror    *compactProgressWriter
	mirrorFor func() *compactProgressWriter
	// maomao fork: the agent's own words (narration between steps) also go here as messages of
	// their own — the task thread shows them under its card, so the course reads in stages and
	// not only as tool calls (#2099; user 11-27 「他那帖子那边也没中间过程啊」). nil = none.
	onNote func(taskPostKind, string) // the task post: taskPoster decides what of it is posted
	// moved: the card now lives only in that thread; this one was taken down (user 10-30: one
	// task's three cards become the one in its thread). Steps still feed onStep.
	moved bool
	// maomao fork: the "等子 agent" line currently in items/entries ("" = none), plus the
	// snapshot saved before entering wait state so ClearSubAgentWait can restore items evicted
	// by maxEntries=1 instead of leaving an empty payload.
	waitText         string
	waitFallback     string
	preWaitItems     []ProgressCardEntry
	preWaitEntries   []string
	preWaitTruncated bool

	// Throttle message edits to avoid platform rate limits (e.g. Discord ~5 edits/5s).
	minUpdateInterval time.Duration
	lastUpdateAt      time.Time
	// lastWaitText preserves the latest wait line text so Finalize can fall back to a
	// finalized payload if ClearSubAgentWait emptied items on a platform without PreviewCleaner.
	lastWaitText string
}

func normalizeProgressStyle(style string) string {
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "", progressStyleLegacy:
		return progressStyleLegacy
	case progressStyleCompact:
		return progressStyleCompact
	case progressStyleCard:
		return progressStyleCard
	default:
		return progressStyleLegacy
	}
}

func progressStyleForPlatform(p Platform) string {
	ps := progressStyleLegacy
	if sp, ok := p.(ProgressStyleProvider); ok {
		ps = normalizeProgressStyle(sp.ProgressStyle())
	}
	return ps
}

type progressStyleHintProvider interface {
	progressStyleHint() string
}

type progressCardPayloadHintProvider interface {
	supportsProgressCardPayloadHint() bool
}

func progressStyleForTarget(p Platform, replyCtx any) string {
	if hint, ok := replyCtx.(progressStyleHintProvider); ok {
		return normalizeProgressStyle(hint.progressStyleHint())
	}
	return progressStyleForPlatform(p)
}

func progressCardPayloadForTarget(p Platform, replyCtx any) bool {
	if hint, ok := replyCtx.(progressCardPayloadHintProvider); ok {
		return hint.supportsProgressCardPayloadHint()
	}
	if cap, ok := p.(ProgressCardPayloadSupport); ok {
		return cap.SupportsProgressCardPayload()
	}
	return false
}

// SuppressStandaloneToolResultEvent is true when a platform opts into progress
// styling (ProgressStyleProvider) but uses legacy mode. In that case tool_use
// lines are still shown, but a separate chat message for EventToolResult is
// skipped to avoid duplicate noise (e.g. Codex structured tool results on Feishu).
// Platforms without ProgressStyleProvider keep showing standalone tool results.
func SuppressStandaloneToolResultEvent(p Platform) bool {
	_, ok := p.(ProgressStyleProvider)
	if !ok {
		return false
	}
	return progressStyleForPlatform(p) == progressStyleLegacy
}

// progressCardMaxEntries — maomao fork: the card shows one refreshed line, like a progress bar (upstream 10).
var progressCardMaxEntries = 1

func newCompactProgressWriter(ctx context.Context, p Platform, replyCtx any, agentName string, lang Language, transform func(string) string) *compactProgressWriter {
	w := &compactProgressWriter{
		ctx:        ctx,
		platform:   p,
		replyCtx:   replyCtx,
		transform:  transform,
		style:      progressStyleForTarget(p, replyCtx),
		state:      ProgressCardStateRunning,
		agentName:  normalizeProgressAgentLabel(agentName),
		lang:       lang,
		maxEntries: progressCardMaxEntries,
		startedAt:  time.Now(),
	}
	if throttler, ok := p.(ProgressUpdateThrottler); ok {
		w.minUpdateInterval = throttler.ProgressUpdateInterval()
	}
	if sizer, ok := p.(ProgressCardSizer); ok {
		if n := sizer.ProgressCardEntries(); n > 1 {
			w.maxEntries = n
			w.lineLen = sizer.ProgressCardLineLen()
		}
		w.hideThink = sizer.ProgressCardHideThinking()
	}
	if w.style != progressStyleCompact && w.style != progressStyleCard {
		slog.Debug("progress writer disabled: unsupported style", "platform", p.Name(), "style", w.style)
		return w
	}
	updater, ok := p.(MessageUpdater)
	if !ok {
		slog.Debug("progress writer disabled: platform has no MessageUpdater", "platform", p.Name(), "style", w.style)
		return w
	}
	w.enabled = true
	w.updater = updater
	if starter, ok := p.(PreviewStarter); ok {
		w.starter = starter
	}
	if w.style == progressStyleCard {
		if progressCardPayloadForTarget(p, replyCtx) {
			w.usePayload = true
		}
	}
	slog.Debug("progress writer enabled", "platform", p.Name(), "style", w.style, "use_payload", w.usePayload)
	return w
}

// quietMainTeamProgress keeps the team's public chat readable when the
// platform is using its implicit card default. Workspace turns retain the
// configured detailed card. An explicit progress_style always wins.
func quietMainTeamProgress(e *Engine, session string, p Platform, w *compactProgressWriter) {
	if e == nil || e.team == nil || workspaceDisplay(e, session) || w == nil || w.style != progressStyleCard {
		return
	}
	if explicit, ok := p.(ProgressStyleExplicitProvider); ok && explicit.ProgressStyleExplicit() {
		return
	}
	w.style = progressStyleCompact
	w.usePayload = false
	w.hideThink = true
}

// progressAgentName: the CLI a progress card names. An ACP agent that stands in for another CLI (an app's
// own agent, e.g. a team that runs the role) is at work, not that CLI: its card carries the name the app
// gave it (options display_name), and the CLI's name only when the app gave none.
func progressAgentName(a Agent) string {
	if n := standsInFor(a); n != "" {
		if d, ok := a.(interface{ CLIDisplayName() string }); ok && strings.TrimSpace(d.CLIDisplayName()) != "" {
			return d.CLIDisplayName()
		}
		return n
	}
	return a.Name()
}

func standsInFor(a Agent) string {
	if s, ok := a.(interface{ StandsInFor() string }); ok {
		return s.StandsInFor()
	}
	return ""
}

func normalizeProgressAgentLabel(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "agent":
		return "Agent"
	case "codex":
		return "Codex"
	case "claudecode", "claude-code", "cc":
		return "CC"
	case "gemini":
		return "Gemini"
	case "cursor":
		return "Cursor"
	case "qoder":
		return "Qoder"
	case "iflow":
		return "iFlow"
	case "opencode":
		return "OpenCode"
	case "pi":
		return "PI"
	default:
		n := strings.TrimSpace(name)
		if n == "" {
			return "Agent"
		}
		if n[0] >= utf8.RuneSelf { // a name that is not Latin (「团队」) has no first letter to raise
			return n
		}
		return strings.ToUpper(n[:1]) + n[1:]
	}
}

// Append appends one progress item and updates the in-place message.
// Returns true when compact rendering handled this item; false means caller
// should fallback to legacy per-event send.
func (w *compactProgressWriter) Append(item string) bool {
	return w.AppendEvent(ProgressEntryInfo, item, "", item)
}

// AppendEvent appends one typed progress event and updates the in-place message.
// fallback is used for compact/plain rendering when style-specific rendering is not available.
func (w *compactProgressWriter) AppendEvent(kind ProgressCardEntryKind, text string, tool string, fallback string) bool {
	return w.AppendStructured(ProgressCardEntry{
		Kind: kind,
		Text: text,
		Tool: tool,
	}, fallback)
}

// AppendStructured handles one structured progress event. A true result means
// the caller must not send its raw fallback, not necessarily that delivery
// succeeded: a card transport failure must not widen tool or thinking
// visibility to chat.
func (w *compactProgressWriter) AppendStructured(item ProgressCardEntry, fallback string) bool {
	if w != nil && w.hidden {
		return true // swallowed: neither a card nor the raw fallback line
	}
	if m := w.mirrorWriter(); m != nil {
		m.AppendStructured(item, fallback)
	}
	handled := w.appendEntry(item, fallback, taskPostStage)
	if !handled && w.style == progressStyleCard {
		switch item.Kind {
		case ProgressEntryThinking, ProgressEntryToolUse, ProgressEntryToolResult:
			return true
		}
	}
	return handled
}

// appendEntry adds one entry to this writer only and tells the task post what kind it is: a
// line written once (taskPostStage) or state redrawn in place (taskPostLive, the wait line).
// What reaches the post is decided by taskPoster alone (#2133).
func (w *compactProgressWriter) appendEntry(item ProgressCardEntry, fallback string, postKind taskPostKind) bool {
	// Hidden thinking is dropped before anything else, so a failed or disabled
	// card never hands it back to the caller to post in chat.
	if w.hideThink && item.Kind == ProgressEntryThinking {
		return true
	}
	if !w.enabled || w.failed {
		return false
	}
	if item.Kind == ProgressEntryToolResult {
		item.Text = StripModelOnlyToolText(item.Text)
		fallback = StripModelOnlyToolText(fallback)
	}
	text := strings.TrimSpace(item.Text)
	fallback = strings.TrimSpace(fallback)
	if text == "" && fallback == "" && item.Kind != ProgressEntryToolUse && item.Kind != ProgressEntryToolResult {
		return true
	}
	if text == "" {
		text = fallback
	}
	if fallback == "" {
		fallback = text
	}
	switch item.Kind {
	case ProgressEntryThinking, ProgressEntryError, ProgressEntryInfo:
		if w.transform != nil {
			text = w.transform(text)
			fallback = w.transform(fallback)
		}
	}
	kind := item.Kind
	if kind == "" {
		kind = ProgressEntryInfo
	}
	item.Kind = kind
	item.Text = text
	item.Tool = strings.TrimSpace(item.Tool)
	item.Status = strings.TrimSpace(item.Status)
	if w.onStep != nil {
		w.onStep(item)
	}
	if w.onNote != nil && item.Kind == ProgressEntryInfo && text != "" {
		w.onNote(postKind, text)
	}

	switch w.style {
	case progressStyleCard:
		if postKind != taskPostLive {
			w.preWaitItems, w.preWaitEntries, w.preWaitTruncated = nil, nil, false
		}
		if item.Kind == ProgressEntryToolUse {
			w.steps++
		}
		w.items = append(w.items, item)
		w.entries = append(w.entries, fallback)
		truncated := false
		if w.maxEntries > 0 && len(w.items) > w.maxEntries {
			w.items = w.items[len(w.items)-w.maxEntries:]
			if len(w.entries) > w.maxEntries {
				w.entries = w.entries[len(w.entries)-w.maxEntries:]
			}
			truncated = true
		} else if w.maxEntries > 0 && len(w.entries) > w.maxEntries {
			w.entries = w.entries[len(w.entries)-w.maxEntries:]
			truncated = true
		}
		w.truncated = truncated
		if !w.renderCard() {
			return false
		}
	default:
		if w.content == "" {
			w.content = fallback
		} else {
			w.content += "\n\n" + fallback
		}
		w.content = trimCompactProgressText(w.content, compactProgressMaxChars)
	}
	return w.push()
}

// renderCard rebuilds w.content from the card items/entries.
func (w *compactProgressWriter) renderCard() bool {
	if w.usePayload {
		w.content = w.payload()
		if w.content == "" {
			slog.Warn("progress writer: failed to build structured payload", "platform", w.platform.Name())
			w.failed = true
			return false
		}
		return true
	}
	w.content = renderCardProgressMarkdownFallback(w.entries, w.truncated)
	w.content = trimCompactProgressText(w.content, compactProgressMaxChars)
	return true
}

// push sends or edits the message with w.content (throttled edits).
func (w *compactProgressWriter) push() bool {
	if w.content == w.lastSent || w.moved {
		w.lastSent = w.content
		return true
	}

	if w.handle == nil {
		if w.starter != nil {
			callCtx, cancel := w.withAPITimeout()
			handle, err := authorizedOutputValue(callCtx, func() (any, error) { return w.starter.SendPreviewStart(callCtx, w.replyCtx, w.content) })
			cancel()
			if err != nil || handle == nil {
				slog.Warn("progress writer: SendPreviewStart failed", "platform", w.platform.Name(), "style", w.style, "error", err, "handle_nil", handle == nil)
				w.failed = true
				return false
			}
			w.handle = handle
			w.lastSent = w.content
			w.lastUpdateAt = time.Now()
			return true
		}
		callCtx, cancel := w.withAPITimeout()
		err := authorizedOutput(callCtx, func() error { return w.platform.Send(callCtx, w.replyCtx, w.content) })
		cancel()
		if err != nil {
			slog.Warn("progress writer: initial Send failed", "platform", w.platform.Name(), "style", w.style, "error", err)
			w.failed = true
			return false
		}
		w.handle = w.replyCtx
		w.lastSent = w.content
		w.lastUpdateAt = time.Now()
		return true
	}

	if w.minUpdateInterval > 0 && time.Since(w.lastUpdateAt) < w.minUpdateInterval {
		return true
	}

	callCtx, cancel := w.withAPITimeout()
	err := authorizedOutput(callCtx, func() error { return w.updater.UpdateMessage(callCtx, w.handle, w.content) })
	cancel()
	if err != nil {
		slog.Warn("progress writer: UpdateMessage failed", "platform", w.platform.Name(), "style", w.style, "error", err)
		w.failed = true
		return false
	}
	w.lastSent = w.content
	w.lastUpdateAt = time.Now()
	return true
}

// ShowSubAgentWait — maomao fork: while the turn waits for a foreground
// sub-agent, keep one "等子 agent：…" line as the newest item, replacing it on
// every refresh, so the elapsed time and the sub-agent's current step keep
// moving instead of the card stopping at "🔧 Agent". Any earlier wait line is
// removed first, wherever other steps have pushed it.
func (w *compactProgressWriter) ShowSubAgentWait(text string) bool {
	if w.hidden {
		return true
	}
	if m := w.mirrorWriter(); m != nil {
		m.ShowSubAgentWait(text)
	}
	if !w.enabled || w.failed || w.style != progressStyleCard {
		return false
	}
	if w.waitText == "" {
		w.preWaitItems = append([]ProgressCardEntry(nil), w.items...)
		w.preWaitEntries = append([]string(nil), w.entries...)
		w.preWaitTruncated = w.truncated
	} else {
		w.removeWaitLine()
	}
	// The wait line is state redrawn in place on every tick (#2121/#2133, user 11-29 「每秒都记一次数」).
	ok := w.appendEntry(ProgressCardEntry{Kind: ProgressEntryInfo, Text: text}, text, taskPostLive)
	if ok && len(w.items) > 0 && len(w.entries) > 0 {
		w.waitText = w.items[len(w.items)-1].Text
		w.waitFallback = w.entries[len(w.entries)-1]
		w.lastWaitText = w.waitText
	}
	return ok
}

// ClearSubAgentWait removes the wait line once no foreground sub-agent runs.
func (w *compactProgressWriter) ClearSubAgentWait() bool {
	if m := w.mirrorWriter(); m != nil {
		m.ClearSubAgentWait()
	}
	if !w.enabled || w.failed || w.style != progressStyleCard || w.handle == nil {
		return false
	}
	if w.waitText != "" {
		w.removeWaitLine()
		if len(w.items) == 0 && len(w.preWaitItems) > 0 {
			w.items = w.preWaitItems
			w.entries = w.preWaitEntries
			w.truncated = w.preWaitTruncated
		}
		w.preWaitItems, w.preWaitEntries, w.preWaitTruncated = nil, nil, false
		if len(w.items) == 0 {
			// Wait line was the only item on the card (initial wait before the first step).
			// Keep the card alive so subsequent steps update it (or DropEmpty deletes a
			// 0-step card) instead of failing renderCard() on an empty payload.
			return true
		}
		if !w.renderCard() {
			return false
		}
	} else if w.content == w.lastSent {
		return true
	}
	// Also retries an edit the throttle held back on an earlier tick.
	return w.push()
}

func (w *compactProgressWriter) removeWaitLine() {
	if w.waitText == "" {
		return
	}
	items := w.items[:0]
	for _, it := range w.items {
		if !(it.Kind == ProgressEntryInfo && it.Text == w.waitText) {
			items = append(items, it)
		}
	}
	w.items = items
	entries := w.entries[:0]
	for _, en := range w.entries {
		if en != w.waitFallback {
			entries = append(entries, en)
		}
	}
	w.entries = entries
	w.waitText, w.waitFallback = "", ""
}

// Finalize updates card progress state (running/completed/failed) without
// appending a new progress entry.
// hideForScheduled: a cron/timer turn in a chat channel has no user waiting on it (#1188), so it
// shows no progress card. Opened and only retracted at its NO_REPLY, the card of the lead's
// acceptance turn showed an outside user 「Codex·处理中 第 26 步」 for two minutes (agentm 11-10
// 15:39). A workspace's turns keep theirs: the user watches the work there.
func (w *compactProgressWriter) hideForScheduled() {
	if w != nil {
		w.hidden = true
	}
}

func (w *compactProgressWriter) Finalize(state ProgressCardState) bool {
	if w.hidden {
		return false
	}
	if w.mirror != nil {
		ok := w.mirror.Finalize(state)
		if w.moved {
			return ok
		}
	}
	if !w.enabled || w.failed || w.style != progressStyleCard || !w.usePayload || w.handle == nil {
		return false
	}
	if state == "" {
		state = ProgressCardStateCompleted
	}
	if w.state == state {
		return true
	}
	w.state = state
	w.content = w.payload()
	if w.content == "" {
		// Card was opened solely for a transient wait line (ShowSubAgentWait) that was later
		// cleared by ClearSubAgentWait, and the turn finished with 0 real steps (no tools).
		// Drop the empty wait card so it never stays stuck at "处理中 第 0 步"; if the platform
		// cannot delete it, fall back to a finalized payload so its state still flips.
		if cleaner, ok := w.platform.(PreviewCleaner); ok {
			callCtx, cancel := w.withAPITimeout()
			err := authorizedOutput(callCtx, func() error { return cleaner.DeletePreviewMessage(callCtx, w.handle) })
			cancel()
			if err == nil {
				w.handle = nil
				w.moved = true
				return true
			}
			slog.Debug("progress writer: deleting empty wait card on finalize failed", "platform", w.platform.Name(), "error", err)
		}
		if fallback := strings.TrimSpace(w.lastWaitText); fallback != "" {
			w.content = buildProgressCardPayload(
				[]ProgressCardEntry{{Kind: ProgressEntryInfo, Text: fallback}},
				w.truncated, w.agentName, w.lang, w.state,
				w.steps, int(time.Since(w.startedAt).Seconds()), w.lineLen,
			)
		}
	}
	if w.content == "" || w.content == w.lastSent {
		return w.content != ""
	}
	callCtx, cancel := w.withAPITimeout()
	err := authorizedOutput(callCtx, func() error { return w.updater.UpdateMessage(callCtx, w.handle, w.content) })
	cancel()
	if err != nil {
		slog.Warn("progress writer: Finalize UpdateMessage failed", "platform", w.platform.Name(), "style", w.style, "error", err)
		w.failed = true
		return false
	}
	w.lastSent = w.content
	return true
}

// Retract takes the card down because the turn ended with NO_REPLY: the user should see
// nothing for a turn that says nothing (#1159, user 11-07「为什么现在时不时来一个思考」 —
// #1147 only rewrote the footer, the card stayed). The thread copy goes too. A platform
// that cannot delete keeps the card and gets the silent footer instead.
func (w *compactProgressWriter) Retract() {
	if w.mirror != nil {
		w.mirror.Retract()
	}
	if w.moved || w.handle == nil {
		return
	}
	if cleaner, ok := w.platform.(PreviewCleaner); ok {
		callCtx, cancel := w.withAPITimeout()
		err := authorizedOutput(callCtx, func() error { return cleaner.DeletePreviewMessage(callCtx, w.handle) })
		cancel()
		if err == nil {
			w.handle = nil
			w.moved = true
			return
		}
		slog.Debug("progress writer: retract on silent turn failed, keeping the card", "platform", w.platform.Name(), "error", err)
	}
	w.Finalize(ProgressCardStateSilent)
}

// DropEmpty takes down a card that ended at 0 steps: the turn used no tool, so the card says
// nothing the reply does not (user 11-15「怎么感觉还是回两遍呢」, DSH DM: a 「已完成 第 0 步」
// card before every reply). A platform that cannot delete keeps it.
func (w *compactProgressWriter) DropEmpty() {
	if w.steps > 0 || w.moved || w.handle == nil {
		return
	}
	cleaner, ok := w.platform.(PreviewCleaner)
	if !ok {
		return
	}
	callCtx, cancel := w.withAPITimeout()
	err := authorizedOutput(callCtx, func() error { return cleaner.DeletePreviewMessage(callCtx, w.handle) })
	cancel()
	if err != nil {
		slog.Debug("progress writer: dropping the 0-step card failed, keeping it", "platform", w.platform.Name(), "error", err)
		return
	}
	w.handle = nil
	w.moved = true
}

func (w *compactProgressWriter) withAPITimeout() (context.Context, context.CancelFunc) {
	if _, hasDeadline := w.ctx.Deadline(); hasDeadline {
		return w.ctx, func() {}
	}
	return context.WithTimeout(w.ctx, compactProgressAPITimeout)
}

func renderCardProgressMarkdownFallback(entries []string, truncated bool) string {
	var b strings.Builder
	b.WriteString("⏳ **Progress**\n")
	if truncated {
		b.WriteString("_Showing latest updates only._\n")
	}
	for i, entry := range entries {
		b.WriteString("\n")
		b.WriteString(strconv.Itoa(i + 1))
		b.WriteString(". ")
		b.WriteString(strings.ReplaceAll(entry, "\n", "\n   "))
	}
	return b.String()
}

func trimCompactProgressText(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	s = strings.TrimPrefix(s, "…\n")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	rs := []rune(s)
	tail := strings.TrimLeft(string(rs[len(rs)-maxRunes:]), "\n")
	return "…\n" + tail
}

func (w *compactProgressWriter) payload() string {
	return buildProgressCardPayload(w.items, w.truncated, w.agentName, w.lang, w.state,
		w.steps, int(time.Since(w.startedAt).Seconds()), w.lineLen)
}

// mirrorWriter is the thread copy of this card, looked up until the task card has a thread.
func (w *compactProgressWriter) mirrorWriter() *compactProgressWriter {
	if w.mirror == nil && w.mirrorFor != nil {
		if w.mirror = w.mirrorFor(); w.mirror != nil {
			w.mirror.ctx = w.ctx
			w.mirrorFor = nil
			w.moveToMirror()
		}
	}
	return w.mirror
}

// moveToMirror starts the thread copy with the steps shown so far. This card stays where it is:
// the workspace keeps its card and the task post holds a copy (workspace_display.go; user 11-30
// 「我任务卡也没了」 — the 10-30 move took the workspace's card down).
func (w *compactProgressWriter) moveToMirror() {
	m := w.mirror
	if w.style != progressStyleCard || m.style != progressStyleCard {
		return
	}
	if len(w.items) > 0 {
		m.items = append([]ProgressCardEntry(nil), w.items...)
		m.entries = append([]string(nil), w.entries...)
		m.steps, m.truncated, m.startedAt = w.steps, w.truncated, w.startedAt
		if m.renderCard() {
			m.push()
		}
	}
}

// Active reports whether this writer renders progress in place (maomao fork).
func (w *compactProgressWriter) Active() bool {
	return w != nil && w.enabled && !w.failed
}

// modelOnlyMarkers are phrases with which an agent's harness tells the model
// that a piece of a tool result is for the model only (e.g. Claude Code's
// Agent tool: "(This tool result is internal metadata — never quote …)").
var modelOnlyMarkers = []string{
	"internal metadata",
	"do not mention it to user",
	"do not mention this to the user",
	"never quote",
	"for your use only",
}

// modelOnlyKeys are the key lines such notes carry (agent IDs, the paths of
// background output files).
var modelOnlyKeys = []string{"agentid:", "agent_id:", "output_file:", "outputfile:", "task_id:"}

var systemReminderBlock = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// StripModelOnlyToolText removes from a tool result the text the harness
// meant for the model only — <system-reminder> blocks, sentences or
// parentheticals that declare themselves internal, and ID/output-file key
// lines — so the progress card never shows it in any view (maomao fork;
// user 2026-10-23 screenshot: "Async agent launched successfully. (This tool
// result is internal metadata — never quote … agentId: …)" on the card).
func StripModelOnlyToolText(s string) string {
	if s == "" {
		return s
	}
	s = systemReminderBlock.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, line := range lines {
		lower := strings.ToLower(line)
		trimmed := strings.TrimSpace(lower)
		if trimmed == "" {
			out = append(out, line)
			continue
		}
		skip := false
		for _, k := range modelOnlyKeys {
			if strings.HasPrefix(trimmed, k) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		cut := -1
		for _, m := range modelOnlyMarkers {
			if i := strings.Index(lower, m); i >= 0 && (cut < 0 || i < cut) {
				cut = i
			}
		}
		if cut >= 0 {
			// Drop from the start of the parenthetical or sentence holding the marker.
			start := 0
			if j := strings.LastIndex(lower[:cut], "("); j >= 0 {
				start = j
			} else if j := strings.LastIndexAny(lower[:cut], ".!?。"); j >= 0 {
				start = j + 1
			}
			line = strings.TrimSpace(line[:start])
			if line == "" {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// errorTurnCardState is the card end state for a turn that ended with an agent
// error: an interrupted turn (/stop or gate abort) is "aborted", not "failed".
func errorTurnCardState(cancelled bool) ProgressCardState {
	if cancelled {
		return ProgressCardStateAborted
	}
	return ProgressCardStateFailed
}

// BuildProgressCardPayload encodes progress entries into a transport string.
// This legacy builder keeps compatibility with old callers that only send text.
func BuildProgressCardPayload(entries []string, truncated bool) string {
	cleaned := make([]string, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			cleaned = append(cleaned, entry)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	payload := ProgressCardPayload{
		Entries:   cleaned,
		Truncated: truncated,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return ProgressCardPayloadPrefix + string(b)
}
