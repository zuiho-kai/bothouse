package core

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// maomao fork: channel backfill. The agent only ever sees the messages cc-connect
// hands it, so anything that never reached it (sent while cc-connect was down,
// silenced by the gate, dropped as empty, or said by a teammate) is invisible.
// Before each turn the engine re-reads the channel since the last message this
// session saw and prepends what the agent missed, in channel order.

// ChannelHistoryMessage is one message read back from a platform channel.
type ChannelHistoryMessage struct {
	ID     string
	Author string
	// AuthorID: the author's platform id (the ten-minute watch matches a task's owner by it).
	AuthorID    string
	IsBot       bool
	IsSelf      bool // sent by this bot
	ReplyToSelf bool
	// FromTurn: carries the agent's own text (maomao fork, AgentReplyMarker).
	// The agent has these in its session; any other post under this bot's
	// name (cron --exec output, relay answers, status lines) never went through it.
	FromTurn bool
	Content  string
	// MentionIDs: platform ids of the users the post @-ed (Discord m.Mentions); Content may have
	// the mentions replaced by names, so scripts match a teammate by id here.
	MentionIDs []string
	Time       time.Time
	// Attachments of the post (maomao fork): backfill downloads the images of the
	// posts it shows and hands them to the agent as images, files go to disk.
	Attachments []ChannelHistoryAttachment
}

// ChannelHistoryAttachment is one attachment of a ChannelHistoryMessage (maomao fork).
type ChannelHistoryAttachment struct {
	URL         string
	FileName    string
	ContentType string
	Width       int // > 0 with Height for images whose ContentType is empty
	Height      int
	Size        int // bytes as the platform reports it (0 = unknown): picks images before downloading
}

// isImage mirrors the Discord classifier for live messages (classifyAttachments).
func (a ChannelHistoryAttachment) isImage() bool {
	ct := strings.ToLower(a.ContentType)
	return strings.HasPrefix(ct, "image/") || ct == "" && a.Width > 0 && a.Height > 0
}

// AgentReplyMarker is implemented by platforms that track which posts carry
// the agent's own text (maomao fork). The engine marks the reply context of
// every send that delivers agent output; status lines, errors and command
// replies go out unmarked, so channel backfill still shows them to the agent.
type AgentReplyMarker interface {
	MarkAgentReply(replyCtx any) any
}

// SessionAgentReplyMarker records delivered agent output in its owning context.
type SessionAgentReplyMarker interface {
	MarkSessionAgentReply(replyCtx any, record func(string)) any
}

// FinalReplyMarker is implemented by platforms that treat a turn's final answer differently from
// its interim posts (maomao fork: a sub's final answer to lead-dispatched work pings the lead).
type FinalReplyMarker interface {
	MarkFinalReply(replyCtx any) any
}

// InjectedReplyMerger is implemented by platforms whose reply context carries facts about the
// trigger that must survive a message being injected into a running turn (maomao fork: the
// lead-dispatched mark behind lead_return.go). The turn keeps answering its own trigger; the
// platform folds in what the injected message's context says (Discord's keepLead does the same
// for a burst of the lead's messages merged into one turn).
type InjectedReplyMerger interface {
	MergeInjectedReply(turnCtx, injectedCtx any) any
}

// mergeInjectedReplies folds the reply contexts of messages injected into the running turn into
// that turn's reply context, oldest first, when p supports it.
func mergeInjectedReplies(p Platform, replyCtx any, injected []*injectedReply) any {
	m, ok := p.(InjectedReplyMerger)
	if !ok {
		return replyCtx
	}
	for _, in := range injected {
		replyCtx = m.MergeInjectedReply(replyCtx, in.ctx)
	}
	return replyCtx
}

// markFinalReply marks replyCtx as carrying the turn's final answer (and agent output).
func markFinalReply(p Platform, replyCtx any, sessions ...*Session) any {
	replyCtx = markAgentReply(p, replyCtx, sessions...)
	if sideSession(sessions) {
		return replyCtx // see markAgentReply
	}
	if m, ok := p.(FinalReplyMarker); ok {
		return m.MarkFinalReply(replyCtx)
	}
	return replyCtx
}

// markAgentReply marks replyCtx as carrying agent output when p supports it.
func markAgentReply(p Platform, replyCtx any, sessions ...*Session) any {
	if m, ok := p.(SessionAgentReplyMarker); ok && len(sessions) > 0 && sessions[0] != nil {
		replyCtx = m.MarkSessionAgentReply(replyCtx, sessions[0].AgentReplyRecorder())
	}
	if sideSession(sessions) {
		// A cron/timer side session's posts were never in the channel's main session, so they
		// must not be marked as the agent's own text: channel backfill skips marked posts, and
		// the main session never saw the 06:30 review it had posted (2026-11-03, #1002).
		return replyCtx
	}
	if m, ok := p.(AgentReplyMarker); ok {
		return m.MarkAgentReply(replyCtx)
	}
	return replyCtx
}

func sideSession(sessions []*Session) bool {
	return len(sessions) > 0 && sessions[0] != nil && sessions[0].Side
}

// SystemNoticeMarker is implemented by platforms that post cc-connect's own
// notices somewhere other than the agent's text (maomao fork: Discord
// aux_channels). The engine marks the reply context of the ♻️ new-session
// notice, the ⏰ cron/timer start notice and the ⏳ capacity cooldown notices;
// everything else (agent output, cron/timer results, errors, command replies)
// goes out unmarked and stays where it is.
type SystemNoticeMarker interface {
	MarkSystemNotice(replyCtx any) any
}

