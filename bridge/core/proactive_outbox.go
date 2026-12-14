package core

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

// proactive_outbox.go: one door for the messages a role sends on its own — scheduled prompt
// jobs, and what those turns send with `bothouse send` (11-21 #1857, user: 「你都搞一下」 on
// "主动发消息没有统一控量" and Linger's "提醒没人理就自动少发").
//
//   - 12-04 #2313 (user: 「做一下试试」 on the Muse-style plan — 跑完再判断、一条只说一件事、用一句话
//     调档): a frequent job runs first and is judged at the door when it posts, not before it runs.
//     Its prompt carries the rule (see proactiveJudgeRule): say something only for one of four
//     reasons, one thing per message headed 【事｜理由】, otherwise NO_REPLY. Jobs are no longer
//     merged into one run, since one message carries one thing.
//
//   - Each chat has a level the user sets with one sentence (the role runs `bothouse proactive
//     level`): 关 / 少 / 正常 / 多. Only the user changes it; nothing drifts on its own.
//
//   - Frequent jobs (due at least once an hour) share a per-chat
//     budget. A message from such a run with no budget left is held at the door (the final reply
//     and `bothouse send` alike). Daily reports are not frequent and are never held back.
//
//   - Each frequent job remembers whether its last message got an answer (a message or a
//     reaction by a person in that chat before the job's next run, at most 30 minutes). After a few unanswered
//     messages in a row the job's gap doubles (it skips 1, then 3, then 7 runs), and after that
//     it pauses until someone answers. Any answer in the chat resets it.
//
//   - With min gap on ([proactive] min_gap, default on), a chat that already got a proactive message
//     that is still unanswered gets no second one for two hours — the 11-20 rhythm 「他没回也没关系，
//     过一阵再找他」, kept here instead of in each role's own script.
//
// The existing OutgoingRateLimiter is a per-platform, per-second guard against API bans that also
// slows replies to the user, so it is left as it is; its token bucket is reused here per chat.
// Messages the user sends, and replies to them, never pass through here.
type proactiveOutbox struct {
	mu  sync.Mutex
	now func() time.Time

	running map[string][]string           // session key of a running proactive turn -> job ids
	held    map[string]bool               // session key of a running proactive turn whose final reply was held at the door
	caps    map[string]*tokenBucket       // chat -> budget for frequent jobs
	jobs    map[string]*proactiveJobState // job id -> answer tracking
	freq    map[string]bool               // job id -> frequent (set at admission)
	// minGap: while on, one frequent proactive message per chat every proactiveMinGap until answered.
	minGap  bool
	waiting map[string]time.Time // chat -> last frequent proactive message still unanswered

	levels     map[string]string // chat -> level the user set (proactiveLevel*); absent = 正常
	levelsPath string            // where levels persist; "" = the bridge data dir, set on first use
	levelsRead bool
}

type proactiveJobState struct {
	lastRun  time.Time
	window   time.Duration // an answer counts within this long: until the job's next run, at most proactiveIgnoreWindow
	chat     string
	sentAt   time.Time // last message still waiting for an answer; zero when none
	ignored  int       // unanswered messages in a row
	skipLeft int       // runs still to skip
	paused   bool
}

// The handoff (#1857) leaves the answer window and the count to the workspace: 「「没理」的判定窗口和
// N 次的具体值由工作区定」. Budget, from the live cron list (11-21): the busiest proactive chat is 后宅
// with five roles' hourly 想想瑞凤 (:00 :12 :24 :36 :48); 盯进度每20分钟报 is 3 an hour. 6 an hour
// leaves those untouched.
const (
	proactiveAnswerSlack  = 5 * time.Second  // 实测: cron fires on the minute; an answer just before the next run still counts
	proactiveCapPerHour   = 6                // 来源 above: just over the busiest live chat (5 an hour)
	proactiveCapBurst     = 3                // 来源 above: 盯进度每20分钟报's hour at once
	proactiveIgnoreWindow = 30 * time.Minute // 来源: handoff, the workspace sets the window
	proactiveIgnoreLimit  = 3                // 来源: handoff, the workspace sets N
	proactivePauseAfter   = 6                // 来源: handoff 「间隔翻倍或暂停」, pause once the gap has doubled three times (N + 3)
	proactiveFrequentGap  = time.Hour        // 来源: handoff example 想想瑞凤 is hourly; daily reports must not be held back
	// proactiveMinGap: 用户 11-20 「他没回也没关系，过一阵再找他」, the rhythm jingyu's say kept in
	// its own script until #1866; now a switch here ([proactive] min_gap, default on).
	proactiveMinGap = 2 * time.Hour
)

