package qq

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// msgOrderMaxItems bounds the in-memory message order cache used by
// MessageOrderer and beforeID paging.
// Source: mirrors twice platform/qq quoteCacheMaxItems to span multi-page history reads.
const msgOrderMaxItems = 2000

// msgOrderMissTTL bounds negative lookups for unknown message IDs so repeated
// comparisons in one backfill pass do not hammer get_msg.
// Source: mirrors twice platform/qq callAPIContext 15s timeout.
const msgOrderMissTTL = 30 * time.Second

// msgOrderGetTimeout bounds one get_msg lookup inside MessageAfter / ChannelHistory.
// Source: mirrors platform/qq insertReceiptTimeout (5s).
const msgOrderGetTimeout = 5 * time.Second

type msgOrderEntry struct {
	time    int64
	realSeq int64
	seq     int64
	order   int64
	probed  bool
}

type msgOrderCache struct {
	mu      sync.Mutex
	entries map[string]msgOrderEntry
	fifo    []string
	misses  map[string]time.Time
	seqGen  int64
}

func (c *msgOrderCache) get(id string) (msgOrderEntry, bool) {
	if id == "" {
		return msgOrderEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	return e, ok
}

func (c *msgOrderCache) recentMiss(id string, now time.Time) bool {
	if id == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.misses[id]
	if !ok {
		return false
	}
	if now.Sub(at) > msgOrderMissTTL {
		delete(c.misses, id)
		return false
	}
	return true
}

func (c *msgOrderCache) markMiss(id string, now time.Time) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.misses == nil {
		c.misses = make(map[string]time.Time)
	}
	c.misses[id] = now
}

func (c *msgOrderCache) markProbed(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[id]; ok {
		e.probed = true
		c.entries[id] = e
	}
}

func (c *msgOrderCache) put(id string, ts, realSeq, seq int64, assignOrder bool) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(id, ts, realSeq, seq, assignOrder)
}

func (c *msgOrderCache) putLocked(id string, ts, realSeq, seq int64, assignOrder bool) {
	if c.entries == nil {
		c.entries = make(map[string]msgOrderEntry)
	}
	delete(c.misses, id)
	cur, existed := c.entries[id]
	if ts > 0 {
		cur.time = ts
	}
	if realSeq > 0 {
		cur.realSeq = realSeq
	}
	if seq != 0 {
		cur.seq = seq
	}
	if assignOrder && cur.order == 0 {
		c.seqGen++
		cur.order = c.seqGen
	}
	c.entries[id] = cur
	if existed {
		return
	}
	c.fifo = append(c.fifo, id)
	for len(c.fifo) > msgOrderMaxItems {
		oldest := c.fifo[0]
		c.fifo = c.fifo[1:]
		delete(c.entries, oldest)
	}
}

func (c *msgOrderCache) recordHistoryBatch(items []map[string]any, beforeID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range items {
		id := historyID(item)
		if id == "" {
			continue
		}
		c.putLocked(id, historyTime(item), jsonInt64(item, "real_seq"), historySeq(item), true)
	}
	// If beforeID was already seen live without real_seq in the same second, keep it
	// strictly after the older history items returned before it.
	if beforeID != "" {
		if b, ok := c.entries[beforeID]; ok && b.realSeq == 0 {
			c.seqGen++
			b.order = c.seqGen
			c.entries[beforeID] = b
		}
	}
}

func (p *Platform) observeMessageOrder(id string, payload map[string]any) {
	if id == "" || payload == nil {
		return
	}
	p.msgOrder.put(id, historyTime(payload), jsonInt64(payload, "real_seq"), historySeq(payload), true)
}

func (p *Platform) recordOutboundOrder(id string) {
	if id == "" {
		return
	}
	p.msgOrder.put(id, p.clock().Unix(), 0, 0, true)
}