// markSystemNotice marks replyCtx as carrying a cc-connect notice when p supports it.
func markSystemNotice(p Platform, replyCtx any) any {
	if m, ok := p.(SystemNoticeMarker); ok {
		return m.MarkSystemNotice(replyCtx)
	}
	return replyCtx
}

// ChannelHistoryReader is implemented by platforms that can read channel history.
// It returns up to limit messages posted before beforeID, oldest first.
type ChannelHistoryReader interface {
	ChannelHistory(channelID, beforeID string, limit int) ([]ChannelHistoryMessage, error)
}

const (
	backfillFetchLimit  = 50
	backfillFirstWindow = 3 * time.Hour // no last-seen mark yet: how far back to look
	// An explicit history question is allowed to revisit the recent channel window,
	// including posts a previous turn already marked seen.
	backfillHistoryWindow = 24 * time.Hour
	backfillMaxMsgRunes   = 2000 // a Discord post at most: a cron digest must not lose its second half
	// Source: caps cold-turn scrollback context to recent messages (~4k runes instead of 8k).
	backfillMaxTotalRune    = 4000
	backfillBotExcerptRunes = 320
	backfillBotSplitWindow  = 30 * time.Second
)

// historyQuestion is deliberately conservative. A reply or quoted message already
// carries its target. These words cover an explicit request to revisit prior events,
// while ordinary questions continue to use the light recent-context path.
func historyQuestion(content string, ref *MessageReference) bool {
	if ref != nil && ref.Full != "" {
		content = strings.Replace(content, ref.Full, "", 1)
	}
	text := strings.ToLower(strings.TrimSpace(content))
	has := func(terms ...string) bool {
		for _, term := range terms {
			if strings.Contains(text, term) {
				return true
			}
		}
		return false
	}
	if has("发生了什么", "回顾一下", "还记得", "what happened", "do you remember") {
		return true
	}
	// A date or the word "history" alone does not ask for channel history.
	past := has("之前", "以前", "上次", "那次", "刚才", "刚刚", "昨天", "earlier", "previous", "last time", "yesterday")
	records := has("聊天记录", "历史消息", "对话记录", "聊天历史", "chat history", "message history")
	return (past || records) && has("说了什么", "说的什么", "怎么说", "聊了什么", "聊到哪", "讨论了什么",
		"决定是什么", "怎么定", "做了什么", "回顾", "回忆", "查一下", "查查", "翻一下", "找一下", "总结",
		"what did we", "what did you", "what did i", "recap", "look up", "show me", "summarize")
}

// Only clean bridge-generated status text on bot posts. Keep human quotes,
// ordinary Markdown and actual error reports unchanged.
func backfillBotText(text string) string {
	if strings.Contains(text, "📬") {
		first, rest, _ := strings.Cut(text, "\n")
		for lang, queued := range messages[MsgMessageQueued] {
			// Some platforms prepend a reply excerpt before the acknowledgement.
			if first == queued || strings.HasSuffix(first, "] "+queued) {
				prefix, _, _ := strings.Cut(messages[MsgMessageQueuedWaiting][lang], "%s")
				if rest == "" || prefix != "" && strings.HasPrefix(rest, prefix) {
					return ""
				}
			}
		}
	}
	last := strings.LastIndexByte(text, '\n') + 1
	footer := text[last:]
	if agentFooterLineRe.MatchString(footer) {
		return strings.TrimSpace(text[:last])
	}
	if strings.HasPrefix(footer, "*") && strings.HasSuffix(footer, "*") && strings.Contains(footer, " · ") {
		if strings.HasPrefix(footer, "*[ctx: ~") {
			return strings.TrimSpace(text[:last])
		}
		for _, key := range []MsgKey{MsgQuotaUnsupported, MsgQuotaNoData, MsgQuotaPending, MsgQuotaFetchFailed} {
			for _, status := range messages[key] {
				if strings.HasSuffix(footer, " · "+status+"*") {
					return strings.TrimSpace(text[:last])
				}
			}
		}
	}
	return text
}

// SnowflakeAfter is snowflakeAfter for platforms.
func SnowflakeAfter(a, b string) bool { return snowflakeAfter(a, b) }

// snowflakeAfter reports whether message ID a was posted after b (numeric IDs as strings).
func snowflakeAfter(a, b string) bool {
	if len(a) != len(b) {
		return len(a) > len(b)
	}
	return a > b
}

// MessageOrderer is implemented by platforms whose message IDs do not sort by time (Feishu's
// om_ IDs are opaque): MessageAfter reports whether message a was posted after b.
type MessageOrderer interface {
	MessageAfter(a, b string) bool
}

// messageAfter reports whether message a was posted after b on p: the platform's own order when
// it has one, else the IDs compared as numbers (Discord snowflakes, the hub's "hub-<n>").
func messageAfter(p Platform, a, b string) bool {
	if o, ok := p.(MessageOrderer); ok {
		return o.MessageAfter(a, b)
	}
	return snowflakeAfter(a, b)
}

