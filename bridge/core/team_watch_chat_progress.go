package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// #2503: the ten-minute watch renewed a working handoff silently (team_watch.go check), so a chat
// heard nothing of a running task unless the workspace itself ran ws-up: 12-07 #2452 was in work
// from 17:03 to 17:45 and its chat got no message (user 17:45「不是定期汇报进度么，为什么一个小时没
// 消息」「不是搞定期+事件推送了么」). Now every renewal also posts one plain progress line to the
// task's owner chat (where it is, whether it is stuck), whatever the workspace posts itself, and a
// turn cut by a bridge restart says so in that chat at once (deliverTurnResume).

// postChatProgress posts the periodic progress of handoff h (workspace key) to its owner chat.
// Non-fatal: a failed post is one log line, the renewal stands.
func (w *handoffWatch) postChatProgress(p Platform, key string, h TeamHandoff, progressed watchProgress, background bool, since, now time.Time) {
	if w == nil || w.e == nil || p == nil || h.Board <= 0 {
		return
	}
	text, at := w.workspaceLatest(key)
	if text == "" || isToolStepOnly(text) || !at.After(since) || !hasCJK(text) {
		// !hasCJK: 20:2x a held line read 「做到哪：No failing checks. Merge (pinned to …」, the
		// workspace's English self-talk, not a plain-words progress for the chat.
		// #2503 19:2x (user「你这个毫无任何价值」): a line without the workspace's own fresh words
		// says nothing; skip it rather than post 「工作区还没说话」 or 「在读文件」.
		slog.Info("team watch: chat progress skipped, no fresh words", "workspace", key, "board", h.Board, "text", text, "at", at)
		return
	}
	on := chatProgressOn(w.e.dataDir)
	if !progressNewWords(w.e.dataDir, h.Board, on, text) {
		// 20:12/20:13 a restart re-checked #2503 a minute after the last check: the same words again.
		slog.Info("team watch: chat progress skipped, same words as last time", "workspace", key, "board", h.Board)
		return
	}
	if it := w.e.boardItemByID(h.Board); it != nil && strings.TrimSpace(it.Short) != "" {
		h.Title = it.Short // the board's short name; h.Title is the whole task text
	}
	msg := watchChatProgressText(h, text, at, progressed, background, since, now)
	if !on {
		slog.Info("team watch: chat progress held (off)", "workspace", key, "board", h.Board, "text", msg)
		return
	}
	if err := w.sendOwner(p, h, msg); err != nil {
		slog.Warn("team watch: chat progress not posted", "workspace", key, "board", h.Board, "error", err)
		return
	}
	slog.Info("team watch: chat progress posted", "workspace", key, "board", h.Board, "chat", h.Chat)
}

// watchChatProgressText builds the line: 做到哪 from the workspace's latest words (or its latest
// tool step said plainly), 卡在哪 from what the check saw. background: no turn runs, only a
// background command or sub-agent.
func watchChatProgressText(h TeamHandoff, text string, at time.Time, progressed watchProgress, background bool, since, now time.Time) string {
	name := h.Name
	if name == "" {
		name = "工作区"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "⏳ #%d 进度（%s，已做 %s）", h.Board, name, watchSpan(now.Sub(h.At)))
	if t := strings.TrimSpace(h.Title); t != "" {
		fmt.Fprintf(&b, "：%s", t)
	}
	b.WriteString("\n做到哪：")
	if text == "" {
		b.WriteString("工作区还没说话")
	} else {
		b.WriteString(text)
		if !at.IsZero() {
			fmt.Fprintf(&b, "（%s前）", watchSpan(now.Sub(at)))
		}
	}
	b.WriteString("\n卡在哪：")
	switch {
	case background:
		b.WriteString("在等后台命令跑完，跑完会自动接着做")
	case progressed == watchProgressBusy:
		fmt.Fprintf(&b, "这 %s没新动静，还占着在跑；再没动静会被叫醒重来", watchSpan(now.Sub(since)))
	default:
		b.WriteString("没卡，在往下做")
	}
	return b.String()
}