func (p *Platform) resolveMessageOrder(id string) (msgOrderEntry, bool) {
	if id == "" {
		return msgOrderEntry{}, false
	}
	cached, hasCached := p.msgOrder.get(id)
	if hasCached && (cached.probed || (cached.seq != 0 && (cached.time > 0 || cached.realSeq > 0))) {
		return cached, true
	}
	if !hasCached && p.msgOrder.recentMiss(id, p.clock()) {
		return msgOrderEntry{}, false
	}
	fallbackCached := func() (msgOrderEntry, bool) {
		if hasCached && (cached.time > 0 || cached.realSeq > 0 || cached.seq != 0 || cached.order > 0) {
			p.msgOrder.markProbed(id)
			e, ok := p.msgOrder.get(id)
			return e, ok
		}
		return msgOrderEntry{}, false
	}
	mid, err := strconv.ParseInt(id, 10, 64)
	if err != nil || mid == 0 {
		if e, ok := fallbackCached(); ok {
			return e, true
		}
		p.msgOrder.markMiss(id, p.clock())
		return msgOrderEntry{}, false
	}
	p.mu.Lock()
	connected := p.conn != nil
	p.mu.Unlock()
	if !connected {
		return fallbackCached()
	}
	ctx, cancel := context.WithTimeout(context.Background(), msgOrderGetTimeout)
	defer cancel()
	result, err := p.callAPIContext(ctx, "get_msg", map[string]any{"message_id": mid})
	if err != nil || result == nil {
		if e, ok := fallbackCached(); ok {
			return e, true
		}
		p.msgOrder.markMiss(id, p.clock())
		return msgOrderEntry{}, false
	}
	ts := historyTime(result)
	realSeq := jsonInt64(result, "real_seq")
	seq := historySeq(result)
	if ts == 0 && realSeq == 0 && seq == 0 {
		if e, ok := fallbackCached(); ok {
			return e, true
		}
		p.msgOrder.markMiss(id, p.clock())
		return msgOrderEntry{}, false
	}
	p.msgOrder.put(id, ts, realSeq, seq, false)
	p.msgOrder.markProbed(id)
	e, ok := p.msgOrder.get(id)
	return e, ok
}

// MessageAfter implements core.MessageOrderer. OneBot message_id values are not
// monotonic, so order comes from message timestamp and real_seq / batch order.
func (p *Platform) MessageAfter(a, b string) bool {
	if a == b {
		return false
	}
	ma, okA := p.resolveMessageOrder(a)
	mb, okB := p.resolveMessageOrder(b)
	if okA && !okB {
		return true
	}
	if !okA && okB {
		return false
	}
	if !okA && !okB {
		return core.SnowflakeAfter(a, b)
	}
	if ma.time != mb.time {
		return ma.time > mb.time
	}
	if ma.realSeq > 0 && mb.realSeq > 0 && ma.realSeq != mb.realSeq {
		return ma.realSeq > mb.realSeq
	}
	if ma.order != mb.order {
		return ma.order > mb.order
	}
	return core.SnowflakeAfter(a, b)
}

// ChannelHistory implements core.ChannelHistoryReader: returns up to limit
// messages of channelID posted before beforeID ("" = up to newest), oldest first.
func (p *Platform) ChannelHistory(channelID, beforeID string, limit int) ([]core.ChannelHistoryMessage, error) {
	if limit <= 0 {
		return nil, nil
	}
	p.mu.Lock()
	connected := p.conn != nil
	p.mu.Unlock()
	if !connected {
		return nil, fmt.Errorf("qq: channel history: not connected")
	}

	action, idField, targetID, allowFallback := p.resolveHistoryTarget(channelID)
	if targetID == "" {
		return nil, fmt.Errorf("qq: channel history: empty channel id")
	}

	usedAction := action
	items, err := p.fetchHistoryItems(action, idField, targetID, beforeID, limit)
	if allowFallback && (err != nil || (len(items) == 0 && !p.probeGroupExists(targetID))) {
		if fItems, fErr := p.fetchHistoryItems("get_friend_msg_history", "user_id", targetID, beforeID, limit); fErr == nil {
			items, err, usedAction = fItems, nil, "get_friend_msg_history"
		}
	}
	if err != nil {
		return nil, err
	}
	if len(items) > 0 {
		if usedAction == "get_group_msg_history" {
			p.knownGroups.Store(targetID, struct{}{})
		} else {
			p.knownPrivate.Store(targetID, struct{}{})
		}
	}

	p.msgOrder.recordHistoryBatch(items, beforeID)
	return p.convertHistoryMessages(items), nil
}

