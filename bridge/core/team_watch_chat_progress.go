package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	// 12-08 #2542: handed back 02:04, accepted 02:07, yet 02:10 still posted 「在往下做」: a live bgrun
	// command keeps the watch renewing (check: background), and the renewal posts. A task that is
	// no longer in work in this workspace (returned, closed, paused, claimed elsewhere) has no
	// progress to tell.
	if w.taskLeftWorkspace(key, h) {
		slog.Info("team watch: chat progress skipped, task not in work here", "workspace", key, "board", h.Board)
		return
	}
	text, at, stuck := w.workspaceNews(key, h, since, now)
	if text == "" {
		// #2524 修法第 5 条: nothing real happened in this window (no background command, no task
		// post, no branch push); the turn's own last words are not read any more (#2503 19:2x 用户
		// 「你这个毫无任何价值」 on lines that could only say 「工作区还没说话」).
		slog.Info("team watch: chat progress skipped, nothing real", "workspace", key, "board", h.Board)
		return
	}
	on := w.e.progressOn.Load() // held and posted lines are tracked apart (progressNewWords)
	if !progressNewWords(w.e.dataDir, h.Board, on, progressWordsKey(text)) {
		// 20:12/20:13 a restart re-checked #2503 a minute after the last check: the same words again;
		// 12-07 23:40/23:50 #2452 differed only in the minute count of a log line. Time numbers do not
		// count as new words (progressWordsKey).
		slog.Info("team watch: chat progress held", "workspace", key, "board", h.Board, "why", "和上次一样", "text", text)
		return
	}
	if it := w.e.boardItemByID(h.Board); it != nil && strings.TrimSpace(it.Short) != "" {
		h.Title = it.Short // the board's short name; h.Title is the whole task text
	}
	msg := watchChatProgressText(h, text, at, progressed, background, stuck, since, now)
	if err := w.sendProgress(p, h, msg); err != nil {
		slog.Warn("team watch: chat progress not posted", "workspace", key, "board", h.Board, "error", err)
		return
	}
}

// sendProgress is the only way a progress post of this file reaches a chat: the owner chat of h,
// judged at the proactive door (holdProgress). A held post is logged with its text, so the line
// can be read before the switch is turned on. TestTimedChatPostsGoThroughDoor keeps it that way.
func (w *handoffWatch) sendProgress(p Platform, h TeamHandoff, msg string) error {
	owner, err := w.e.handoffOwnerChat(h)
	if err != nil {
		return err
	}
	if why := w.e.holdProgress(owner); why != "" {
		slog.Info("team watch: chat progress held", "board", h.Board, "chat", owner, "why", why, "text", msg)
		return nil
	}
	if err := w.sendNotice(p, owner, msg); err != nil {
		return err
	}
	slog.Info("team watch: chat progress posted", "board", h.Board, "chat", owner, "text", msg)
	return nil
}