// sharedProactiveOutbox: every role in this bridge shares one door, so the budget of a chat several
// roles post in (后宅: five roles' 想想瑞凤 each hour) counts all of them.
var sharedProactiveOutbox = newProactiveOutbox()

func newProactiveOutbox() *proactiveOutbox {
	return &proactiveOutbox{
		now:     time.Now,
		running: map[string][]string{},
		held:    map[string]bool{},
		caps:    map[string]*tokenBucket{},
		jobs:    map[string]*proactiveJobState{},
		freq:    map[string]bool{},
		waiting: map[string]time.Time{},
		levels:  map[string]string{},
	}
}

// proactiveChat names the chat a session key belongs to: platform plus channel, so a per-user
// session of a channel and the channel itself count as one place to answer in.
func proactiveChat(sessionKey string) string {
	platform := sessionKey
	if i := strings.Index(sessionKey, ":"); i > 0 {
		platform = sessionKey[:i]
	}
	ch := extractChannelID(sessionKey)
	if ch == "" {
		return sessionKey
	}
	return platform + ":" + ch
}

// cronJobGap: how often the job runs — its shortest gap in the next few runs by schedule, or the
// time since its last run when that is shorter (jobs another job triggers, such as the outing
// ticks, never fire on their own). Zero when neither is known.
func cronJobGap(expr string, now, lastRun time.Time) time.Duration {
	var gap time.Duration
	if !lastRun.IsZero() && now.After(lastRun) {
		gap = now.Sub(lastRun)
	}
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return gap
	}
	t := sched.Next(now)
	for i := 0; i < 6; i++ { // a few gaps ahead: an hourly 9-23 job is hourly at 23:00 too
		n := sched.Next(t)
		if n.IsZero() {
			break
		}
		if d := n.Sub(t); gap == 0 || d < gap {
			gap = d
		}
		t = n
	}
	return gap
}

func (o *proactiveOutbox) state(jobID string) *proactiveJobState {
	st := o.jobs[jobID]
	if st == nil {
		st = &proactiveJobState{}
		o.jobs[jobID] = st
	}
	return st
}

func (o *proactiveOutbox) bucket(chat string) *tokenBucket {
	now := o.now()
	b := o.caps[chat]
	if b == nil {
		b = &tokenBucket{tokens: proactiveCapBurst, maxTokens: proactiveCapBurst,
			refillRate: proactiveCapPerHour / 3600.0, lastRefill: now}
		o.caps[chat] = b
	}
	if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
		b.tokens += elapsed * b.refillRate
		if b.tokens > b.maxTokens {
			b.tokens = b.maxTokens
		}
		b.lastRefill = now
	}
	return b
}

// settle counts the job's last message as unanswered once the answer window has passed, and sets
// the backoff. Called with o.mu held.
func (o *proactiveOutbox) settle(jobID string, st *proactiveJobState) {
	window := st.window
	if window <= 0 || window > proactiveIgnoreWindow {
		window = proactiveIgnoreWindow
	}
	if st.sentAt.IsZero() || o.now().Sub(st.sentAt) < window {
		return
	}
	st.sentAt = time.Time{}
	st.ignored++
	if st.ignored < proactiveIgnoreLimit {
		return
	}
	if st.ignored >= proactivePauseAfter {
		st.paused = true
		slog.Info("proactive: no answer, paused until someone answers", "job", jobID, "chat", st.chat, "unanswered", st.ignored)
		return
	}
	st.skipLeft = 1<<(st.ignored-proactiveIgnoreLimit+1) - 1 // 1, 3, 7: the gap doubles each time
	slog.Info("proactive: no answer, gap doubled", "job", jobID, "chat", st.chat, "unanswered", st.ignored, "skip_runs", st.skipLeft)
}