// channelBackfill returns the formatted messages the session has not seen yet
// (between its last-seen mark and msg) with the images they carried, and ok=false when the
// platform cannot read history or the read failed — callers then fall back to the gate buffer.
// It records on msg where the backfill started (see Message.BackfillFrom).
func (e *Engine) channelBackfill(p Platform, msg *Message, session *Session) (string, []ImageAttachment, bool) {
	if msg.MessageID == "" {
		return "", nil, false
	}
	from := session.GetLastSeenMsgID()
	quotedID := ""
	if ref := msg.Reference; ref != nil && ref.ChannelID == msg.ChannelID && ref.Full != "" && strings.Contains(msg.Content, ref.Full) {
		quotedID = ref.ID
	}
	sessionKey := backfillSessionKey(p, msg.SessionKey, msg.Platform, msg.ChannelID)
	back, images, _, ok := e.channelBackfillBefore(p, sessionKey, msg.ChannelID, msg.MessageID, session, msg.Images, quotedID, historyQuestion(msg.Content, msg.Reference))
	if ok {
		msg.BackfillFrom, msg.BackfillRan = from, true
	}
	return back, images, ok
}

// cronChannelBackfill is channelBackfill for a scheduled turn, which has no triggering message:
// it reads up to the newest post in the channel and marks it seen. Without it a cron turn never
// sees what was just said in its channel (2026-10-15: the bots coming home at 19:00 could not
// hear each other, so nobody could answer what the one before had run into).
// maomao fork: it now edits msg itself, so the images of those posts go with the turn
// (2026-10-17: bots are to keep seeing the recent channel messages).
func (e *Engine) cronChannelBackfill(p Platform, sessionKey string, session *Session, msg *Message) {
	session.backfillMu.Lock() // see Session.backfillMu
	defer session.backfillMu.Unlock()
	from := session.GetLastSeenMsgID()
	channelID := extractChannelID(sessionKey)
	back, images, newest, ok := e.channelBackfillBefore(p, backfillSessionKey(p, sessionKey, msg.Platform, channelID), channelID, "", session, msg.Images, "", false)
	if !ok {
		return
	}
	msg.BackfillFrom, msg.BackfillRan = from, true
	if newest != "" {
		markSeen(p, session, &Message{MessageID: newest})
	}
	if back != "" {
		msg.background = append(msg.background, back)
		msg.Content = back + "\n\n" + withScheduledMark(msg.Content)
	}
	msg.Images = append(images, msg.Images...)
}

// newestChannelMsgID is the ID of the newest post in channelID, "" when it cannot be read.
// It reads a page, not one message: the reader drops embeds-only posts (progress cards), and a
// workspace is often cleared right after one, which left the mark unset (#1705, 11-16 17:46).
func newestChannelMsgID(p Platform, channelID string) string {
	r, ok := p.(ChannelHistoryReader)
	if !ok || channelID == "" {
		return ""
	}
	msgs, err := r.ChannelHistory(channelID, "", backfillFetchLimit)
	if err != nil || len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1].ID
}

// withScheduledMark puts the scheduled-turn mark before a cron/timer prompt, so the agent can tell
// it from a message the user just sent (backfill above, and a timer injected into a running turn).
func withScheduledMark(content string) string {
	return scheduledMark + "\n" + content
}

type backfillItem struct {
	msg       ChannelHistoryMessage
	isoOwner  string // resolved isolated owner channel at msg.Time, or "" when public
	prefix    string
	fullText  string
	mediaNote string
	fullLine  string
	line      string
}

type backfillGroup struct {
	items       []backfillItem
	isBot       bool
	direct      bool
	compacted   bool
	compactLine string
	compactMsg  ChannelHistoryMessage
}

func (g *backfillGroup) renderedRunes() int {
	if g.compacted {
		return utf8.RuneCountInString(g.compactLine)
	}
	n := 0
	for i, it := range g.items {
		if i > 0 {
			n++
		}
		n += utf8.RuneCountInString(it.line)
	}
	return n
}

func backfillSessionKey(p Platform, sessionKey, platformName, channelID string) string {
	if s := strings.TrimSpace(sessionKey); s != "" {
		return s
	}
	ch := strings.TrimSpace(channelID)
	if ch == "" {
		return ""
	}
	if name := strings.TrimSpace(platformName); name != "" {
		return name + ":" + ch
	}
	if p != nil {
		if name := strings.TrimSpace(p.Name()); name != "" {
			return name + ":" + ch
		}
	}
	return ch
}

func sameBotSpeaker(a, b ChannelHistoryMessage) bool {
	if !a.IsBot || !b.IsBot || a.IsSelf != b.IsSelf || a.FromTurn != b.FromTurn {
		return false
	}
	if a.AuthorID != "" || b.AuthorID != "" {
		return a.AuthorID != "" && a.AuthorID == b.AuthorID
	}
	return a.Author != "" && a.Author == b.Author
}

func isDirectBotMessage(m ChannelHistoryMessage, selfID string) bool {
	if m.ReplyToSelf {
		return true
	}
	if len(m.MentionIDs) == 0 {
		return false
	}
	if selfID == "" {
		return true
	}
	for _, id := range m.MentionIDs {
		if watchOwnerID(id) == selfID {
			return true
		}
	}
	return false
}

func mergeMentionIDs(dst, src []string) []string {
	if len(src) == 0 {
		return dst
	}
	out := append([]string(nil), dst...)
	seen := make(map[string]bool, len(out))
	for _, id := range out {
		seen[watchOwnerID(id)] = true
	}
	for _, id := range src {
		norm := watchOwnerID(id)
		if !seen[norm] {
			seen[norm] = true
			out = append(out, id)
		}
	}
	return out
}

