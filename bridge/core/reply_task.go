package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// A user's reply to a task card or to a workspace report is about that work (user 10-29: the
// chat bot kept not getting what a reply meant). The bridge finds the work from the quoted
// message's id and gives the turn its background once per agent context: the board number and
// title, the handoff's 总目标/相关改动/用户原话 sections, the latest report, and a pointer to
// ws-forward when the work still runs in a workspace. The quote itself is kept whole
// (Session.renderReference).
//
// Ids of workspace reports in a chat channel (the 📬 posts and the lead's turn on a handback)
// are recorded with their board number in team_reply_tasks.json, so the lookup survives a
// bridge restart; task cards are found by their record's Task.MessageID.

const (
	replyTaskFile = "team_reply_tasks.json"
	changeHeading = "相关改动"
	// The quote is kept whole in the user's message (renderReference), so it is not repeated.
	replyTaskQuoteNote = "被回复的消息全文在用户这条消息的 [replying to …] 引用里。"
)

// SentMessageRecorder is implemented by platforms that can report the id of each message
// posted with a reply context (the platform's send call returns it). record gets every posted
// id. Which platforms do, and why the others cannot, is in platform/CAPABILITIES.md
// (checked by platform_parity_test.go).
type SentMessageRecorder interface {
	RecordSentMessages(replyCtx any, record func(id string)) any
}

// DetailThreadSender is implemented by platforms that can post text and put detail under it, in
// a thread or reply chain on that message (Discord, Slack). title heads the detail (the thread's
// name). Elsewhere the detail follows as a second post marked as details (postWithDetail).
type DetailThreadSender interface {
	SendWithDetail(ctx context.Context, replyCtx any, text, title, detail string) error
}

type replyTaskEntry struct {
	ID    string    `json:"id"`
	Board int       `json:"board"`
	At    time.Time `json:"at"`
	// Talk: the message is a bot's free reply in a chat turn (the turn's message was tied to the
	// work, or the turn handed it over), not a post that is about this one work by construction
	// (a workspace report, an accept post, a task card). Such a reply can speak of several works
	// at once (#2513, 12-07 17:54: 橘's answer reported on #2505 and ended by asking the user to
	// confirm the #2479 plan), so a reply to it is not handed over on its own.
	Talk bool `json:"talk,omitempty"`
}

var replyTaskStore struct {
	mu    sync.Mutex
	cache map[string][]replyTaskEntry // path → entries, oldest first
}

func replyTaskPath(dataDir string) string {
	return filepath.Join(dataDir, replyTaskFile)
}

func loadReplyTasksLocked(path string) []replyTaskEntry {
	if list, ok := replyTaskStore.cache[path]; ok {
		return list
	}
	var list []replyTaskEntry
	if raw, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(raw, &list); err != nil {
			slog.Warn("reply task: map unreadable", "path", path, "error", err)
			list = nil
		}
	}
	if replyTaskStore.cache == nil {
		replyTaskStore.cache = map[string][]replyTaskEntry{}
	}
	replyTaskStore.cache[path] = list
	return list
}

// noteReplyTask records that message id reports on board item board.
func (e *Engine) noteReplyTask(id string, board int) { noteReplyTaskEntry(e, id, board, false) }

// noteReplyTaskEntry records id under board; talk marks a bot's free chat reply (replyTaskEntry.Talk).
func noteReplyTaskEntry(e *Engine, id string, board int, talk bool) {
	if e == nil || e.dataDir == "" || id == "" || board <= 0 {
		return
	}
	path := replyTaskPath(e.dataDir)
	replyTaskStore.mu.Lock()
	defer replyTaskStore.mu.Unlock()
	open := e.openBoardIDs()
	var list []replyTaskEntry
	for _, en := range loadReplyTasksLocked(path) {
		// Entries of items no longer on the board (done or deleted) are dropped as the map is
		// written; open is nil when the board cannot be read, and then nothing is dropped.
		if open == nil || open[en.Board] {
			list = append(list, en)
		}
	}
	list = append(list, replyTaskEntry{ID: id, Board: board, At: time.Now(), Talk: talk})
	replyTaskStore.cache[path] = list
	raw, err := json.Marshal(list)
	if err != nil {
		return
	}
	if err := AtomicWriteFile(path, raw, 0o600); err != nil {
		slog.Warn("reply task: save map failed", "path", path, "error", err)
	}
}