// admit decides whether a scheduled run may start. Infrequent jobs (daily reports) always run.
func (o *proactiveOutbox) admit(job *CronJob, chat string) (bool, string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	st := o.state(job.ID)
	now := o.now()
	gap := cronJobGap(job.CronExpr, now, st.lastRun)
	frequent := gap > 0 && gap <= proactiveFrequentGap
	o.freq[job.ID] = frequent
	st.lastRun = now
	// the next run is the next chance to say it again: not answered by then counts as no answer
	// (a little slack, so a run on the minute still sees an answer from just before it)
	st.window = gap - proactiveAnswerSlack
	if st.chat == "" {
		st.chat = chat
	}
	if !frequent {
		return true, ""
	}
	o.settle(job.ID, st)
	if o.levelLocked(chat) == proactiveLevelOff {
		return false, "level 关: the user turned proactive messages off in this chat"
	}
	if st.paused {
		return false, fmt.Sprintf("paused: %d messages in a row got no answer", st.ignored)
	}
	if st.skipLeft > 0 {
		st.skipLeft--
		return false, fmt.Sprintf("backoff: %d messages in a row got no answer, %d more runs to skip", st.ignored, st.skipLeft)
	}
	// #2313: min gap and the budget no longer stop a run here — the run goes ahead and its
	// message is judged at the door (checkSend), so a watched thing that really changed is seen.
	return true, ""
}

// judgePrompt adds the #2313 rule to a frequent job's prompt; other jobs run as they are.
func (o *proactiveOutbox) judgePrompt(job *CronJob, chat string) *CronJob {
	o.mu.Lock()
	frequent := o.freq[job.ID]
	level := o.levelLocked(chat)
	o.mu.Unlock()
	if !frequent {
		return job
	}
	j := *job
	j.Prompt = strings.TrimRight(job.Prompt, "\n") + "\n\n" + proactiveJudgeRule(boardJobDesc(job.Description, job.Prompt, job.Exec), level)
	return &j
}

// proactiveJudgeRule: Muse's three reasons to speak up (调研 muse-grokbot-proactive-1203: 盯的事变了、
// 要你批准、有新点子) plus the fault the user wants to hear about, from Mythos's plan (1204 §2).
func proactiveJudgeRule(thing, level string) string {
	thing = strings.TrimSpace(thing)
	if thing == "" {
		thing = "这件事"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "【主动消息：跑完再判】这一轮是定时盯着的「%s」。先把活干完，再判断要不要打扰用户。\n", thing)
	sb.WriteString("只有下面四种理由才发：变了（盯的事和上次说的比有新变化）、要你定（要用户拍板或批准）、出事（出了问题，你自己处理不了）、提议（一个值得提的新点子，只提议不自己建）。\n")
	sb.WriteString("没有新东西、和上次说过的一样、或只是「一切正常」，整条回复只写 NO_REPLY。\n")
	fmt.Fprintf(&sb, "要发的话一条只说这一件事，第一行写【%s｜理由】（理由取上面四个词之一），下面写清要用户做什么、不回会怎样；别的事不要捎带。\n", thing)
	fmt.Fprintf(&sb, "这个聊天当前档位：%s。", level)
	switch level {
	case proactiveLevelLow:
		sb.WriteString("少档只放「要你定」和「出事」，别的理由发了也会被拦下。")
	case proactiveLevelMore:
		sb.WriteString("多档：有变化就可以说。")
	}
	return sb.String()
}

// startRun marks sessionKeys as running a proactive turn for ids, so a `bothouse send` from it
// passes through the door; the returned func ends it.
func (o *proactiveOutbox) startRun(ids []string, sessionKeys ...string) func() {
	o.mu.Lock()
	for _, k := range sessionKeys {
		if k != "" {
			o.running[k] = ids
			delete(o.held, k)
		}
	}
	o.mu.Unlock()
	return func() {
		o.mu.Lock()
		for _, k := range sessionKeys {
			delete(o.running, k)
		}
		o.mu.Unlock()
	}
}

func (o *proactiveOutbox) anyFrequent(ids []string) bool {
	for _, id := range ids {
		if o.freq[id] {
			return true
		}
	}
	return false
}