func collectBackfillScopes(items []backfillItem) []string {
	var scopes []string
	seen := make(map[string]bool)
	for _, it := range items {
		if it.isoOwner == "" || seen[it.isoOwner] {
			continue
		}
		seen[it.isoOwner] = true
		scopes = append(scopes, it.isoOwner)
	}
	return scopes
}

func collectAllBackfillScopes(groups []backfillGroup) []string {
	var scopes []string
	seen := make(map[string]bool)
	for _, g := range groups {
		for _, it := range g.items {
			if it.isoOwner == "" || seen[it.isoOwner] {
				continue
			}
			seen[it.isoOwner] = true
			scopes = append(scopes, it.isoOwner)
		}
	}
	return scopes
}

func stashBackfillCtx(dataDir, caller, body string, iso *ChannelIsolator, scopes []string) string {
	if dataDir == "" || body == "" {
		return ""
	}
	if iso != nil && caller != "" {
		for _, scope := range scopes {
			if iso.IsDenied(caller, scope, nil) {
				return ""
			}
		}
	}
	id := StashCtxWithScopes(dataDir, body, scopes)
	if id == "" {
		return ""
	}
	stored, err := ReadCtxForCaller(dataDir, id, caller)
	if err != nil || stored != body {
		return ""
	}
	return id
}

func backfillTruncatedNote(dataDir, caller, msgID, fullBody string, iso *ChannelIsolator, scopes []string) string {
	cid := stashBackfillCtx(dataDir, caller, fullBody, iso, scopes)
	switch {
	case cid != "" && msgID != "":
		return fmt.Sprintf("（原文过长已截断，原文编号 %s；全文 [#%s]，按需运行 `%s %s`）", msgID, cid, ctxCmd(), cid)
	case cid != "":
		return fmt.Sprintf("（原文过长已截断；全文 [#%s]，按需运行 `%s %s`）", cid, ctxCmd(), cid)
	case msgID != "":
		return "（原文编号 " + msgID + "）"
	default:
		return ""
	}
}

func backfillBotCompactNote(dataDir, caller string, items []backfillItem, fullBody string, iso *ChannelIsolator, scopes []string) string {
	cid := stashBackfillCtx(dataDir, caller, fullBody, iso, scopes)
	firstID := items[0].msg.ID
	lastID := items[len(items)-1].msg.ID
	origin := "机器人消息"
	if len(items) > 1 {
		if firstID != "" && lastID != "" && lastID != firstID {
			origin = fmt.Sprintf("机器人消息，共 %d 条，原文编号 %s..%s", len(items), firstID, lastID)
		} else if firstID != "" {
			origin = fmt.Sprintf("机器人消息，共 %d 条，原文编号 %s", len(items), firstID)
		} else {
			origin = fmt.Sprintf("机器人消息，共 %d 条", len(items))
		}
	} else if firstID != "" {
		origin = "机器人消息，原文编号 " + firstID
	}
	if cid != "" {
		return fmt.Sprintf("…（%s；全文 [#%s]，按需运行 `%s %s`）", origin, cid, ctxCmd(), cid)
	}
	return "…（" + origin + "）"
}