// watchSpan: a duration in 分钟 / 小时 for the chat line.
func watchSpan(d time.Duration) string {
	if d < time.Minute {
		return "不到 1 分钟"
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", int(d/time.Minute))
	}
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	if m == 0 {
		return fmt.Sprintf("%d 小时", h)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", h, m)
}

// workspaceLatest: the newest words of any session of workspace key from the turn journal — the
// first line of its latest text, else its latest tool step said plainly — and when it changed.
// Empty when no turn of the workspace is on record (the journal drops an entry when its turn ends).
func (w *handoffWatch) workspaceLatest(key string) (string, time.Time) {
	var text, step string
	var at time.Time
	for _, x := range w.engines() {
		if x == nil {
			continue
		}
		j := x.turnJournalStore()
		if j == nil {
			continue
		}
		for _, en := range j.List() {
			if en.LastText == "" && en.LastStep == "" || !en.ProgressAt.After(at) {
				continue
			}
			if _, ok := interactiveSessionInWorkspace(en.InteractiveKey, key); !ok {
				continue
			}
			text, step, at = en.LastText, en.LastStep, en.ProgressAt
		}
	}
	// The journal drops an entry when its turn ends (a workspace waiting on a background command
	// has none): fall back to the last words its sessions said in this process (#2503 18:53, every
	// line read 「工作区还没说话」 while the four workspaces waited on bgrun).
	if text == "" && step == "" {
		for _, x := range w.engines() {
			if x == nil {
				continue
			}
			if j := x.turnJournalStore(); j != nil {
				if t, st, a := lastWordsFor(j.path).in(key); a.After(at) {
					text, step, at = t, st, a
				}
			}
		}
	}
	// 19:53 a progress line read 「做到哪：NO_REPLY」: a silent-reply marker is not progress.
	if t := firstPlainLine(stripSilentReply(text)); t != "" {
		return t, at
	}
	if s := plainToolStep(step); s != "" {
		return s, at
	}
	return "", at
}

// lastWords: the latest text and tool step of each interactive session (key as in the turn journal),
// kept after its turn ends — and across restarts, in last-words.json next to the journal — so the
// periodic progress still says what the workspace last did (#2503 19:13: the first line after a
// restart read 「工作区还没说话」 again). One store per journal file (each engine has its own).
type sessionWords struct {
	Text string    `json:"text,omitempty"`
	Step string    `json:"step,omitempty"`
	At   time.Time `json:"at"`
}

type lastWordsStore struct {
	mu     sync.Mutex
	path   string
	m      map[string]sessionWords
	loaded bool
	saved  time.Time
}

var lastWordsStores sync.Map // last-words.json path -> *lastWordsStore

func lastWordsFor(journalPath string) *lastWordsStore {
	if journalPath == "" {
		return nil
	}
	path := filepath.Join(filepath.Dir(journalPath), "last-words.json")
	v, _ := lastWordsStores.LoadOrStore(path, &lastWordsStore{path: path, m: map[string]sessionWords{}})
	return v.(*lastWordsStore)
}

func (s *lastWordsStore) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if data, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(data, &s.m)
	}
	if s.m == nil {
		s.m = map[string]sessionWords{}
	}
}

// mergeDiskLocked takes the newer words from the file: the watch and the workspace's turns can
// run in different processes (an overlapped restart keeps the old one finishing its turns).
func (s *lastWordsStore) mergeDiskLocked() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var disk map[string]sessionWords
	if json.Unmarshal(data, &disk) != nil {
		return
	}
	for k, w := range disk {
		if w.At.After(s.m[k].At) {
			s.m[k] = w
		}
	}
}

// remember records the words of session key; the file is written at most once per
// turnJournalProgressSave (the journal's own progress throttle).
func (s *lastWordsStore) remember(key, text, step string, at time.Time) {
	text = stripSilentReply(text) // a NO_REPLY turn keeps what the session said before
	if s == nil || key == "" || text == "" && step == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	if text == "" {
		text = s.m[key].Text // a new turn that only ran tools so far: keep what the session last said
	}
	s.m[key] = sessionWords{text, step, at}
	if at.Sub(s.saved) < turnJournalProgressSave {
		return
	}
	s.saved = at
	s.mergeDiskLocked() // never write back over newer words another process saved
	if data, err := json.Marshal(s.m); err == nil {
		if err := AtomicWriteFile(s.path, data, 0o600); err != nil {
			slog.Debug("last words: save failed", "path", s.path, "error", err)
		}
	}
}

// in: the newest remembered words of any session of workspace key.
func (s *lastWordsStore) in(key string) (text, step string, at time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	s.mergeDiskLocked()
	for k, w := range s.m {
		if _, ok := interactiveSessionInWorkspace(k, key); ok && w.At.After(at) {
			text, step, at = w.Text, w.Step, w.At
		}
	}
	return text, step, at
}