// checkSend: a message from a running frequent proactive turn — its final reply or a `bothouse
// send` — is judged here after the run (#2313): the chat's level, then min gap and the budget.
// Returns why it is refused, or "".
func (o *proactiveOutbox) checkSend(fromSession, target, text string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	ids := o.running[fromSession]
	if len(ids) == 0 || !o.anyFrequent(ids) {
		return ""
	}
	chat := proactiveChat(target)
	switch level := o.levelLocked(chat); level {
	case proactiveLevelOff:
		return "这个聊天的主动消息已被用户调成「关」，这条没发。"
	case proactiveLevelLow:
		if r := proactiveReason(text); r != "要你定" && r != "出事" {
			return "这个聊天是「少」档：只发「要你定」和「出事」，这条没发（第一行要写【事｜理由】）。"
		}
		return "" // 少档放行的就是要紧的，不再按间隔和上限拦
	case proactiveLevelMore:
		if o.bucket(chat).tokens < 1 {
			return fmt.Sprintf("主动消息已到上限：这个聊天里定时任务连着最多发 %d 条、一小时最多 %d 条，这条没发。", proactiveCapBurst, proactiveCapPerHour)
		}
		return ""
	}
	if o.minGap {
		if sent, ok := o.waiting[chat]; ok && o.now().Sub(sent) < proactiveMinGap {
			return "他没回，这个聊天两小时内已经主动发过一条了，这条先不发（过一阵再找他）。"
		}
	}
	if o.bucket(chat).tokens < 1 {
		return fmt.Sprintf("主动消息已到上限：这个聊天里定时任务连着最多发 %d 条、一小时最多 %d 条，这条没发。", proactiveCapBurst, proactiveCapPerHour)
	}
	return ""
}

// holdReply: the final reply of a running proactive turn in sessionKey is judged at the door. A
// held reply is remembered so the run does not count as delivered.
func (o *proactiveOutbox) holdReply(sessionKey, text string) string {
	why := o.checkSend(sessionKey, sessionKey, text)
	if why != "" {
		o.mu.Lock()
		o.held[sessionKey] = true
		o.mu.Unlock()
	}
	return why
}

// proactiveReason reads the reason from a 【事｜理由】 first line, or "".
func proactiveReason(text string) string {
	line := strings.TrimSpace(text)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if !strings.HasPrefix(line, "【") {
		return ""
	}
	end := strings.Index(line, "】")
	if end < 0 {
		return ""
	}
	head := line[len("【"):end]
	sep := strings.LastIndexAny(head, "｜|")
	if sep < 0 {
		return ""
	}
	return strings.TrimSpace(strings.TrimLeft(head[sep:], "｜|"))
}

// delivered records that the run of ids posted a message in chat: it takes budget and starts
// waiting for an answer (frequent jobs only).
func (o *proactiveOutbox) delivered(ids []string, chat string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.anyFrequent(ids) {
		return
	}
	if b := o.bucket(chat); b.tokens >= 1 {
		b.tokens--
	}
	o.waiting[chat] = o.now()
	for _, id := range ids {
		if !o.freq[id] {
			continue
		}
		st := o.state(id)
		o.settle(id, st) // an older unanswered message still counts before this one replaces it
		st.chat, st.sentAt = chat, o.now()
	}
}

// deliveredFrom: a `bothouse send` from a running proactive turn went out to target.
func (o *proactiveOutbox) deliveredFrom(fromSession, target string) {
	o.mu.Lock()
	ids := o.running[fromSession]
	o.mu.Unlock()
	if len(ids) > 0 {
		o.delivered(ids, proactiveChat(target))
	}
}

// answered: a person wrote or reacted in chat. Every job waiting on that chat starts over.
func (o *proactiveOutbox) answered(chat string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var reset []string
	for id, st := range o.jobs {
		if st.chat != chat {
			continue
		}
		if st.ignored > 0 || st.paused || st.skipLeft > 0 {
			reset = append(reset, id)
		}
		st.sentAt, st.ignored, st.skipLeft, st.paused = time.Time{}, 0, 0, false
	}
	delete(o.waiting, chat)
	if len(reset) > 0 {
		sort.Strings(reset)
		slog.Info("proactive: answered, back to normal", "chat", chat, "jobs", strings.Join(reset, ","))
	}
}

// turnEndSnapshot is a session's history length and last entry when a turn ended.
type turnEndSnapshot struct {
	histLen int
	last    []HistoryEntry
}

func snapshotTurnEnd(s *Session) *turnEndSnapshot {
	if s == nil {
		return nil
	}
	return &turnEndSnapshot{histLen: s.HistoryLen(), last: s.GetHistory(1)}
}