// channelBackfillBefore reads the missed channel messages. All unread messages stay
// verbatim within backfillMaxTotalRune; when over budget, older indirect bot replies
// (including consecutive split posts from the same bot) are compacted first with
// recoverable ctx references before trimming older entries. A history question
// deliberately re-reads the recent channel window so the original bot text is
// available even after an earlier turn marked it seen.
func (e *Engine) channelBackfillBefore(p Platform, sessionKey, channelID, beforeID string, session *Session, own []ImageAttachment, quotedID string, history bool) (back string, images []ImageAttachment, newest string, ok bool) {
	r, ok := p.(ChannelHistoryReader)
	if !ok || channelID == "" {
		return "", nil, "", false
	}
	msgs, err := r.ChannelHistory(channelID, beforeID, backfillFetchLimit)
	if err != nil {
		slog.Warn("backfill: read channel history failed", "channel", channelID, "error", err)
		return "", nil, "", false
	}
	if len(msgs) > 0 {
		newest = msgs[len(msgs)-1].ID
	}
	sessionKey = backfillSessionKey(p, sessionKey, "", channelID)
	iso := e.loadChannelIsolator()
	selfID := ""
	if sm, ok := p.(SelfMentioner); ok {
		selfID = watchOwnerID(sm.SelfMention())
	}
	lastSeen := session.GetLastSeenMsgID()
	now := time.Now()
	var groups []backfillGroup
	lastBotGroupIdx := -1
	var lastBotRawMsg ChannelHistoryMessage
	truncated := len(msgs) == backfillFetchLimit
	for _, m := range msgs {
		missed := now.Sub(m.Time) <= backfillFirstWindow
		if lastSeen != "" {
			missed = messageAfter(p, m.ID, lastSeen)
		}
		if !missed {
			if !history || now.Sub(m.Time) > backfillHistoryWindow {
				truncated = false
				lastBotGroupIdx = -1
				continue
			}
			// Revisit text only. freshContextImages handles the old images once.
			m.Attachments = nil
			if strings.TrimSpace(m.Content) == "" {
				continue
			}
		}
		isoOwner, ok := iso.ResolveHistoryOwner(sessionKey, m.Time)
		if !ok || (isoOwner != "" && iso.IsDenied(e.name, isoOwner, nil)) {
			lastBotGroupIdx = -1
			continue
		}
		if m.FromTurn && !history {
			// Only what the agent's own turns posted. Skipping every post under
			// this bot's name hid the 10:30 trending digest (a --exec cron job),
			// and "rsa" was then misread (2026-10-13).
			lastBotGroupIdx = -1
			continue
		}
		text := strings.TrimSpace(m.Content)
		if (m.IsBot || m.IsSelf) && text != "" {
			text = backfillBotText(text)
			if text == "" && len(m.Attachments) == 0 {
				if lastBotGroupIdx >= 0 && !sameBotSpeaker(lastBotRawMsg, m) {
					lastBotGroupIdx = -1
				}
				continue
			}
		}
		isQuoted := false
		if quotedID != "" && m.ID == quotedID {
			isQuoted = true
			text = ""
			var files []ChannelHistoryAttachment
			for _, attachment := range m.Attachments {
				if !attachment.isImage() {
					files = append(files, attachment)
				}
			}
			m.Attachments = files
			if len(files) == 0 && e.mediaNoteFor(m.ID) == "" {
				lastBotGroupIdx = -1
				continue
			}
		}
		if text == "" && len(m.Attachments) == 0 {
			text = "（空消息或只有附件）"
		}

		// Group consecutive split posts from the same bot so continuation chunks inherit
		// ReplyToSelf/MentionIDs and compact together as one logical reply.
		grouped := false
		if !isQuoted && lastBotGroupIdx >= 0 && sameBotSpeaker(lastBotRawMsg, m) &&
			!lastBotRawMsg.Time.IsZero() && !m.Time.IsZero() {
			if gap := m.Time.Sub(lastBotRawMsg.Time); gap >= 0 && gap <= backfillBotSplitWindow {
				first := groups[lastBotGroupIdx].items[0].msg
				if first.ReplyToSelf {
					m.ReplyToSelf = true
				}
				if len(first.MentionIDs) > 0 {
					m.MentionIDs = mergeMentionIDs(m.MentionIDs, first.MentionIDs)
				}
				grouped = true
			}
		}

		prefix := historyPrefix(m, now)
		mediaNote := e.mediaNoteFor(m.ID) // maomao fork: a parsed video link carries its result path
		fullLine := prefix + text + mediaNote
		displayText := text
		if runes := []rune(text); len(runes) > backfillMaxMsgRunes {
			var msgScopes []string
			if isoOwner != "" {
				msgScopes = []string{isoOwner}
			}
			displayText = string(runes[:backfillMaxMsgRunes]) + "…" + backfillTruncatedNote(e.dataDir, e.name, m.ID, fullLine, iso, msgScopes)
		}
		item := backfillItem{
			msg:       m,
			isoOwner:  isoOwner,
			prefix:    prefix,
			fullText:  text,
			mediaNote: mediaNote,
			fullLine:  fullLine,
			line:      prefix + displayText + mediaNote,
		}
		if grouped {
			g := &groups[lastBotGroupIdx]
			g.items = append(g.items, item)
			g.direct = g.direct || isDirectBotMessage(m, selfID)
			lastBotRawMsg = m
		} else {
			groups = append(groups, backfillGroup{
				items:  []backfillItem{item},
				isBot:  m.IsBot,
				direct: isDirectBotMessage(m, selfID),
			})
			if m.IsBot && !isQuoted {
				lastBotGroupIdx = len(groups) - 1
				lastBotRawMsg = m
			} else {
				lastBotGroupIdx = -1
			}
		}
	}
	if len(groups) == 0 {
		return "", nil, newest, true
	}

	const (
		fullHead    = "（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；这是真实记录，先读它再回答）"
		historyHead = "（按这次问题重新查到的近期频道历史，按时间顺序；这是原始记录，先读它再回答）"
		shortHead   = "（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；更早的还有，没列出来，需要时去翻）"
	)

	// Measure against shortHead on non-history turns so flipping fullHead->shortHead
	// after attachment notes cannot exceed backfillMaxTotalRune.
	headBudget := utf8.RuneCountInString(shortHead) + 1
	if history {
		headBudget = utf8.RuneCountInString(historyHead) + 1
	}
	total := headBudget
	for i := range groups {
		if i > 0 {
			total++
		}
		total += groups[i].renderedRunes()
	}

	// Only compact indirect bot replies (oldest first) when total exceeds budget.
	if !history && total > backfillMaxTotalRune {
		for i := range groups {
			if total <= backfillMaxTotalRune {
				break
			}
			g := &groups[i]
			if !g.isBot || g.direct || g.compacted {
				continue
			}
			var textParts []string
			var mediaNotes []string
			for _, it := range g.items {
				if it.fullText != "" {
					textParts = append(textParts, it.fullText)
				}
				if it.mediaNote != "" {
					mediaNotes = append(mediaNotes, it.mediaNote)
				}
			}
			combinedText := strings.Join(textParts, "\n")
			combinedMedia := strings.Join(mediaNotes, "")
			runes := []rune(combinedText)
			if len(runes) <= backfillBotExcerptRunes {
				continue
			}
			first := g.items[0]
			fullBody := first.prefix + combinedText + combinedMedia
			compactLine := first.prefix + string(runes[:backfillBotExcerptRunes]) +
				backfillBotCompactNote(e.dataDir, e.name, g.items, fullBody, iso, collectBackfillScopes(g.items)) + combinedMedia
			oldRunes := g.renderedRunes()
			newRunes := utf8.RuneCountInString(compactLine)
			if newRunes >= oldRunes {
				continue
			}
			compactMsg := first.msg
			if len(g.items) > 1 {
				var allAtts []ChannelHistoryAttachment
				for _, it := range g.items {
					allAtts = append(allAtts, it.msg.Attachments...)
				}
				compactMsg.Attachments = allAtts
			}
			g.compacted = true
			g.compactLine = compactLine
			g.compactMsg = compactMsg
			total -= oldRunes - newRunes
		}
	}

	var lines []string
	var shown []ChannelHistoryMessage
	var allFullLines []string
	for _, g := range groups {
		for _, it := range g.items {
			allFullLines = append(allFullLines, it.fullLine)
		}
		if g.compacted {
			lines = append(lines, g.compactLine)
			shown = append(shown, g.compactMsg)
			continue
		}
		for _, it := range g.items {
			lines = append(lines, it.line)
			shown = append(shown, it.msg)
		}
	}

	// Keep the newest messages when still over budget; stash the complete unread record so
	// dropped earlier messages remain recoverable via ctx.
	head := fullHead
	if history {
		head = historyHead
	}
	start := 0
	if total > backfillMaxTotalRune {
		truncated = true
		stashHead := fullHead
		if history {
			stashHead = historyHead
		}
		cid := stashBackfillCtx(e.dataDir, e.name, stashHead+"\n"+strings.Join(allFullLines, "\n"), iso, collectAllBackfillScopes(groups))
		if history {
			if cid != "" {
				head = fmt.Sprintf("（按这次问题重新查到的近期频道历史，按时间顺序；更早的已略，完整记录见全文 [#%s]，按需运行 `%s %s`）", cid, ctxCmd(), cid)
			} else {
				head = historyHead
			}
		} else {
			if cid != "" {
				head = fmt.Sprintf("（频道里你上次看到之后的消息，按时间顺序，都是本条消息之前的旧消息；更早的还有，没列出来，完整未读记录见全文 [#%s]，按需运行 `%s %s`）", cid, ctxCmd(), cid)
			} else {
				head = shortHead
			}
		}
		total = utf8.RuneCountInString(head) + 1
		start = len(lines)
		for start > 0 {
			n := utf8.RuneCountInString(lines[start-1])
			if start < len(lines) {
				n++ // count the newline that joins this message to the newer suffix
			}
			if total+n > backfillMaxTotalRune {
				break
			}
			total += n
			start--
		}
	}

	// maomao fork: only the lines that are shown bring their attachments.
	notes, images := e.backfillAttachments(p, shown[start:], e.imageContextBudget()-imagesBase64(own), DefaultMaxContextImages-len(own))
	for index := len(notes) - 1; index >= 0; index-- {
		size := utf8.RuneCountInString(notes[index])
		if total+size > backfillMaxTotalRune {
			truncated = true
			continue
		}
		total += size
		lines[start+index] += notes[index]
	}
	// The head and each line's age say these all came before the current message (issue #182:
	// 橘 took 龙娘's「391」from 80 minutes earlier for her answer to the message that had just @-ed them).
	if truncated && !history && start == 0 {
		head = shortHead
	}
	return head + "\n" + strings.Join(lines[start:], "\n"), images, newest, true
}