func (p *Platform) resolveHistoryTarget(channelID string) (action, idField, targetID string, allowFallback bool) {
	channelID = strings.TrimSpace(channelID)
	if strings.HasPrefix(channelID, "g:") {
		return "get_group_msg_history", "group_id", channelID[2:], false
	}
	if strings.HasPrefix(channelID, "u:") {
		return "get_friend_msg_history", "user_id", channelID[2:], false
	}
	knownGroup := p.isKnownGroup(channelID)
	knownPrivate := p.isKnownPrivate(channelID)
	if knownPrivate && !knownGroup {
		return "get_friend_msg_history", "user_id", channelID, false
	}
	if knownGroup && !knownPrivate {
		return "get_group_msg_history", "group_id", channelID, false
	}
	return "get_group_msg_history", "group_id", channelID, true
}

func (p *Platform) isKnownGroup(id string) bool {
	if id == "" {
		return false
	}
	if _, ok := p.knownGroups.Load(id); ok {
		return true
	}
	if _, ok := p.groupNameCache.Load(id); ok {
		return true
	}
	if gid, err := strconv.ParseInt(id, 10, 64); err == nil && gid != 0 {
		if _, ok := p.groupHistory.Load(gid); ok {
			return true
		}
		if _, ok := p.groupAnchorCache.Load(gid); ok {
			return true
		}
	}
	return p.watermark != nil && p.watermark.hasChat("g:"+id)
}

func (p *Platform) isKnownPrivate(id string) bool {
	if id == "" {
		return false
	}
	if _, ok := p.knownPrivate.Load(id); ok {
		return true
	}
	return p.watermark != nil && p.watermark.hasChat("u:"+id)
}

func (p *Platform) probeGroupExists(groupID string) bool {
	gid, err := strconv.ParseInt(groupID, 10, 64)
	if err != nil || gid <= 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), msgOrderGetTimeout)
	defer cancel()
	res, err := p.callAPIContext(ctx, "get_group_info", map[string]any{"group_id": gid})
	return err == nil && jsonInt64(res, "group_id") == gid
}

func (p *Platform) fetchHistoryItems(action, idField, targetID, beforeID string, limit int) ([]map[string]any, error) {
	if beforeID != "" {
		if beforeMeta, ok := p.resolveMessageOrder(beforeID); ok && beforeMeta.seq != 0 {
			if items, err := p.fetchHistoryPaged(action, idField, targetID, beforeID, beforeMeta, true, limit); err == nil {
				return items, nil
			}
		}
		return p.fetchHistoryScanningBefore(action, idField, targetID, beforeID, limit)
	}
	return p.fetchHistoryPaged(action, idField, targetID, "", msgOrderEntry{}, false, limit)
}

func (p *Platform) fetchHistoryPage(action, idField, targetID string, anchor int64, reverse bool) ([]map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), msgOrderGetTimeout*3)
	defer cancel()
	resp, err := p.callAPIContext(ctx, action, map[string]any{
		idField:        targetID,
		"count":        historyPageSize,
		"reverseOrder": reverse,
		"message_seq":  anchor,
	})
	if err != nil {
		return nil, err
	}
	return historyItems(resp), nil
}

func (p *Platform) fetchHistoryPaged(action, idField, targetID, beforeID string, beforeMeta msgOrderEntry, fromAnchor bool, limit int) ([]map[string]any, error) {
	var (
		fetched    [][]map[string]any
		seenID     = make(map[string]struct{})
		usedAnchor = make(map[int64]struct{})
		total      int
	)
	anchor, reverse := int64(0), false
	if fromAnchor {
		seenID[beforeID] = struct{}{}
		usedAnchor[beforeMeta.seq] = struct{}{}
		anchor, reverse = beforeMeta.seq, true
	}
	for page := 1; page <= historyMaxPages && total < limit; page++ {
		items, err := p.fetchHistoryPage(action, idField, targetID, anchor, reverse)
		if err != nil {
			return nil, fmt.Errorf("qq: channel history (%s): %w", action, err)
		}
		if len(items) == 0 {
			break
		}
		nextAnchor := historySeq(items[0])
		filtered := items
		if fromAnchor && page == 1 {
			filtered = sliceBeforeItem(items, beforeID, beforeMeta)
		}
		kept := keepUnseen(seenID, filtered)
		if len(kept) > 0 {
			fetched = append(fetched, kept)
			total += len(kept)
		}
		if len(items) < historyPageSize || nextAnchor == 0 {
			break
		}
		if _, again := usedAnchor[nextAnchor]; again {
			break
		}
		usedAnchor[nextAnchor] = struct{}{}
		anchor, reverse = nextAnchor, true
	}
	return flattenOldestFirst(fetched, limit), nil
}