// watchChatProgressText builds the line: 做到哪 from what really happened (workspaceNews), 卡在哪
// from what the check saw. stuck: the 卡在哪 line of a background command that stopped writing, when
// there is one. background: no turn runs, only a background command or sub-agent.
func watchChatProgressText(h TeamHandoff, text string, at time.Time, progressed watchProgress, background bool, stuck string, since, now time.Time) string {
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
	b.WriteString(text)
	if !at.IsZero() {
		fmt.Fprintf(&b, "（%s前）", watchSpan(now.Sub(at)))
	}
	b.WriteString("\n卡在哪：")
	switch {
	case stuck != "":
		b.WriteString(stuck)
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

// progressLineLen: the longest 做到哪 piece (runes). 本次加的：一行进度里放得下一行日志或一句帖子。
const progressLineLen = 160

// progressSaidMaxAge: a line the workspace said earlier than this no longer tells where it is.
// 30 minutes is the longest gap between two patrols (user 12-07「不超过30分钟，最短3分钟」): a line
// older than that has been through a whole patrol without the workspace saying anything new.
// 12-07 #2540 showed a log line 「1 小时 57 分钟前」 as the progress.
const progressSaidMaxAge = 30 * time.Minute

// workspaceNews: what really happened in workspace key, in this order. The workspace's own words
// first (saidNews: the newest post in the task's post, else a branch pushed from the workspace;
// none older than progressSaidMaxAge); when a background command is live, 「后台在跑 <name>（已跑 N
// 分钟）」 follows them, or stands alone when the workspace has no words — the raw last log line is
// never shown (12-07: 「日志末行：[chrome_driver +5.1m] DevEnv id=…」). stuck: the 卡在哪 of a
// command whose output stopped. "" text when there is nothing: the line is then not posted.
func (w *handoffWatch) workspaceNews(key string, h TeamHandoff, since, now time.Time) (text string, at time.Time, stuck string) {
	for _, e := range w.engines() {
		if e == nil {
			continue
		}
		if run := e.watchBackgroundRun(key); run != "" {
			bg, stuck := backgroundRunNews(filepath.Join(e.backgroundRunsDir(), run), run, now)
			said, sat := w.saidNews(key, h, now.Add(-progressSaidMaxAge), now)
			if said == "" {
				return bg, time.Time{}, stuck
			}
			return fmt.Sprintf("%s（%s前）。%s", said, watchSpan(now.Sub(sat)), bg), time.Time{}, stuck
		}
	}
	text, at = w.saidNews(key, h, since, now)
	return text, at, ""
}

// saidNews: the workspace's newest words not before from and not older than progressSaidMaxAge.
func (w *handoffWatch) saidNews(key string, h TeamHandoff, from, now time.Time) (string, time.Time) {
	if min := now.Add(-progressSaidMaxAge); from.Before(min) {
		from = min
	}
	if text, at := taskPostLatest(key, h.Board); text != "" && !at.Before(from) {
		if text = taskPostWords(text); text != "" {
			return truncateRunes(text, progressLineLen), at
		}
	}
	for dir := range w.workspaceDirs(key) {
		if branch, subject, at := lastBranchPush(w.e.ctx, dir); branch != "" && !at.Before(from) {
			return truncateRunes(fmt.Sprintf("推了分支 %s：%s", branch, subject), progressLineLen), at
		}
	}
	return "", time.Time{}
}

// bgrunStalled: the marker bgrun writes as its last log line when the output stopped.
var bgrunStalled = regexp.MustCompile(`疑似卡住：已跑 \d+ 分钟，最近 (\d+) 分钟日志一点没长`)

// backgroundRunNews: 「后台在跑 <name>（已跑 N 分钟）」 for the bgrun run in dir (N from its start,
// the cmd file; left out when unknown). The log is read only to see the stall marker: stuck is then
// 「后台命令 <name> N 分钟没有新输出」.
func backgroundRunNews(dir, run string, now time.Time) (news, stuck string) {
	name := bgrunName(run)
	news = "后台在跑 " + name
	if fi, err := os.Stat(filepath.Join(dir, "cmd")); err == nil {
		news += fmt.Sprintf("（已跑 %s）", watchSpan(now.Sub(fi.ModTime())))
	}
	if m := bgrunStalled.FindStringSubmatch(lastLogLine(filepath.Join(dir, "log"))); m != nil {
		stuck = fmt.Sprintf("后台命令 %s %s 分钟没有新输出", name, m[1])
	}
	return news, stuck
}

var progressTimeWords = regexp.MustCompile(`（已跑 [^）]*）|（(?:不到 1|\d+)[^）]*前）`)

// progressWordsKey: text with its time numbers (「已跑 N 分钟」, 「N 分钟前」) taken out, the key for
// 「same words as last time」.
func progressWordsKey(text string) string { return progressTimeWords.ReplaceAllString(text, "") }

// bgrunName: the name given to bgrun, from its run directory 「1207-200835-<name>-<pid>」.
func bgrunName(run string) string {
	parts := strings.Split(run, "-")
	if len(parts) >= 4 {
		return strings.Join(parts[2:len(parts)-1], "-")
	}
	return run
}

// workspaceDirs: the working directories of the sessions in workspace key.
func (w *handoffWatch) workspaceDirs(key string) map[string]bool {
	dirs := map[string]bool{}
	for _, e := range w.engines() {
		if e == nil {
			continue
		}
		e.interactiveMu.Lock()
		for k, state := range e.interactiveStates {
			if _, ok := interactiveSessionInWorkspace(k, key); ok {
				state.mu.Lock()
				if state.workspaceDir != "" {
					dirs[state.workspaceDir] = true
				}
				state.mu.Unlock()
			}
		}
		e.interactiveMu.Unlock()
	}
	return dirs
}

// lastBranchPush: the latest push from the repository at dir to its upstream — the branch, the
// pushed commit's subject and when (the push, not the commit). Empty when dir has none.
func lastBranchPush(ctx context.Context, dir string) (branch, subject string, at time.Time) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "reflog", "show", "@{upstream}", "--grep-reflog=^update by push$", "-1", "--date=unix", "--format=%gD%x09%s").Output()
	if err != nil {
		return "", "", time.Time{}
	}
	ref, subject, _ := strings.Cut(strings.TrimSpace(string(out)), "\t")
	name, stamp, ok := strings.Cut(ref, "@{")
	if !ok {
		return "", "", time.Time{}
	}
	sec, err := strconv.ParseInt(strings.TrimSuffix(stamp, "}"), 10, 64)
	if err != nil {
		return "", "", time.Time{}
	}
	name = strings.TrimPrefix(name, "refs/remotes/")
	if _, b, ok := strings.Cut(name, "/"); ok {
		name = b
	}
	return name, firstPlainLine(subject), time.Unix(sec, 0)
}