// historyPrefix is the "[15:04，N 分钟前] who: " head of a backfilled message; the age is counted
// from now, the time the backfill is read (issue #182: the clock time alone hid how old a message was).
func historyPrefix(m ChannelHistoryMessage, now time.Time) string {
	who := m.Author
	switch {
	case m.FromTurn:
		who += "（你的回复）"
	case m.IsSelf:
		who += "（你这个账号，但不是你在会话里写的，如定时任务输出）"
	case m.IsBot:
		who += "（bot）"
	}
	age := "不到 1 分钟前"
	if mins := int(now.Sub(m.Time) / time.Minute); mins >= 1 {
		age = fmt.Sprintf("%d 分钟前", mins)
	}
	return fmt.Sprintf("[%s，%s] %s: ", m.Time.Local().Format("15:04"), age, who)
}

// backfillDownload fetches one attachment of a backfilled message (maomao fork). A variable so
// tests can count calls; it uses the per-attachment size limit of /send.
var backfillDownload = func(u string) ([]byte, error) { return Download(u, DefaultMaxAttachmentSize) }

// backfillAttachments handles the attachments of the backfilled messages ms (maomao fork,
// 2026-10-17: a bot that was not called never saw the photos posted before it was @-ed) and
// returns one note per message plus the images, in channel order. Images are downloaded at
// once, together, and kept newest first while they stay under budget (base64 bytes, the unit
// image_fresh counts in); the rest are named as left out. Other files (a PDF, a video) are
// saved in the background where the agent saves live attachments (SaveFilesToDisk), so a big
// file never holds up the turn; the note names the directory. Failures go into the note and
// never stop the turn.
//
// #1097 (11-24): this bot's own posts are skipped. The lead sent a draft with `bothouse send
// --file`, its next turn read 「附件 … 正在后台下载到 …」 for that post, and it took the draft for
// one not yet in the channel. Its own attachments are named as already posted, not downloaded.
func (e *Engine) backfillAttachments(p Platform, ms []ChannelHistoryMessage, budget, maxCount int) ([]string, []ImageAttachment) {
	selfID := ""
	if sm, ok := p.(SelfMentioner); ok {
		selfID = watchOwnerID(sm.SelfMention())
	}
	skipUnmentioned := func(m ChannelHistoryMessage) bool {
		if selfID == "" || len(m.MentionIDs) == 0 || m.ReplyToSelf {
			return false
		}
		for _, id := range m.MentionIDs {
			if watchOwnerID(id) == selfID {
				return false
			}
		}
		return true
	}
	others := make([]ChannelHistoryMessage, len(ms))
	unmentioned := make([]bool, len(ms))
	for i, m := range ms {
		others[i] = m
		if m.IsSelf {
			others[i].Attachments = nil
			continue
		}
		if skipUnmentioned(m) {
			unmentioned[i] = true
			others[i].Attachments = nil
		}
	}
	picked := downloadImages(others, budget, maxCount)
	workDir := e.attachmentWorkDir()
	notes := make([]string, len(ms))
	var images []ImageAttachment
	for i, m := range ms {
		var parts []string
		if m.IsSelf {
			if len(m.Attachments) > 0 {
				names := make([]string, len(m.Attachments))
				for j, a := range m.Attachments {
					names[j] = a.FileName
				}
				notes[i] = "（你自己发的附件 " + strings.Join(names, "、") + "，已在频道里，没有再下载）"
			}
			continue
		}
		if unmentioned[i] {
			if len(m.Attachments) > 0 {
				notes[i] = fmt.Sprintf("（附图/附件 %d 个已略，未 @ 本角色）", len(m.Attachments))
			}
			continue
		}
		pk := picked[i]
		if len(pk.images) > 0 {
			parts = append(parts, fmt.Sprintf("附图 %d 张（已随本条附上）", len(pk.images)))
			images = append(images, pk.images...)
		}
		if pk.over > 0 {
			parts = append(parts, fmt.Sprintf("%d 张图片未附上（超出图片预算）", pk.over))
		}
		for _, f := range pk.failed {
			parts = append(parts, "附图 "+f+"，需要时让人重发")
		}
		for _, a := range m.Attachments {
			if a.isImage() {
				continue
			}
			dir := saveInBackground(workDir, m.ID, a)
			parts = append(parts, fmt.Sprintf("附件 %s 正在后台下载到 %s（没有这个文件就是下载失败）", a.FileName, dir))
		}
		if len(parts) > 0 {
			notes[i] = "（" + strings.Join(parts, "；") + "）"
		}
	}
	return notes, images
}

