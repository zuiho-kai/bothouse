package core

import (
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

type turnEnvelope struct {
	request      string // the sender's own words, without quoted messages or backfill
	chat, recall bool
	standing     string
	background   []string
	blocks       []turnBlock
}

type turnBlock struct {
	name, text string
	priority   int
}

func (envelope *turnEnvelope) add(name, text string) {
	for _, block := range envelope.blocks {
		if block.text == text {
			return
		}
	}
	priority := 0
	switch name {
	case "task_state", "task_checkpoint", "reply_task", "lead_handoff":
		priority = 1
	case "handoff", "backfill":
		priority = 2
	case "turn_ctx":
		priority = 3
	case "memory", "team", "member", "life_page":
		priority = 4
	}
	envelope.blocks = append(envelope.blocks, turnBlock{name, text, priority})
}

func (envelope *turnEnvelope) remaining(session *Session) int {
	limit := 5000
	if session != nil {
		session.UpdateTurnCtx(func(sent *TurnCtxSent) {
			if sent.delivery != nil && sent.delivery.continuous {
				limit = 500
			}
		})
	}
	left := limit - sealTokens(envelope.standing)
	for _, block := range envelope.blocks {
		left -= sealTokens(block.text) + 1
	}
	return left
}

func (envelope *turnEnvelope) render(engine *Engine, session *Session, key, content string) string {
	for _, back := range envelope.background {
		// Channel history already fits the reader's window. Leave it in place
		// before the current message, even when the handoff fills the budget.
		// Oversized fallback buffers still use the recoverable background path.
		if utf8.RuneCountInString(back) > backfillMaxTotalRune && strings.Contains(content, back+"\n\n") {
			content = strings.Replace(content, back+"\n\n", "", 1)
			envelope.add("backfill", back)
		}
	}
	limit := (&turnEnvelope{}).remaining(session)
	left := limit - sealTokens(envelope.standing)
	order := make([]int, len(envelope.blocks))
	for index := range order {
		order[index] = index
	}
	sort.SliceStable(order, func(first, second int) bool {
		return envelope.blocks[order[first]].priority < envelope.blocks[order[second]].priority
	})
	sizes := []any{"session", key, "standing", utf8.RuneCountInString(envelope.standing)}
	var reasons []string
	for _, index := range order {
		block := &envelope.blocks[index]
		if sealTokens(block.text)+1 > left && block.priority > 0 {
			block.text = block.fit(engine, key, left-1)
		}
		left -= sealTokens(block.text) + 1
		if left < 0 {
			reasons = append(reasons, block.name)
		}
		sizes = append(sizes, block.name, utf8.RuneCountInString(block.text))
	}
	var prefix strings.Builder
	for index := len(envelope.blocks) - 1; index >= 0; index-- {
		prefix.WriteString(envelope.blocks[index].text)
		prefix.WriteString("\n\n")
	}
	background := envelope.standing + prefix.String()
	if background != "" {
		sizes = append(sizes, "chars", utf8.RuneCountInString(background), "estimated_tokens", sealTokens(background), "target", limit)
		if sealTokens(background) > limit {
			sizes = append(sizes, "required_or_unavailable", append(reasons, "standing"))
		}
		slog.Info("turn blocks injected", sizes...)
	}
	return prefix.String() + content
}

var dialogueEntryStart = regexp.MustCompile(`^\[(?:\?|\d\d-\d\d \d\d:\d\d) (消息|你)\] `)
var historyEntryStart = regexp.MustCompile(`^\[\d\d:\d\d，`)

func (block turnBlock) fit(engine *Engine, key string, left int) string {
	if block.name == "task_state" && block.text == taskStateUnchanged {
		return block.text
	}
	if block.name == "memory" {
		head, _, _ := strings.Cut(block.text, "\n")
		return head + "\n目录过长，按需读原文件。"
	}
	id := StashCtxForChat(engine.dataDir, block.text, key)
	if id == "" {
		return block.text
	}
	stored, err := ReadCtxForCaller(engine.dataDir, id, engine.name)
	if err != nil || stored != block.text {
		return block.text
	}
	note := fmt.Sprintf("全文 [#%s]，按需运行 `%s %s`。", id, ctxCmd(), id)
	lines := strings.Split(block.text, "\n")
	if block.name == "handoff" || block.name == "backfill" {
		entries := lines[:1]
		inMessage := false
		for _, line := range lines[1:] {
			switch {
			case dialogueEntryStart.MatchString(line), historyEntryStart.MatchString(line):
				inMessage = true
			case line == handoffEnd, strings.HasPrefix(line, "## "), strings.HasPrefix(line, "（这里略去"):
				inMessage = false
			case inMessage:
				entries[len(entries)-1] += "\n" + line
				continue
			}
			entries = append(entries, line)
		}
		lines = entries
	}
	head := lines[0]
	if block.name == "backfill" {
		head = "（频道旧消息，非本轮要求）"
	}
	if len(lines) == 1 || sealTokens(head) > 300 {
		head = "【" + block.name + "】"
	}
	result := head + "\n" + note
	left -= sealTokens(result) + 1
	var keep []string
	for index := 1; index < len(lines); index++ {
		line := lines[index]
		if block.name == "backfill" {
			line = lines[len(lines)-index]
		}
		if line == "" {
			continue
		}
		if block.name == "task_state" && sealTokens(line) > left {
			line = taskStateIndex(line)
		}
		required := block.name == "task_state" || line == handoffEnd || line == taskCheckpointEnd || dialogueEntryStart.MatchString(line) && strings.Contains(line, "消息] ") && sealTokens(line) < 100
		if sealTokens(line)+1 > left && !required {
			continue
		}
		keep = append(keep, line)
		left -= sealTokens(line) + 1
	}
	if block.name == "backfill" {
		for first, last := 0, len(keep)-1; first < last; first, last = first+1, last-1 {
			keep[first], keep[last] = keep[last], keep[first]
		}
	}
	if len(keep) > 0 {
		result += "\n" + strings.Join(keep, "\n")
	}
	if len(result) >= len(block.text) {
		return block.text
	}
	return result
}