// taskPosts: the newest post each workspace (by chat key) and each board item put into its task's
// post (taskPoster), with when — the 「任务帖最新一条」 of the progress line.
var taskPosts = struct {
	sync.Mutex
	m map[string]sessionWords
}{m: map[string]sessionWords{}}

func noteTaskPost(key, text string) {
	if key == "" || strings.TrimSpace(text) == "" {
		return
	}
	if taskPostBridgeLine(firstPlainLine(text)) {
		return // the bridge's own notice says nothing of the work: the earlier human line stays the latest
	}
	taskPosts.Lock()
	taskPosts.m[key] = sessionWords{Text: firstPlainLine(text), At: time.Now()}
	taskPosts.Unlock()
}

func taskPostBoardKey(hid int) string { return fmt.Sprintf("board:%d", hid) }

// taskPostLatest: the newer of what workspace key and board item hid last posted.
func taskPostLatest(key string, hid int) (string, time.Time) {
	taskPosts.Lock()
	defer taskPosts.Unlock()
	a, b := taskPosts.m[key], taskPosts.m[taskPostBoardKey(hid)]
	if b.At.After(a.At) {
		a = b
	}
	return a.Text, a.At
}

// taskPostBridgeLine: line is a notice the bridge itself posted (the restart notice), not words of
// the workspace. Same source as the post: turnResumeNotice (turn_resume.go).
func taskPostBridgeLine(line string) bool {
	return strings.HasPrefix(line, turnResumeNotice)
}

// boardEchoMark ends the stock phrase ws-up echoes into the workspace's task post after
// 「📝 进度已记在任务板，没报到聊天频道（只有 [report] 和 --ask 才转）：」 (bridge/contrib/lead/ws-up:639,
// the `say(...)` of a plain progress). Python cannot be imported here, so the phrase is cut by its
// stable mark: from the leading 「📝 」 to the first 「）：」. ws-up:639 points back here.
const boardEchoPrefix = "📝 进度已记在任务板"

// taskPostWords: the words of a task post line for the progress line: "" for a bridge notice, the
// ws-up stock phrase cut off the front.
func taskPostWords(line string) string {
	line = strings.TrimSpace(line)
	if taskPostBridgeLine(line) {
		return ""
	}
	if strings.HasPrefix(line, boardEchoPrefix) {
		if _, rest, ok := strings.Cut(line, "）："); ok {
			return strings.TrimSpace(rest)
		}
	}
	return line
}

type sessionWords struct {
	Text string
	At   time.Time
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
	if err := newHandoffWatch(e).sendProgress(p, h, msg); err != nil {
		slog.Warn("turn resume: owner chat notice failed", "board", h.Board, "workspace", key, "error", err)
		return
	}
	slog.Info("turn resume: owner chat told of the restart", "board", h.Board, "workspace", key)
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