// openBoardIDs is the set of ids on the open board (board.jsonl); nil when there is no team
// dir or the board file cannot be read.
func (e *Engine) openBoardIDs() map[int]bool {
	dir := e.teamStatusDir()
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, team.TaskBoardFile)); err != nil {
		return nil
	}
	open := map[int]bool{}
	for _, it := range readTeamTaskBoard(dir) {
		open[it.ID] = true
	}
	return open
}

func (e *Engine) replyTaskBoard(id string) int {
	b, _ := replyTaskLookup(e, id)
	return b
}

// replyTaskLookup is the work message id was last recorded under, and whether that tie is unsure:
// the id was recorded under more than one work, or it is a bot's free chat reply (Talk).
func replyTaskLookup(e *Engine, id string) (board int, unsure bool) {
	if e == nil || e.dataDir == "" || id == "" {
		return 0, false
	}
	replyTaskStore.mu.Lock()
	defer replyTaskStore.mu.Unlock()
	list := loadReplyTasksLocked(replyTaskPath(e.dataDir))
	for i := len(list) - 1; i >= 0; i-- {
		en := list[i]
		if en.ID != id {
			continue
		}
		if board == 0 {
			board = en.Board
		}
		if en.Talk || en.Board != board {
			unsure = true
		}
	}
	return board, unsure
}

// recordReplyTask makes every message posted with rc report on board item board.
func (e *Engine) recordReplyTask(p Platform, rc any, board int) any {
	r, ok := p.(SentMessageRecorder)
	if !ok || board <= 0 || e == nil || e.dataDir == "" {
		return rc
	}
	return r.RecordSentMessages(rc, func(id string) { e.noteReplyTask(id, board) })
}

// recordTurnReplyTask ties what a turn posts to the work its message msgID is about; before is
// the work msgID was tied to when the turn started. Sure only when that is the same one work and
// the turn handed over no other; else a free chat reply (Talk), when there is any work at all.
func recordTurnReplyTask(e *Engine, p Platform, rc any, msgID string, before int) any {
	b, unsure := replyTaskLookup(e, msgID)
	switch {
	case b <= 0:
		return rc
	case b == before && !unsure:
		return e.recordReplyTask(p, rc, b)
	default:
		return recordTalkReplyTask(e, p, rc, b)
	}
}

// recordTalkReplyTask is recordReplyTask for a bot's free chat reply (replyTaskEntry.Talk).
func recordTalkReplyTask(e *Engine, p Platform, rc any, board int) any {
	r, ok := p.(SentMessageRecorder)
	if !ok || board <= 0 || e == nil || e.dataDir == "" {
		return rc
	}
	return r.RecordSentMessages(rc, func(id string) { noteReplyTaskEntry(e, id, board, true) })
}

// noteInjectedMessage remembers a user message folded into interactiveKey's running turn, so
// noteTurnHandoffs ties it to the work that turn hands over too.
func (e *Engine) noteInjectedMessage(interactiveKey, msgID string) {
	if msgID == "" {
		return
	}
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil {
		return
	}
	state.mu.Lock()
	state.injectedMsgIDs = append(state.injectedMsgIDs, msgID)
	state.mu.Unlock()
}