// msgImages is what downloadImages got for one message.
type msgImages struct {
	images []ImageAttachment
	over   int      // left out: over the budget
	failed []string // "name 下载失败（error）"
}

// downloadImages fetches the images of msgs (oldest first) concurrently, keeping
// the newest while both their total count stays within maxCount and their base64
// total stays under budget. The platform's announced size picks them before the
// download; the real size is checked after it.
func downloadImages(msgs []ChannelHistoryMessage, budget, maxCount int) []msgImages {
	out := make([]msgImages, len(msgs))
	type job struct {
		i    int
		a    ChannelHistoryAttachment
		data []byte
		err  error
	}
	var jobs []*job // newest first
	used, full := 0, false
	for i := len(msgs) - 1; i >= 0; i-- {
		atts := msgs[i].Attachments
		for j := len(atts) - 1; j >= 0; j-- {
			a := atts[j]
			if !a.isImage() {
				continue
			}
			if full || len(jobs) >= maxCount || used+base64Len(a.Size) >= budget {
				full = true
				out[i].over++
				continue
			}
			used += base64Len(a.Size)
			jobs = append(jobs, &job{i: i, a: a})
		}
	}
	var wg sync.WaitGroup
	for _, jb := range jobs {
		wg.Add(1)
		go func(jb *job) {
			defer wg.Done()
			jb.data, jb.err = backfillDownload(jb.a.URL)
		}(jb)
	}
	wg.Wait()
	used, kept, full := 0, 0, false
	for _, jb := range jobs {
		if jb.err != nil {
			slog.Warn("backfill: download image failed", "file", jb.a.FileName, "error", jb.err)
			out[jb.i].failed = append([]string{fmt.Sprintf("%s 下载失败（%v）", jb.a.FileName, jb.err)}, out[jb.i].failed...)
			continue
		}
		n := base64Len(len(jb.data))
		if full || kept >= maxCount || used+n >= budget {
			full = true
			out[jb.i].over++
			continue
		}
		used += n
		kept++
		out[jb.i].images = append([]ImageAttachment{{MimeType: jb.a.ContentType, Data: jb.data, FileName: jb.a.FileName}}, out[jb.i].images...)
	}
	return out
}

// saveInBackground downloads a non-image attachment into the message's attachments directory
// (SaveFilesToDisk layout) without waiting for it, and returns that directory.
func saveInBackground(workDir, msgID string, a ChannelHistoryAttachment) string {
	abs, err := filepath.Abs(workDir)
	if err != nil {
		abs = workDir
	}
	dir := filepath.Join(abs, ".cc-connect", "attachments", filepath.Base(msgID)) + string(filepath.Separator)
	go func() {
		data, err := backfillDownload(a.URL)
		if err != nil {
			slog.Warn("backfill: download file failed", "msg", msgID, "file", a.FileName, "error", err)
			return
		}
		SaveFilesToDisk(workDir, msgID, []FileAttachment{{MimeType: a.ContentType, Data: data, FileName: a.FileName}})
	}()
	return dir
}

// imagesBase64 is the base64 size of imgs.
func imagesBase64(imgs []ImageAttachment) int {
	n := 0
	for _, img := range imgs {
		n += base64Len(len(img.Data))
	}
	return n
}