func (p *Platform) fetchHistoryScanningBefore(action, idField, targetID, beforeID string, limit int) ([]map[string]any, error) {
	beforeMeta, hasBeforeMeta := p.resolveMessageOrder(beforeID)
	var (
		fetched          [][]map[string]any
		seenID           = map[string]struct{}{beforeID: {}}
		usedAnchor       = make(map[int64]struct{})
		foundExact       bool
		passedBeforeTime bool
		total            int
	)
	anchor, reverse := int64(0), false
	for page := 1; page <= historyMaxPages && total < limit; page++ {
		items, err := p.fetchHistoryPage(action, idField, targetID, anchor, reverse)
		if err != nil {
			return nil, fmt.Errorf("qq: channel history (%s): %w", action, err)
		}
		rawLen := len(items)
		if rawLen == 0 {
			break
		}
		nextAnchor := historySeq(items[0])
		filtered := items
		if !foundExact {
			if idx := indexOfHistoryID(items, beforeID); idx >= 0 {
				foundExact = true
				filtered = items[:idx]
			} else if hasBeforeMeta && beforeMeta.time > 0 && historyTime(items[0]) <= beforeMeta.time {
				// Keep scanning subsequent pages for exact beforeID even after crossing
				// its second boundary, so same-second messages on older pages are still
				// sliced accurately.
				passedBeforeTime = true
				filtered = sliceBeforeItem(items, beforeID, beforeMeta)
			} else {
				filtered = nil
			}
		}
		if len(filtered) > 0 {
			kept := keepUnseen(seenID, filtered)
			if len(kept) > 0 {
				fetched = append(fetched, kept)
				total += len(kept)
			}
		}
		if rawLen < historyPageSize || nextAnchor == 0 {
			break
		}
		if _, again := usedAnchor[nextAnchor]; again {
			break
		}
		usedAnchor[nextAnchor] = struct{}{}
		anchor, reverse = nextAnchor, true
	}
	if !foundExact && !passedBeforeTime {
		return nil, fmt.Errorf("qq: channel history: message %s not found", beforeID)
	}
	return flattenOldestFirst(fetched, limit), nil
}

func indexOfHistoryID(items []map[string]any, targetID string) int {
	for i, item := range items {
		if historyID(item) == targetID {
			return i
		}
	}
	return -1
}