// noteTurnHandoffs records the user messages of a lead turn (the one that started it and those
// folded in) under each task that turn
// handed to a workspace from this chat channel, so a later reply to that message is about the
// task (user 10-30 11:05 replied to their own request to change its acceptance criteria; the
// reply was not tied to the work and never reached the workspace).
func (e *Engine) noteTurnHandoffs(sessionKey string, msgIDs []string, start time.Time) {
	if e == nil || e.team == nil || len(msgIDs) == 0 || sessionKey == "" {
		return
	}
	chat := teamChatKey(sessionKey)
	if _, inWorkspace := e.workspaceOwner(teamChannelID(chat)); inWorkspace {
		return
	}
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.Chat != chat || !boardItemSince(it, start) || !speaksForWork(e, &it) {
			continue
		}
		for _, id := range msgIDs {
			e.noteReplyTask(id, it.ID)
		}
	}
}

// boardItemSince: the item was added or bound to a workspace at or after start.
func boardItemSince(it teamTaskBoardItem, start time.Time) bool {
	if b, err := time.Parse(time.RFC3339, it.Bound); err == nil && !b.Before(start) {
		return true
	}
	at, err := time.ParseInLocation("01-02 15:04", it.At, time.Local)
	if err != nil {
		return false
	}
	at = at.AddDate(start.Year(), 0, 0) // "MM-DD HH:MM" carries no year
	return !at.Before(start.Truncate(time.Minute))
}

// replyTask is the work a quoted message belongs to: a board item or a task card.
type replyTask struct {
	board int
	card  *Task
	// forwarded: the user's words were already handed to the workspace running this work
	// (forwardReplyToWorkspace); fwdFailed: that hand-over was tried and failed.
	forwarded, fwdFailed bool
	// unsure: the quoted message may be about more than this work (replyTaskLookup), so the reply
	// is neither handed over nor tied further; the lead judges which work it is about (#2513).
	unsure bool
}

func (t *replyTask) key() string {
	if t.board > 0 {
		return "board:" + strconv.Itoa(t.board)
	}
	return "card:" + t.card.ID
}

// replyTaskOf finds the work message id belongs to; nil when it is neither a recorded report
// nor a task card.
func (e *Engine) replyTaskOf(id string) *replyTask {
	if id == "" {
		return nil
	}
	if b, unsure := replyTaskLookup(e, id); b > 0 {
		return &replyTask{board: b, unsure: unsure}
	}
	if t := e.taskCardByMessage(id); t != nil {
		return &replyTask{card: t}
	}
	return nil
}

func (e *Engine) taskCardByMessage(id string) *Task {
	if e == nil || e.dataDir == "" {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(e.dataDir, "public-progress", "*", "*.json"))
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec progressRecord
		if json.Unmarshal(b, &rec) != nil || rec.Task == nil || rec.Task.MessageID != id {
			continue
		}
		return rec.Task
	}
	return nil
}

// noteReplyTaskOf marks msg's quote with the work it belongs to. It runs after the [ask]
// answer route (routeWorkspaceAnswer), which consumes replies to an open [ask].
func (e *Engine) noteReplyTaskOf(msg *Message) {
	if msg == nil || msg.FromBot || msg.Reference == nil || msg.Reference.ID == "" {
		return
	}
	msg.Reference.task = e.replyTaskOf(msg.Reference.ID)
	// #2386 (12-05 16:15): the user's reply is tied to the work its quote belongs to, so the bot's
	// answer to it (composeTurnResult: replyTaskBoard of the turn's message) belongs there too and
	// a reply to that answer — e.g. a progress answer — reaches the workspace again. Only the bot
	// that speaks for the work records it, and only in a chat channel.
	t := msg.Reference.task
	if t == nil || t.board <= 0 || t.unsure || msg.MessageID == "" || !msg.steersWork() {
		return
	}
	ch := msg.ChannelID
	if ch == "" {
		ch = sessionChannel(msg.SessionKey)
	}
	if _, inWorkspace := e.workspaceOwner(ch); ch == "" || inWorkspace {
		return
	}
	if it := e.boardItemByID(t.board); it != nil && it.DoneAt == "" && speaksForWork(e, it) {
		e.noteReplyTask(msg.MessageID, t.board)
	}
}

// replyForwardPrefix marks a user's reply handed to a running workspace: it changes the work.
const replyForwardPrefix = "打断：按新要求做。用户在聊天频道回复这件活："

