package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The dialogue of the old context, word for word (user 12-08: 「因为原生压缩会把执行也一起压缩，这些没什么屁用的」).
// In 71 large sessions of one bot (context over 80k at the end) the tool calls and outputs took a median of
// 147k runes, the assistant's words to the user 297 runes (P90 1816) and the user's messages 2 (P90 10): the
// dialogue is about 0.2% of a context. So a fresh context gets the dialogue whole and the execution not at
// all: each message a person sent and each reply the agent sent to them, in order, copied by the program
// from the bridge's own history (Session.History, kept for every agent), never rewritten by a model and
// never cut inside one message. The execution stays in the old transcript and the cheap model's minutes.
//
// Left out: timer turns (timerSourceMark), the blocks the bridge put before a person's words
// (stripStaleBlocks) and its delivery notes (dialogueText), silent replies (NO_REPLY). Tool calls and
// their output are not in the history at all.
const handoffDialogueTokens = 12000 // the dialogue section's budget, sealTokens estimate

// handoffDialogue renders the old context's dialogue as the 「对话原文」 section, "" when it has none.
// Entries after cutoff (the message that opens the new context, and anything else the old one never saw)
// are left out; a zero cutoff keeps them all. Over budget, the oldest go first, and in the part that does
// not fit whole a person's messages are kept before the agent's.
func handoffDialogue(hist []HistoryEntry, cutoff time.Time, budget int) string {
	type line struct {
		user bool
		text string
		n    int
	}
	var all []line
	for _, t := range hist {
		if !cutoff.IsZero() && t.Timestamp.After(cutoff) {
			continue
		}
		user := t.Role == "user"
		text := strings.TrimSpace(t.Content)
		who := "你"
		if user {
			if isTimerTurn(text) {
				continue
			}
			text, who = dialogueText(stripStaleBlocks(text)), "消息"
		} else {
			if IsSilentReply(text) {
				continue
			}
			if s, ok := stripStandaloneSilentLines(text); ok {
				text = strings.TrimSpace(s)
			}
		}
		if text == "" {
			continue
		}
		l := "[" + stamp(t.Timestamp) + " " + who + "] " + text
		all = append(all, line{user: user, text: l, n: sealTokens(l) + 1})
	}
	if len(all) == 0 {
		return ""
	}
	keep := make([]bool, len(all))
	left := budget
	i := len(all) - 1
	for ; i >= 0 && all[i].n <= left; i-- { // newest first, everything, until one does not fit
		keep[i] = true
		left -= all[i].n
	}
	for ; i >= 0; i-- { // the rest: a person's words only, as many as fit
		if all[i].user && all[i].n <= left {
			keep[i] = true
			left -= all[i].n
		}
	}
	var b strings.Builder
	b.WriteString("\n## 对话原文（本频道最近的人话和你的回复，含更早会话的对话；按时间顺序原样拷贝；工具调用和输出不在这里）\n")
	skipped := 0
	first := true
	flush := func() {
		if skipped == 0 {
			return
		}
		if first {
			fmt.Fprintf(&b, "（更早的 %d 句在旧记录里）\n", skipped)
		} else {
			fmt.Fprintf(&b, "（这里略去 %d 句，在旧记录里）\n", skipped)
		}
		skipped = 0
	}
	for j, l := range all {
		if !keep[j] {
			skipped++
			continue
		}
		flush()
		first = false
		b.WriteString(l.text + "\n")
	}
	return b.String()
}

// handoffDialogueCutoff: the last moment the old context saw, the later of its transcript's last activity
// and the agent's last reply in the history. The message being delivered now was added to the history
// before the handoff is built and is not part of the old dialogue.
func handoffDialogueCutoff(hist []HistoryEntry, h *SessionHandoff) time.Time {
	var at time.Time
	if h != nil {
		at = h.LastActivity
	}
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Role != "user" {
			if hist[i].Timestamp.After(at) {
				at = hist[i].Timestamp
			}
			break
		}
	}
	return at
}

// dropCurrentTurn: hist without the person's message this turn delivers (the last user entries whose words
// are in current); the bridge adds it to the history before the handoff is built.
func dropCurrentTurn(hist []HistoryEntry, current string) []HistoryEntry {
	for len(hist) > 0 {
		t := hist[len(hist)-1]
		words := strings.TrimSpace(t.Content)
		if t.Role != "user" || words == "" || !strings.Contains(current, words) {
			break
		}
		hist = hist[:len(hist)-1]
	}
	return hist
}

// dialogueText is a person's turn without the bridge's notes (slimHandoffEntry's rules), each message whole.
func dialogueText(text string) string {
	if strings.Contains(text, "（频道里你上次看到之后的消息") || strings.Contains(text, bufferedBacklogNote) {
		if before, latest, ok := strings.Cut(text, "\n"+latestMark+"\n"); ok && strings.TrimSpace(latest) != "" {
			old := slimEntry(before, false)
			if old != "" {
				return "旧频道记录（非本条原话）：\n" + old + "\n本条消息：\n" + slimEntry(latest, false)
			}
			return slimEntry(latest, false)
		}
	}
	return slimEntry(text, false)
}

// handoffWorkspaceTask: for a workspace context, the task it was handed (the board item bound to it,
// workspaceBoardItem): the handoff file's path and its 用户原话 section as written. Such a context is one
// dispatch and a long run, with little dialogue; it goes on from the task, so the new context gets the
// task's own words, not a summary. "" when it is nil (not a workspace, or no task bound).
func handoffWorkspaceTask(it *teamTaskBoardItem) string {
	if it == nil || it.Where == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## 这个工作区的活 #%d（交接文件 %s；验收标准等全文在文件里）\n", it.ID, it.Where)
	if words := strings.TrimSpace(handoffSection(it.Where, userWordsHeading)); words != "" {
		b.WriteString("### " + userWordsHeading + "\n" + words + "\n")
	}
	return b.String()
}

// handoffRunningLines: the background runs (bgrun) of sessionKey's chat still running, one line each with
// the command's first line and the run directory; "" when there is none. Read from the run records
// (watchBackgroundRun's rule: no exit record and the process alive) in dataDir/runs.
func handoffRunningLines(dataDir, sessionKey string) string {
	if dataDir == "" || sessionKey == "" {
		return ""
	}
	dir := filepath.Join(dataDir, "runs")
	runs, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	key := teamChatKey(sessionKey)
	var b strings.Builder
	for _, r := range runs {
		d := filepath.Join(dir, r.Name())
		session, err := os.ReadFile(filepath.Join(d, "session"))
		if err != nil || teamChatKey(strings.TrimSpace(string(session))) != key {
			continue
		}
		if _, err := os.Stat(filepath.Join(d, "exit")); err == nil || !backgroundRunAlive(d) {
			continue
		}
		cmd, _ := os.ReadFile(filepath.Join(d, "cmd"))
		first, _, _ := strings.Cut(strings.TrimSpace(string(cmd)), "\n")
		fmt.Fprintf(&b, "- %s：%s（%s）\n", r.Name(), clipRunes(first, handoffEntryRunes, false), d)
	}
	if b.Len() == 0 {
		return ""
	}
	return "\n## 在跑的后台命令（按运行记录，结束时桥会叫你）\n" + b.String()
}