// firstPlainLine: the first non-empty line of s, whitespace collapsed, escapes and control
// characters dropped.
func firstPlainLine(s string) string {
	s = ansiEscape.ReplaceAllString(s, "")
	for _, line := range strings.Split(s, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		line = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, line)
		if line != "" {
			return line
		}
	}
	return ""
}

// plainToolStep: a journal tool step（「Bash cd ~/…」「Read {…}」）said plainly, without the command.
func plainToolStep(step string) string {
	tool, _, _ := strings.Cut(strings.TrimSpace(step), " ")
	if tool == "" {
		return ""
	}
	switch strings.ToLower(tool) {
	case "bash", "run_command", "shell", "exec_command":
		return "在跑命令"
	case "read", "read_file", "view_file":
		return "在读文件"
	case "edit", "write", "multiedit", "write_file", "replace_file_content", "apply_patch":
		return "在改文件"
	case "grep", "glob", "grep_search", "find_by_name", "list_dir":
		return "在搜代码"
	case "agent", "task":
		return "在派子任务"
	case "websearch", "webfetch", "search_web", "read_url_content":
		return "在查网页"
	}
	return "在用工具 " + tool
}

// The restart event: a resumed workspace turn tells its task's owner chat at once, every time.
// notifyResumeOwnerChat: the turn en of a workspace was cut by a restart and is resumed; say so in
// the owner chat of the task in work there. Nothing for a session outside a workspace.
func notifyResumeOwnerChat(e *Engine, en TurnJournalEntry) {
	if e == nil || en.SessionKey == "" {
		return
	}
	key := teamChatKey(en.SessionKey)
	if !e.isWorkspaceKey(key) {
		return
	}
	id := e.workspaceHandoffID(en.SessionKey)
	if id == "" {
		return
	}
	h, ok := e.workspaceHandoffByID(key, id)
	if !ok || h.Board <= 0 {
		return
	}
	plat, _, _ := strings.Cut(key, ":")
	p := e.lookupReadyPlatform(plat)
	if p == nil {
		return
	}
	name := h.Name
	if name == "" {
		name = "工作区"
	}
	msg := fmt.Sprintf("🔁 #%d 被桥重启打断了一轮（%s），已自动接着做", h.Board, name)
	if !chatProgressOn(e.dataDir) {
		slog.Info("turn resume: owner chat notice held (off)", "board", h.Board, "workspace", key)
		return
	}
	if err := newHandoffWatch(e).sendOwner(p, h, msg); err != nil {
		slog.Warn("turn resume: owner chat notice failed", "board", h.Board, "workspace", key, "error", err)
		return
	}
	slog.Info("turn resume: owner chat told of the restart", "board", h.Board, "workspace", key)
}

// chatProgressOn: the progress posts of this file go to the chats only while the file
// <data dir>/team-watch-progress.on exists. User 12-07 19:23「其他进展报告都暂停，纯浪费」「修好再开」:
// off by default; while off the line that would have gone out is logged (held), so it can be read
// before turning it on (touch the file; rm it to stop again, no restart).
func chatProgressOn(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(dataDir, "team-watch-progress.on"))
	return err == nil
}

// isToolStepOnly: text is only a plainToolStep phrase (「在读文件」), not the workspace's own words.
func isToolStepOnly(text string) bool {
	switch text {
	case "在跑命令", "在读文件", "在改文件", "在搜代码", "在派子任务", "在查网页":
		return true
	}
	return strings.HasPrefix(text, "在用工具 ")
}

var progressLastMu sync.Mutex

// progressNewWords: text differs from the words last said for board (kept in
// <data dir>/team-watch-progress-last.json, shared by the role engines and by the old and new
// process of a restart); records text when it does.
// on: posts are going out; while off the held lines are tracked apart, so turning on does not
// swallow the first real post.
func progressNewWords(dataDir string, board int, on bool, text string) bool {
	if dataDir == "" {
		return true
	}
	progressLastMu.Lock()
	defer progressLastMu.Unlock()
	path := filepath.Join(dataDir, "team-watch-progress-last.json")
	m := map[string]string{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	k := fmt.Sprint(board)
	if !on {
		k = "off:" + k
	}
	if m[k] == text {
		return false
	}
	m[k] = text
	if data, err := json.Marshal(m); err == nil {
		if err := AtomicWriteFile(path, data, 0o600); err != nil {
			slog.Debug("team watch: progress words not saved", "path", path, "error", err)
		}
	}
	return true
}

// hasCJK: text has at least one Chinese character.
func hasCJK(text string) bool {
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