// replyAnswerPrefix marks a user's reply to the question a paused task asked (ws-up --ask).
const replyAnswerPrefix = "用户在聊天频道答复了这件活的提问（原话）："

// forwardReplyToWorkspace hands a user's reply in a chat channel to the workspace still running
// the work it quotes (th say, which breaks into a running turn), so a changed requirement reaches the workspace at
// once (user 10-30 复盘: an 11:05 reply that changed the acceptance criteria stayed in the chat
// channel; the workspace built the old version). The chat lead's turn still runs and is told the
// words were handed over. Only the bot that speaks for the work forwards (speaksForWork: who
// handed it over, else the lead), and only replies made in a chat channel.
func (e *Engine) forwardReplyToWorkspace(p Platform, msg *Message) {
	if !msg.steersWork() || p == nil || msg.Reference == nil || msg.Reference.task == nil {
		return
	}
	t := msg.Reference.task
	if t.board <= 0 || t.unsure { // #2513: a guess never interrupts a workspace; the lead judges
		return
	}
	ch := msg.ChannelID
	if ch == "" {
		ch = sessionChannel(msg.SessionKey)
	}
	if ch == "" {
		return
	}
	if _, inWorkspace := e.workspaceOwner(ch); inWorkspace {
		return
	}
	it := e.boardItemByID(t.board)
	if it == nil || it.DoneAt != "" || it.Where == "" || !speaksForWork(e, it) {
		return
	}
	// Work paused on its own question (ws-up --ask) waits for exactly this reply: ws-forward
	// resumes it with the answer in a free workspace (ws-handoff --resume). 11-01 #855: the user
	// answered the lead's relay of the question, the answer stayed in the chat channel and the
	// workspace asked again.
	asked := it.waitsAnswer()
	if it.Backlog != "" || !asked && (it.WS == "" || it.Paused != "" || !e.workspaceHasOpenHandoff(it.WS)) {
		return
	}
	words := strings.TrimSpace(msg.Content)
	if msg.Reference.Full != "" {
		words = strings.TrimSpace(strings.Replace(words, msg.Reference.Full, "", 1))
	}
	if words == "" {
		return
	}
	if n := len(msg.Images) + len(msg.Files); n > 0 {
		words += "\n（附了 " + strconv.Itoa(n) + " 个图片/文件，在聊天频道的原消息里）"
	}
	// th say finds the task by its board number; ws-forward --notes only knows tasks ws-handoff recorded,
	// so it refused every reply to work handed out with th give. The answer to a paused question stays on
	// ws-forward: th again neither rolls the board back when no workspace takes it nor marks the words as
	// the user's.
	script, args := "th", []string{"say", strconv.Itoa(it.ID), replyForwardPrefix + words}
	if asked {
		script, args = "ws-forward", []string{"--notes", it.Where, replyAnswerPrefix + words}
	}
	out, err := e.runLeadScript(p.Name()+":"+ch, script, args...)
	if err != nil {
		t.fwdFailed = true
		slog.Warn("reply task: forward to workspace failed", "board_item", it.ID, "error", err, "output", strings.TrimSpace(string(out)))
		return
	}
	t.forwarded = true
	slog.Info("reply task: user reply handed to the running workspace", "board_item", it.ID, "workspace", it.WS, "msg_id", msg.MessageID)
}

// replyTaskBlock is the background of the work ref quotes, once per agent context.
func (e *Engine) replyTaskBlock(session *Session, ref *MessageReference) string {
	if ref == nil || ref.task == nil || session == nil {
		return ""
	}
	key := ref.task.key()
	sent := false
	session.UpdateTurnCtx(func(t *TurnCtxSent) {
		for _, k := range t.ReplyTasks {
			if k == key {
				sent = true
				return
			}
		}
	})
	if sent {
		return ""
	}
	body := e.replyTaskText(ref.task, replyTaskQuote(ref))
	if body == "" {
		return ""
	}
	session.UpdateTurnCtx(func(t *TurnCtxSent) { t.ReplyTasks = append(t.ReplyTasks, key) })
	return body
}