func sliceBeforeItem(items []map[string]any, beforeID string, beforeMeta msgOrderEntry) []map[string]any {
	if idx := indexOfHistoryID(items, beforeID); idx >= 0 {
		return items[:idx]
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if historyID(item) == beforeID {
			continue
		}
		if beforeMeta.realSeq > 0 {
			if rs := jsonInt64(item, "real_seq"); rs > 0 && rs >= beforeMeta.realSeq {
				continue
			}
		}
		if beforeMeta.time > 0 {
			if ts := historyTime(item); ts > beforeMeta.time {
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

func flattenOldestFirst(fetched [][]map[string]any, limit int) []map[string]any {
	total := 0
	for _, page := range fetched {
		total += len(page)
	}
	ordered := make([]map[string]any, 0, total)
	for i := len(fetched) - 1; i >= 0; i-- {
		ordered = append(ordered, fetched[i]...)
	}
	if limit > 0 && len(ordered) > limit {
		ordered = ordered[len(ordered)-limit:]
	}
	return ordered
}

type historyBatchQuote struct {
	author string
	text   string
}

func (p *Platform) convertHistoryMessages(items []map[string]any) []core.ChannelHistoryMessage {
	quotes := make(map[string]historyBatchQuote, len(items))
	out := make([]core.ChannelHistoryMessage, 0, len(items))
	for _, item := range items {
		id := historyID(item)
		if id == "" {
			continue
		}
		uid, author := historyAuthor(item)
		authorID := ""
		if uid != 0 {
			authorID = strconv.FormatInt(uid, 10)
		}
		if author == "" {
			if authorID != "" {
				author = authorID
			} else {
				author = "unknown"
			}
		}
		isSelf := p.selfID != 0 && uid == p.selfID
		isBot := isSelf || p.isTeammate(authorID)

		text, mentions, attachments := p.renderHistorySegments(item, quotes)
		if text != "" {
			quotes[id] = historyBatchQuote{author: author, text: text}
		}

		var t time.Time
		if ts := historyTime(item); ts > 0 {
			t = time.Unix(ts, 0)
		}
		out = append(out, core.ChannelHistoryMessage{
			ID:          id,
			Author:      author,
			AuthorID:    authorID,
			IsBot:       isBot,
			IsSelf:      isSelf,
			FromTurn:    p.turnSent.has(id),
			Content:     text,
			MentionIDs:  mentions,
			Time:        t,
			Attachments: attachments,
		})
	}
	return out
}

func historyAuthor(item map[string]any) (int64, string) {
	sender, _ := item["sender"].(map[string]any)
	uid := jsonInt64(item, "user_id")
	if uid == 0 && sender != nil {
		uid = jsonInt64(sender, "user_id")
	}
	name := ""
	if sender != nil {
		name = segString(sender, "card")
		if name == "" {
			name = segString(sender, "nickname")
		}
	}
	return uid, name
}

func (p *Platform) renderHistorySegments(item map[string]any, quotes map[string]historyBatchQuote) (string, []string, []core.ChannelHistoryAttachment) {
	segments, ok := item["message"].([]any)
	if !ok {
		raw := segString(item, "message")
		if raw == "" {
			raw = segString(item, "raw_message")
		}
		segments = parseCQString(raw)
	}
	var (
		b           strings.Builder
		replyPrefix string
		mentions    []string
		seenMention = make(map[string]struct{})
		attachments []core.ChannelHistoryAttachment
	)
	for _, raw := range segments {
		seg, _ := raw.(map[string]any)
		data, _ := seg["data"].(map[string]any)
		switch seg["type"] {
		case "text":
			b.WriteString(segString(data, "text"))
		case "at":
			qq := segString(data, "qq")
			if qq != "" && qq != "all" {
				if _, dup := seenMention[qq]; !dup {
					seenMention[qq] = struct{}{}
					mentions = append(mentions, qq)
				}
			}
			name := segString(data, "name")
			if name == "" {
				if qq == "all" {
					name = "全体成员"
				} else if p.selfID != 0 && qq == strconv.FormatInt(p.selfID, 10) && p.nickname != "" {
					name = p.nickname
				} else if tn := p.teammateName(qq); tn != "" {
					name = tn
				} else {
					name = qq
				}
			}
			if name != "" {
				b.WriteString("@" + name)
			}
		case "reply":
			if refID := segString(data, "id"); refID != "" && replyPrefix == "" {
				replyPrefix = p.historyReplyPrefix(refID, quotes)
			}
		case "image":
			url := segString(data, "url")
			name := segString(data, "file")
			if url != "" {
				attachments = append(attachments, core.ChannelHistoryAttachment{
					URL:         url,
					FileName:    name,
					ContentType: historyImageContentType(name),
					Size:        parseHistorySegSize(data["file_size"]),
				})
			}
			if summary := segString(data, "summary"); summary != "" {
				b.WriteString(summary)
			} else {
				b.WriteString("[图片]")
			}
		case "record":
			b.WriteString("[语音]")
		case "video":
			b.WriteString("[视频]")
		case "file":
			if name := segString(data, "name"); name != "" {
				b.WriteString("[文件 " + name + "]")
			} else {
				b.WriteString("[文件]")
			}
		case "forward":
			b.WriteString("[转发记录]")
		case "face":
			b.WriteString("[表情]")
		case "mface":
			if summary := segString(data, "summary"); summary != "" {
				b.WriteString(summary)
			} else {
				b.WriteString("[表情]")
			}
		}
	}
	text := strings.TrimSpace(b.String())
	if replyPrefix != "" {
		text = strings.TrimSpace(replyPrefix + text)
	}
	return text, mentions, attachments
}

func (p *Platform) historyReplyPrefix(refID string, quotes map[string]historyBatchQuote) string {
	var author, snippet string
	if q, ok := quotes[refID]; ok {
		author, snippet = q.author, q.text
	} else if entry, ok := p.loadQuote(refID); ok {
		author, snippet = entry.name, entry.content
	}
	if snippet == "" {
		return "[回复 #" + refID + "] "
	}
	// Source: mirrors platform/discord ChannelHistory 40-rune reply snippet cap.
	const replySnippetCap = 40
	r := []rune(snippet)
	if len(r) > replySnippetCap {
		snippet = string(r[:replySnippetCap]) + "…"
	}
	if author != "" {
		return "[回复 " + author + "：" + snippet + "] "
	}
	return "[回复 " + snippet + "] "
}

func historyImageContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

func parseHistorySegSize(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	}
	return 0
}