// turnEndOf is msg's turn-end snapshot, or the live session when the turn
// never reached its end (refused before it began).
func turnEndOf(msg *Message, s *Session) *turnEndSnapshot {
	if msg != nil && msg.turnEnd != nil {
		return msg.turnEnd
	}
	return snapshotTurnEnd(s)
}

// turnAnswered: the turn added a user and an assistant entry (empty-response check).
func turnAnswered(end *turnEndSnapshot, prevLen int) bool {
	return end != nil && end.histLen >= prevLen+2
}

// turnDelivered: the turn added an assistant entry that is not a bare NO_REPLY.
func turnDelivered(end *turnEndSnapshot, prevLen int) bool {
	if !turnAnswered(end, prevLen) {
		return false
	}
	h := end.last
	if len(h) == 0 || h[len(h)-1].Role != "assistant" {
		return false
	}
	text := strings.TrimSpace(h[len(h)-1].Content)
	if text == "" || isSilentReply(text) {
		return false
	}
	return strings.TrimSpace(stripSilentReply(text)) != ""
}

func (e *Engine) startProactiveRun(ids []string, sessionKeys ...string) func() {
	if e.proactive == nil || len(ids) == 0 { // ids is empty unless the run was admitted while the outbox was on
		return func() {}
	}
	return e.proactive.startRun(ids, sessionKeys...)
}

func (e *Engine) proactiveDelivered(ids []string, sessionKey string) {
	if e.proactive == nil || len(ids) == 0 {
		return
	}
	e.proactive.mu.Lock()
	held := e.proactive.held[sessionKey]
	delete(e.proactive.held, sessionKey)
	e.proactive.mu.Unlock()
	if held {
		return // the reply was held at the door (#2313); nothing went out
	}
	e.proactive.delivered(ids, proactiveChat(sessionKey))
}

// SetProactiveOutbox turns the outbox on or off ([proactive] enabled, #1860, user 「这个默认关一下」)
// and sets its two-hour min gap ([proactive] min_gap, #1866).
// Off (the default) means every scheduled job, `bothouse send`, message and reaction goes straight
// through as before #1857. Applied at startup and on every config reload.
func (e *Engine) SetProactiveOutbox(on, minGap bool) {
	e.proactiveOn.Store(on)
	if e.proactive != nil {
		e.proactive.mu.Lock()
		e.proactive.minGap = minGap
		e.proactive.mu.Unlock()
	}
}

// outbox returns the proactive outbox, or nil when it is off.
func (e *Engine) outbox() *proactiveOutbox {
	if !e.proactiveOn.Load() {
		return nil
	}
	return e.proactive
}

// #2524 (修法第 1 条): the bridge's own timed posts to a chat — the workspace progress line and its
// restart notice — go through this door too, not straight to the chat. On 12-07 the progress line
// went out while the chat's level was 关 (it never asked the outbox), and stopping it took a code
// change and a deploy, 41 minutes after the user said 「其他进展报告都暂停，纯浪费」.
//
// SetProactiveProgress turns the workspace progress posts on or off ([proactive] progress, shown in
// `bothouse features list`; default off, user 12-07 19:22 「修好再开」). Applied at startup and on
// every config reload, so a change takes effect without a restart.
func (e *Engine) SetProactiveProgress(on bool) { e.progressOn.Store(on) }

// holdProgress judges a bridge-timed post to chat: the switch, the chat's level (it applies even
// while [proactive] enabled is off — the level is what the user said for this chat), and while
// control is on the chat's budget. Returns why it is held, or "" and takes one budget token.
func (e *Engine) holdProgress(chat string) string {
	if !e.progressOn.Load() {
		return "进度播报开关关着（proactive.progress）"
	}
	if o := e.proactive; o != nil {
		o.mu.Lock()
		level := o.levelLocked(proactiveChat(chat))
		o.mu.Unlock()
		switch level {
		case proactiveLevelOff:
			return "这个聊天的主动消息档位是「关」"
		case proactiveLevelLow:
			return "这个聊天是「少」档，进度播报不算「要你定」「出事」"
		}
	}
	if o := e.outbox(); o != nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		b := o.bucket(proactiveChat(chat))
		if b.tokens < 1 {
			return fmt.Sprintf("这个聊天的主动消息已到上限（一小时最多 %d 条）", proactiveCapPerHour)
		}
		b.tokens--
	}
	return ""
}