// replyTaskQuote points at the quoted message. Only platforms that wrap the quote in the
// message (Full, e.g. Discord) keep it whole there; for the others the text the platform gave
// (Reference.Text) is written here, and nothing when it gave only the id.
func replyTaskQuote(ref *MessageReference) string {
	if ref.Full != "" {
		return replyTaskQuoteNote
	}
	if t := strings.TrimSpace(ref.Text); t != "" {
		return "被回复的消息：" + truncateRelay(t, backgroundWordsLimit)
	}
	return ""
}

func (e *Engine) replyTaskText(t *replyTask, quote string) string {
	var b strings.Builder
	if t.unsure {
		b.WriteString("（用户回复的那条消息是一条对话回复，可能讲了不止一件活；系统只知道它和下面这件活有关，没有自动转给工作区。先看用户这句答的是哪件：是这件活的新要求再转过去，是别的事就照别的事处理。背景不用回应）\n")
	} else {
		b.WriteString("（用户回复的那条消息属于下面这件活，系统附上它的背景，不用回应这段）\n")
	}
	if t.card != nil {
		c := t.card
		b.WriteString("任务卡 " + c.ID + "「" + c.Title + "」，状态：" + string(c.State) + "\n")
		if p := strings.TrimSpace(c.LatestProgress); p != "" {
			b.WriteString("最近汇报：" + truncateRelay(p, backgroundWordsLimit) + "\n")
		}
		b.WriteString(quote)
		return strings.TrimRight(b.String(), "\n")
	}
	it := e.boardItemByID(t.board)
	if it == nil {
		return ""
	}
	b.WriteString("任务板 #" + strconv.Itoa(it.ID) + "「" + teamTaskBoardShort(*it) + "」：" + it.What + "\n")
	var parts []string
	for _, h := range []string{goalHeading, changeHeading, userWordsHeading} {
		if s := handoffSection(it.Where, h); s != "" {
			parts = append(parts, h+"：\n"+s)
		}
	}
	if len(parts) > 0 {
		b.WriteString("交接里记的：\n" + truncateRelay(strings.Join(parts, "\n"), backgroundWordsLimit) + "\n")
	}
	if s := strings.TrimSpace(it.Status); s != "" {
		b.WriteString("最近汇报：" + s + "\n")
	}
	b.WriteString(quote)
	if it.WS != "" && it.DoneAt == "" && e.workspaceHasOpenHandoff(it.WS) {
		plat, id, _ := strings.Cut(teamChatKey(it.WS), ":")
		if quote != "" {
			b.WriteString("\n")
		}
		switch {
		case t.forwarded:
			b.WriteString("这件活在工作区 " + channelLabel(plat, id) + " 进行中。用户这条已由系统原样转过去并标了「打断：按新要求做」，不要再用 th say 转一遍；用一句话告诉用户已转给在做的那边。")
		case t.fwdFailed:
			b.WriteString("这件活在工作区 " + channelLabel(plat, id) + " 进行中。系统自动转这条没成功，你用 th say " + strconv.Itoa(it.ID) + " \"<用户这条原话>\" 转过去。")
		default:
			b.WriteString("这件活在工作区 " + channelLabel(plat, id) + " 进行中，追加要求用 th say " + strconv.Itoa(it.ID) + " \"<话>\" 转过去。")
		}
	} else if owner := taskOwnerOf(*it); owner != "" {
		// 续改要明写是哪件（11-25 #2010）：新交接带 --follow，归属跟着旧活，不按用户在哪个频道说的
		if quote != "" {
			b.WriteString("\n")
		}
		plat, id, _ := strings.Cut(owner, ":")
		b.WriteString("这件活归 " + channelLabel(plat, id) + "。用户要续改就 th again " + strconv.Itoa(it.ID) + " \"<要补的话>\"，汇报和放行跟着回那里。")
	}
	return strings.TrimRight(b.String(), "\n")
}