// attachmentWorkDir is where the agent's live attachments go (its work_dir), so backfilled
// files land next to them under .cc-connect/attachments/.
func (e *Engine) attachmentWorkDir() string {
	if wd, ok := e.agent.(interface{ GetWorkDir() string }); ok && wd.GetWorkDir() != "" {
		return wd.GetWorkDir()
	}
	dir, _ := os.Getwd()
	return dir
}

// markSeen records msg as the newest message this session has seen; p is the platform the
// message IDs belong to (messageAfter).
func markSeen(p Platform, session *Session, msg *Message) {
	id := msg.MessageID
	if msg.SeenUpToID != "" && messageAfter(p, msg.SeenUpToID, id) {
		id = msg.SeenUpToID
	}
	if id == "" {
		return
	}
	if cur := session.GetLastSeenMsgID(); cur == "" || messageAfter(p, id, cur) {
		session.SetLastSeenMsgID(id)
	}
}

// DefaultImageFreshMB is the default of [projects.image_fresh] max_mb (maomao fork; moved here
// from cmd/cc-connect so core can use it too). It is an estimate, not a measured knee. Source
// (jingyu on the relay, 2026-10-16/17 rollouts): with 8.3 MB of images in the context each step
// took 90-130 s; with 3.4 MB, 8-20 s; with none, 16-25 s.
const DefaultImageFreshMB = 3.0

// DefaultMaxContextImages caps the total number of images attached to one turn
// (own images plus backfilled/re-attached history images).
// Source: observed upstream OpenAI-compatible chat request limit of 16 images per request.
const DefaultMaxContextImages = 16

// imageContextBudget is the base64 size of images a context may hold before image_fresh
// starts a new one: the configured limit, or its default when image_fresh is off.
func (e *Engine) imageContextBudget() int {
	if e.imageFreshMaxBytes > 0 {
		return e.imageFreshMaxBytes
	}
	return int(DefaultImageFreshMB * 1e6)
}

// base64Len is the size of n bytes as base64, the unit image_fresh counts in.
func base64Len(n int) int { return (n + 2) / 3 * 4 }

// freshContextImages gives the first turn of a fresh agent context the recent channel images
// the old context held (maomao fork). A new context (image_fresh or cold-cache renewal, failed
// resume) starts with the handoff text only, and "since last seen" may be empty, so the bot
// forgot the photos it had just looked at (2026-10-17: the user asked that bots keep seeing the
// recent channel messages). It re-reads the posts before the ones this turn's backfill
// already covered, within backfillFirstWindow, and attaches their images newest first while
// the context stays under imageContextBudget (minus the images this turn already carries).
// Posts an earlier fresh context already got back are not re-attached again: otherwise every
// renewal refills the context to the limit and the next image renews it once more (review of
// b76a9370). Text is not repeated: the handoff has it. Runs only for turns whose channel
// backfill ran, so it knows where that backfill started.
func (e *Engine) freshContextImages(p Platform, session *Session, msg *Message, already []ImageAttachment) (string, []ImageAttachment) {
	if !session.TakeFreshContext() || !msg.BackfillRan || msg.BackfillFrom == "" {
		return "", nil // no backfill, or it already covered the whole window
	}
	r, ok := p.(ChannelHistoryReader)
	channelID := msg.ChannelID
	if channelID == "" {
		channelID = extractChannelID(msg.SessionKey)
	}
	if !ok || channelID == "" {
		return "", nil
	}
	msgs, err := r.ChannelHistory(channelID, msg.MessageID, backfillFetchLimit)
	if err != nil {
		slog.Warn("fresh context: read channel history failed", "channel", channelID, "error", err)
		return "", nil
	}
	doneUpTo := session.freshImagesDoneUpTo(msg.BackfillFrom)
	var cand []ChannelHistoryMessage // oldest first
	for _, m := range msgs {
		if time.Since(m.Time) > backfillFirstWindow || messageAfter(p, m.ID, msg.BackfillFrom) {
			continue // too old, or this turn's backfill already brought it
		}
		if doneUpTo != "" && !messageAfter(p, m.ID, doneUpTo) {
			continue // an earlier fresh context already got it back
		}
		cand = append(cand, m)
	}
	picked := downloadImages(cand, e.imageContextBudget()-imagesBase64(already), DefaultMaxContextImages-len(already))
	var images []ImageAttachment
	var where []string
	over, failed := 0, 0
	for i, pk := range picked {
		over += pk.over
		failed += len(pk.failed)
		if len(pk.images) > 0 {
			images = append(images, pk.images...)
			where = append(where, fmt.Sprintf("%s%d 张", historyPrefix(cand[i], time.Now()), len(pk.images)))
		}
	}
	if len(images) == 0 && failed == 0 {
		return "", nil
	}
	note := fmt.Sprintf("（新会话：旧会话里看过的频道图片补回 %d 张，已随本条附上，按时间顺序：%s", len(images), strings.Join(where, "；"))
	if over > 0 {
		note += fmt.Sprintf("；更早的 %d 张图片未附上（超出图片预算）", over)
	}
	if failed > 0 {
		note += fmt.Sprintf("；%d 张下载失败", failed)
	}
	slog.Info("fresh context: re-attached recent channel images", "session", msg.SessionKey, "images", len(images), "base64_bytes", imagesBase64(images), "over", over, "failed", failed)
	return note + "）", images
}
