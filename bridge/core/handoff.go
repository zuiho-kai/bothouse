package core

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// ---- maomao fork: hand a fresh context over from the one it replaces ----
//
// A long session whose prompt cache has expired costs a full cache write to
// resume (150k+ tokens after a two-hour break). Starting fresh is cheap, but
// loses the thread. The handoff fills that gap from the old transcript alone:
// the agent's own last compaction summary plus the dialogue after it. No model
// is called, so the handoff costs nothing to make and adds no paraphrase.

// SessionHandoff is what an agent's transcript says about one of its sessions.
type SessionHandoff struct {
	Path           string         // transcript file, for the agent to read further
	LastActivity   time.Time      // last model reply: the prompt cache ages from here
	ContextTokens  int            // prompt size of that reply
	CompactSummary string         // newest compaction summary ("" when never compacted)
	CompactedAt    time.Time      // when that summary was written
	Tail           []HistoryEntry // user/assistant text after that summary, oldest first
	ImageBytes     int            // base64 bytes of the images still in the context (re-sent every request)
	// AutoCompactTokens is the prompt size at which the CLI last compacted this session on its
	// own (0 when it never did): where its window really ends when the bridge does not know it.
	AutoCompactTokens int
}

// SessionHandoffReader is implemented by agents whose transcripts can be read.
type SessionHandoffReader interface {
	ReadSessionHandoff(sessionID string) (*SessionHandoff, error)
}

const (
	// Handoff budget (user 2026-10-28「那大的东西其实没有什么信息量可言」): the new context keeps the
	// user's words and where the work stopped; automation, quotes and long reports are cut at the
	// source (slimHandoffEntry), and the whole block stays short.
	// 2026-12-08 (user 「都搞」): the full handoff is no longer injected (the index form is,
	// formatHandoffIndex) but fetched on demand with `ctx`, so its summary and dialogue are doubled:
	// summary was 2000, dialogue was handoffTailRunes (1500). handoffTailRunes still caps the task,
	// timer and returned-work lists, which the index form carries, so it stays 1500.
	handoffSummaryRunes  = 4000 // was 2000 (user 2026-10-28)
	handoffDialogueRunes = 3000 // was handoffTailRunes = 1500 (user 2026-10-28)
	handoffTailRunes     = 1500
	handoffEntryRunes    = 400
	handoffReplyRunes    = 300 // one reply of the old context: its first lines (the conclusion)
)

// SetColdCacheFresh configures starting a fresh session (with a handoff)
// instead of resuming one whose prompt cache has expired.
func (e *Engine) SetColdCacheFresh(enabled bool, idle time.Duration, minTokens, maxTokens int) {
	e.coldFreshEnabled = enabled
	e.coldFreshIdle = idle
	e.coldFreshMinTokens = minTokens
	e.coldFreshMaxTokens = maxTokens
}

// freshOnColdCache clears the session's agent ID when resuming it would only
// re-read a big, uncached context, and records it as the handoff source.
// Returns the notice for the channel ("" when the session is resumed as usual).
func (e *Engine) freshOnColdCache(agent Agent, session *Session) string {
	if !e.coldFreshEnabled {
		return ""
	}
	id := session.GetAgentSessionID()
	h, idle := e.coldCacheHandoff(agent, id)
	if h == nil {
		return ""
	}
	reason := fmt.Sprintf("空闲 %s、上下文约 %s token，缓存已过期", formatIdle(idle), formatWan(h.ContextTokens))
	slog.Info("cold cache: starting fresh with handoff", "old_agent_session", id, "idle", idle, "context_tokens", h.ContextTokens)
	session.SetAgentSessionID("", agent.Name())
	session.startNewConversation() // the user was away: what comes next opens a conversation
	session.SetHandoffFrom(id, reason)
	return "♻️ " + reason + "：开新会话，带上最近的对话原文和任务状态"
}

// coldCacheHandoff returns agent session id's handoff and idle time when freshOnColdCache would replace it now,
// nil otherwise.
func (e *Engine) coldCacheHandoff(agent Agent, id string) (*SessionHandoff, time.Duration) {
	r, ok := agent.(SessionHandoffReader)
	if id == "" || !ok {
		return nil, 0
	}
	h, err := r.ReadSessionHandoff(id)
	if err != nil || h.LastActivity.IsZero() {
		return nil, 0
	}
	idle := time.Since(h.LastActivity)
	if idle < e.coldFreshIdle || h.ContextTokens < e.coldFreshMinTokens {
		return nil, 0
	}
	return h, idle
}

// freshOnContextSize clears the session's agent ID once its last reply's
// context has reached cold_cache_fresh.max_context_tokens (default 300000),
// and records it as the handoff source.
// Unlike freshOnColdCache it ignores idle time, so a busy session gets
// replaced too. Returns the notice for the channel ("" when nothing changes).
//
// Like freshOnImageBloat it only clears the agent ID: the Session, its history
// and the channel's workspaces stay (not /new, whose startFreshSession releases
// the workspaces and clears the history). chat is the channel ("platform:id");
// it is skipped for:
//   - a workspace channel: a long job there would keep only a text tail and
//     lose its tool state mid-task;
//   - a project with auto_compress on: that already shrinks the same context at
//     its own max_tokens, and both on the same turn would compress and then
//     drop the result (auto_compress wins).
//
// Called from getOrCreateInteractiveStateWith only, i.e. before a new message
// starts a turn: the running turn is never cut, and messages queued behind it
// run in the same context (the event loop drains them without coming back
// here); the check happens on the first new message after the queue is empty.
func (e *Engine) freshOnContextSize(agent Agent, session *Session, chat string) string {
	id := session.GetAgentSessionID()
	h, limit := e.contextSize(agent, session, chat)
	if h == nil || h.ContextTokens < limit {
		if h != nil && h.ContextTokens >= limit*handoffNoteWarnPct/100 {
			session.setNoteDue(id) // close to the limit: the next turn asks for a handoff note (handoff_note.go)
		}
		return ""
	}
	reason := fmt.Sprintf("上下文约 %s token", formatWan(h.ContextTokens))
	slog.Info("context size: starting fresh with handoff", "old_agent_session", id, "context_tokens", h.ContextTokens)
	session.SetAgentSessionID("", agent.Name())
	session.SetHandoffFrom(id, reason)
	return "♻️ " + reason + "：开新会话，带上最近的对话原文和任务状态"
}

// overLimit returns h when freshOnContextSize would replace its context now (contextSize's limit
// reached), nil otherwise: overLimit(e.contextSize(agent, session, chat)).
func overLimit(h *SessionHandoff, limit int) *SessionHandoff {
	if h == nil || h.ContextTokens < limit {
		return nil
	}
	return h
}

// contextSize returns the session's handoff and the prompt size at which freshOnContextSize replaces it;
// nil when that check does not apply to this session.
func (e *Engine) contextSize(agent Agent, session *Session, chat string) (*SessionHandoff, int) {
	if !e.coldFreshEnabled || e.coldFreshMaxTokens <= 0 {
		return nil, 0
	}
	if e.autoCompressEnabled && e.autoCompressMaxTokens > 0 {
		return nil, 0
	}
	if chat != "" && e.isTeamWorkspaceChat(chat) {
		return nil, 0
	}
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return nil, 0
	}
	e.restoreContextWindow(session, id)
	h, err := e.contextHandoff(agent, session, id)
	if err != nil || h == nil {
		return nil, 0
	}
	return h, e.contextFreshLimit(id, h)
}

// contextHandoff keeps provider transcripts authoritative where available. An
// agent with a runtime window snapshot but no transcript can use the dialogue
// already retained by the bridge; tool state/compaction summaries are unavailable.
func (e *Engine) contextHandoff(agent Agent, session *Session, id string) (*SessionHandoff, error) {
	if r, ok := agent.(SessionHandoffReader); ok {
		return r.ReadSessionHandoff(id)
	}
	r, ok := agent.(SessionContextUsageReader)
	if !ok {
		return nil, nil
	}
	usage := r.ReadContextUsage(id)
	if usage == nil || usage.ContextWindow <= 0 {
		return nil, nil
	}
	e.ctxWindows.Store(id, usage.ContextWindow)
	return &SessionHandoff{ContextTokens: usage.UsedTokens, Tail: session.GetHistory(0)}, nil
}

// ContextWindowReporter is implemented by live agent sessions that know the context window
// their CLI really uses (claudecode: modelUsage.contextWindow of the last result event).
// 0 means not reported yet; a guess from the model name does not count.
type ContextWindowReporter interface {
	ReportedContextWindow() int
}

// noteContextWindow remembers the window a live session reported, keyed by its agent session
// ID, for checks made after that process has exited.
func (e *Engine) noteContextWindow(id string, live AgentSession) {
	r, ok := live.(ContextWindowReporter)
	if id == "" || !ok {
		return
	}
	if w := r.ReportedContextWindow(); w > 0 {
		e.ctxWindows.Store(id, w)
	}
}

// keepContextWindow saves the window known for agent session id with the session, for after a restart.
func (e *Engine) keepContextWindow(session *Session, sessions *SessionManager, id string) {
	v, ok := e.ctxWindows.Load(id)
	if !ok {
		return
	}
	session.mu.Lock()
	changed := session.ContextWindow != v.(int) || session.ContextWindowOf != id
	session.ContextWindow, session.ContextWindowOf = v.(int), id
	session.mu.Unlock()
	if changed {
		sessions.Save()
	}
}

// restoreContextWindow brings back the window saved before a restart.
func (e *Engine) restoreContextWindow(session *Session, id string) {
	session.mu.Lock()
	w, of := session.ContextWindow, session.ContextWindowOf
	session.mu.Unlock()
	if w > 0 && of == id {
		e.ctxWindows.LoadOrStore(id, w)
	}
}

// defaultFreshWindow is the window assumed when the CLI has reported none and has never
// compacted on its own: 200k, the smallest window the bridge's CLIs run with.
const defaultFreshWindow = 200000

// contextFreshLimit is the prompt size at which freshOnContextSize starts a new context:
// max_context_tokens (default 300000), capped at 70% of the window the CLI reported. The
// bridge keeps the CLIs' own auto compaction away from the main session where it can
// (Claude Code: window set to the model's whole window, see claudecode.compactionEnv;
// DSH compaction-basic auto: false); Codex cannot turn it off and compacts at 90% of
// its window. Either way the fresh context must come before the window is full. No window reported: 85% of the prompt size at which the CLI last
// compacted this session on its own (older CLI / bridge versions still did), else 70%
// of a 200k window. Large windows (1M) keep the configured limit.
func (e *Engine) contextFreshLimit(id string, h *SessionHandoff) int {
	limit := e.coldFreshMaxTokens
	if v, ok := e.ctxWindows.Load(id); ok {
		if c := v.(int) * 7 / 10; c < limit {
			limit = c
		}
		return limit
	}
	c := defaultFreshWindow * 7 / 10
	if h != nil && h.AutoCompactTokens > 0 {
		c = h.AutoCompactTokens * 85 / 100
	}
	if c < limit {
		limit = c
	}
	return limit
}

// SetImageFresh configures starting a fresh session (with a handoff) once the
// images in a session's context add up to maxBytes of base64.
func (e *Engine) SetImageFresh(enabled bool, maxBytes int) {
	e.imageFreshEnabled = enabled
	e.imageFreshMaxBytes = maxBytes
}

// freshOnImageBloat clears the session's agent ID when the images in its
// context have grown past the limit: the provider re-reads all of them on
// every step, so each step gets slow. Records the old session as the handoff
// source. Returns the notice for the channel ("" when nothing changes).
func (e *Engine) freshOnImageBloat(agent Agent, session *Session) string {
	id, imageBytes := e.imageBloat(agent, session)
	if id == "" {
		return ""
	}
	reason := fmt.Sprintf("上下文里的图片累计约 %.1f MB，每一步都要重发", float64(imageBytes)/1e6)
	slog.Info("image bloat: starting fresh with handoff", "old_agent_session", id, "image_bytes", imageBytes)
	session.SetAgentSessionID("", agent.Name())
	session.SetHandoffFrom(id, reason)
	return "♻️ " + reason + "：开新会话，带上最近的对话原文和任务状态（不带图）"
}

// freshOnImageBloatMidTurn is freshOnImageBloat for a running turn, checked
// after each tool result (maomao fork): one turn that keeps viewing images can
// pass the provider's prompt limit before the next turn's check runs (jingyu,
// 2026-10-19: "prompt is too long: 1309618 tokens > 1048576 maximum"). Same
// limit, same count. Clears the agent ID and records the handoff source; the
// caller interrupts the turn and does not re-run it. Returns the notice for the
// channel ("" when nothing changes).
func (e *Engine) freshOnImageBloatMidTurn(agent Agent, session *Session) string {
	id, imageBytes := e.imageBloat(agent, session)
	if id == "" {
		return ""
	}
	mb := float64(imageBytes) / 1e6
	slog.Info("image bloat mid-turn: interrupting, starting fresh with handoff", "old_agent_session", id, "image_bytes", imageBytes)
	session.SetAgentSessionID("", agent.Name())
	session.SetHandoffFrom(id, fmt.Sprintf("这一轮图片累计约 %.1f MB，超过上限，已打断", mb))
	return fmt.Sprintf("♻️ 这一轮图片累计约 %.1f MB，超过上限，已打断并换新会话（不带图）。接着说就行", mb)
}

// imageBloat returns the session's agent ID and the base64 bytes of the images
// in its context when they have reached the image_fresh limit ("" otherwise).
func (e *Engine) imageBloat(agent Agent, session *Session) (string, int) {
	if !e.imageFreshEnabled || e.imageFreshMaxBytes <= 0 {
		return "", 0
	}
	id := session.GetAgentSessionID()
	r, ok := agent.(SessionHandoffReader)
	if id == "" || id == ContinueSession || !ok {
		return "", 0
	}
	h, err := r.ReadSessionHandoff(id)
	if err != nil || h.ImageBytes < e.imageFreshMaxBytes {
		return "", 0
	}
	return id, h.ImageBytes
}

// isTooManyImagesError matches raw or scrubbed upstream rejections where
// accumulated history or attachments exceed the per-request image count limit.
func isTooManyImagesError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "too many images") ||
		strings.Contains(msg, "请求图片数量超出模型单次上限")
}

// isPromptTooLongError matches confirmed context-overflow, payload-overflow, or
// image-limit turn failures (raw or scrubbed). General invalid-request messages
// are excluded so non-overflow parameter/schema errors stay on the normal error path.
func isPromptTooLongError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "prompt is too long") ||
		strings.Contains(msg, "上下文超出模型容量") ||
		strings.Contains(msg, "请求体超出模型容量上限") ||
		isTooManyImagesError(msg)
}

// freshOnPromptTooLong clears the session's agent ID after the provider refused
// its prompt as too long (or rejected accumulated images/payload), and records
// the old session as the handoff source. Returns the notice for the channel
// ("" when there is no session to replace).
func (e *Engine) freshOnPromptTooLong(agent Agent, session *Session, errMsg ...string) string {
	id := session.GetAgentSessionID()
	if id == "" || id == ContinueSession {
		return ""
	}
	rawErr := ""
	if len(errMsg) > 0 {
		rawErr = errMsg[0]
	}
	tooManyImages := isTooManyImagesError(rawErr)
	payloadTooLarge := !tooManyImages && strings.Contains(rawErr, "请求体超出模型容量上限")
	reason := "上下文超过模型上限（prompt is too long）"
	if tooManyImages {
		reason = "上下文里的图片数量超过模型上限"
	} else if payloadTooLarge {
		reason = "上下文或请求体积超过模型上限"
	}
	if tooManyImages || payloadTooLarge {
		session.SkipFreshContextImages()
	}
	slog.Info("prompt too long: starting fresh with handoff",
		"old_agent_session", id, "too_many_images", tooManyImages)
	session.SetAgentSessionID("", agent.Name())
	if _, ok := agent.(SessionHandoffReader); !ok {
		return "♻️ " + reason + "：开新会话重跑这条，之前的上下文靠频道记录补回"
	}
	session.SetHandoffFrom(id, reason)
	return "♻️ " + reason + "：开新会话，带上最近的对话原文和任务状态（不带图），重跑这条"
}

// retryFreshOnPromptTooLong handles a turn that failed with errMsg because the
// prompt was too long: it starts a fresh session with a handoff and runs msg
// again on it, once. The queue waiting behind the turn moves to the new
// session. Must be called with the session locked; returns true when the
// re-run took over the lock (the caller must not unlock or drain). A re-run
// that fails again, or a session that cannot be replaced, gets the usual error.
func (e *Engine) retryFreshOnPromptTooLong(p Platform, msg Message, errMsg string, old *interactiveState, session *Session, sessions *SessionManager, agent Agent, interactiveKey, workspaceDir, ccSessionKey string) bool {
	notice := ""
	if !msg.freshRetried {
		notice = e.freshOnPromptTooLong(agent, session, errMsg)
	}
	if notice == "" {
		text := fmt.Sprintf(e.i18n.T(MsgError), errMsg)
		if !e.errorKeptOutOfChat(p, msg.ReplyCtx, text) {
			e.send(p, msg.ReplyCtx, text)
		}
		return false
	}
	sessions.Save()
	e.sendSystemNotice(p, msg.ReplyCtx, notice)
	return e.rerunOnFreshSession(p, msg, old, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey)
}

// rerunOnFreshSession runs msg again, once, after the session's agent session
// ID was cleared: the old agent process is recycled and the queue waiting
// behind the failed turn moves to the new state. Must be called with the
// session locked; it always takes over the lock (returns true).
func (e *Engine) rerunOnFreshSession(p Platform, msg Message, old *interactiveState, session *Session, sessions *SessionManager, agent Agent, interactiveKey, workspaceDir, ccSessionKey string) bool {
	var agentOverride Agent
	if agent != e.agent {
		agentOverride = agent
	}
	if testHookBeforePromptTooLongRecycle != nil {
		testHookBeforePromptTooLongRecycle()
	}
	// The cleared agent session ID makes this recycle the old agent process.
	state := e.getOrCreateInteractiveStateWith(interactiveKey, p, msg.ReplyCtx, session, sessions, agentOverride, ccSessionKey)
	if state != old {
		// The old state is out of the map now, so nothing more can queue into it
		// (enqueueForBusySession looks it up under interactiveMu); move its queue.
		old.mu.Lock()
		queued := old.pendingMessages
		old.pendingMessages = nil
		old.mu.Unlock()
		state.mu.Lock()
		state.pendingMessages = append(queued, state.pendingMessages...)
		state.mu.Unlock()
	}

	msg.freshRetried = true
	// #618 K1: the re-run's entry replaces the failed turn's (same message; its
	// agent session was just dropped), in the same journal write.
	if j := e.turnJournalStore(); j != nil {
		msg.journalSupersedes = j.Active(interactiveKey)
	}
	e.processInteractiveMessageWith(p, &msg, session, agent, sessions, interactiveKey, workspaceDir, ccSessionKey)
	return true
}

// testHookBeforePromptTooLongRecycle, when set by a test, runs just before the
// old state is recycled (to queue a message into it at that moment).
var testHookBeforePromptTooLongRecycle func()

// takePromptTooLong returns and clears the last turn's prompt-too-long error
// ("" = none) and, when the failed turn was a queued message chained into the
// event loop, that message.
func (s *interactiveState) takePromptTooLong() (string, *queuedMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	errMsg, q := s.promptTooLong, s.promptTooLongQueued
	s.promptTooLong, s.promptTooLongQueued = "", nil
	return errMsg, q
}

// handoffBlock renders the handoff a fresh context gets on its first turn.
// sessionKey picks the channel whose open board items the handoff lists
// (handoffTaskLines); "" lists none.
//
// The first turn carries only what the program copied or read from the bridge's own state (clowder F296:
// verified state, not a model's retelling): the dialogue word for word (handoffDialogue), the workspace's
// task, the board, what is owed, the background runs still running, the rule summary and where to look.
// The cheap model's minutes go into the full handoff stored as cid, marked as possibly wrong.
//
// current is the message this turn delivers, already in the history: it is not part of the old dialogue.
func (e *Engine) handoffBlock(session *Session, sessionKey string, current ...string) string {
	return handoffForTurn(e, session, sessionKey, false, current...)
}

func handoffForTurn(e *Engine, session *Session, sessionKey string, checkpoint bool, current ...string) string {
	return handoffWithBudget(e, session, sessionKey, checkpoint, handoffDialogueTokens, current...)
}

func handoffWithBudget(e *Engine, session *Session, sessionKey string, checkpoint bool, budget int, current ...string) string {
	id, reason := session.TakeHandoffFrom()
	if id == "" {
		return ""
	}
	h, err := e.contextHandoff(e.agent, session, id)
	if err != nil {
		slog.Warn("handoff: read old session failed", "agent_session", id, "error", err)
	}
	if h == nil {
		// no transcript and no usage reader: the bridge's own history is still there, the same for every agent
		h = &SessionHandoff{Tail: session.GetHistory(0)}
	}
	hist := session.GetHistory(0)
	if len(current) > 0 {
		hist = dropCurrentTurn(hist, current[0])
	}
	cutoff := handoffDialogueCutoff(hist, h)
	if len(current) > 0 && len(hist) > 0 && hist[len(hist)-1].Role == "user" && hist[len(hist)-1].Timestamp.After(cutoff) {
		cutoff = hist[len(hist)-1].Timestamp
	}
	dialogue := handoffDialogue(hist, cutoff, handoffDialogueTokens)
	if dialogue == "" && len(h.Tail) > 0 {
		// the bridge's history holds none of it (cleared, or kept elsewhere): the agent's own transcript
		hist, cutoff = h.Tail, time.Time{}
		if len(current) > 0 {
			hist = dropCurrentTurn(hist, current[0])
		}
		dialogue = handoffDialogue(hist, cutoff, handoffDialogueTokens)
	}
	var task *teamTaskBoardItem
	if sessionKey != "" && e.isTeamWorkspaceChat(sessionKey) {
		task = e.workspaceBoardItem(sessionKey, 0)
	}
	parts := handoffIndexParts{
		Note:      formatHandoffNote(readHandoffNote(e.dataDir, e.name, id)),
		Dialogue:  dialogue,
		Workspace: handoffWorkspaceTask(task),
		Tasks:     e.handoffTaskLines(sessionKey),
		Owed:      e.handoffOwed(sessionKey, h),
		Running:   handoffRunningLines(e.dataDir, sessionKey),
	}
	seal := sealContextForTurn(e, sessionKey, h, checkpoint)
	full := formatHandoff(id, reason, h, parts.Tasks)
	if dialogue != "" {
		full = strings.TrimSuffix(full, handoffEnd) + dialogue + handoffEnd
	}
	if parts.Owed != "" {
		full = strings.TrimSuffix(full, handoffEnd) + parts.Owed + handoffEnd
	}
	if parts.Note != "" {
		full = strings.TrimSuffix(full, handoffEnd) + "\n" + parts.Note + handoffEnd
	}
	if seal.Digest != "" || len(seal.Memory) > 0 {
		full = strings.TrimSuffix(full, handoffEnd) + "\n" + sealSections(seal) + handoffEnd
	}
	cid := StashCtxForChat(e.dataDir, full, sessionKey)
	if seal.Late != nil && cid != "" {
		go sealLate(e.dataDir, cid, sessionKey, seal.Late, time.Now())
	}
	if cid != "" && budget < handoffDialogueTokens {
		if e.team != nil && e.dataDir != "" {
			parts.Tasks = ""
		}
		if checkpoint {
			parts.Workspace = ""
		}
		parts.Dialogue = ""
		base := formatHandoffIndex(id, reason, h, parts, cid, seal)
		parts.Dialogue = handoffDialogue(hist, cutoff, max(128, budget-sealTokens(base)-100))
	}
	return formatHandoffIndex(id, reason, h, parts, cid, seal)
}

// sealSections renders the minutes and the rolling memory (session_seal.go); "" when there is neither.
func sealSections(seal sealResult) string {
	var b strings.Builder
	if seal.Digest != "" {
		src := "程序按操作记录写的规则摘要（便宜模型没写成）"
		if seal.Late != nil {
			src = "程序按操作记录写的规则摘要；便宜模型还在写，写完补进交接全文"
		}
		if seal.ByModel {
			src = fmt.Sprintf("便宜模型按 %d 次调用的一行摘要写的，可能有误", seal.Calls)
		}
		b.WriteString("## 上个会话的交接纪要（" + src + "）\n" + seal.Digest + "\n")
	}
	if len(seal.Memory) > 0 {
		b.WriteString("\n## 更早的会话（滚动记忆，新的在上；带「目标」「用户拍板的」「用户纠正过的」栏的行是便宜模型写的，可能有误）\n" + strings.Join(seal.Memory, "\n") + "\n")
	}
	return b.String()
}

// isTimerTurn: a scheduled timer turn (engine_sched.go appends timerSourceNote), not the user's words.
func isTimerTurn(text string) bool {
	return strings.Contains(text, timerSourceMark)
}

// handoffIndexParts is what the first turn of a fresh context carries besides the head and the rule summary;
// each part "" when there is none.
type handoffIndexParts struct {
	Note      string // formatHandoffNote: what the old context wrote for its successor (handoff_note.go)
	Dialogue  string // handoffDialogue: the dialogue word for word
	Workspace string // handoffWorkspaceTask: the workspace's task and its 用户原话
	Tasks     string // handoffTaskLines: the channel's open board items
	Owed      string // handoffOwed: timers set and results owed
	Running   string // handoffRunningLines: background runs still running
}

// formatHandoffIndex is the handoff a fresh context gets (user 2026-11-04 「做」: an index, the rest fetched on
// demand). User 12-08 「原生压缩会把执行也一起压缩，这些没什么屁用的」: it carries the dialogue whole and the
// execution not at all, and nothing a model rewrote (clowder F296): the head with where to look, the dialogue,
// the workspace's task, the open tasks as 「#编号 标题 · 停点」, what is owed, the runs still running, then the
// program's rule summary and the rule-only rolling memory lines within sealBootstrapTokens. The cheap model's
// minutes and memory lines stay in the full handoff stored as cid (no store: cid "", they are left out).
func formatHandoffIndex(id, reason string, h *SessionHandoff, p handoffIndexParts, cid string, seals ...sealResult) string {
	var seal sealResult
	if len(seals) > 0 {
		seal = seals[0]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s 已换掉（%s）。下面是程序原样取的对话原文和桥里记着的状态，没有经模型改写；可能过时，和频道原文冲突时信原文，要做什么以用户的新消息为准",
		handoffHead, id, reason)
	if cid != "" {
		fmt.Fprintf(&b, "；交接全文（每件活的总目标等）[#%s]，跑 `%s %s` 取", cid, ctxCmd(), cid)
	}
	if h != nil && h.Path != "" {
		// Claude Code's own compaction points at the transcript the same way ("If you need specific details
		// from before compaction ... read the full transcript at").
		fmt.Fprintf(&b, "；会话记录 %s（含工具调用和输出）", h.Path)
	}
	b.WriteString("。要旧会话读过的文件内容、命令输出、核过的数字时，先取交接全文，不够再在会话记录里 grep，不要重新查一遍或再问用户）\n")
	b.WriteString(p.Note)
	b.WriteString(p.Dialogue)
	b.WriteString(p.Workspace)
	if p.Tasks != "" {
		b.WriteString("\n## 本频道没做完的活（任务板，一件一行）\n")
		for _, l := range strings.Split(p.Tasks, "\n") {
			if g := strings.Index(l, " · 总目标："); g >= 0 && cid != "" { // no store: the goal stays here
				if st := strings.Index(l[g:], " · 停点："); st >= 0 {
					l = l[:g] + l[g+st:]
				}
			}
			b.WriteString(l + "\n")
		}
	}
	b.WriteString(p.Owed)
	b.WriteString(p.Running)
	var memory []string
	for _, l := range seal.Memory {
		if !sealMemoryByModel(l) {
			memory = append(memory, l)
		}
	}
	if seal.Rules != "" || len(memory) > 0 {
		// the dialogue has its own budget; the rest stays within sealBootstrapTokens as before
		left := sealBootstrapTokens - sealTokens(strings.TrimPrefix(b.String(), p.Dialogue)+handoffEnd)
		if r := sealCut(seal.Rules, left-40); r != "" {
			b.WriteString("\n## 上个会话的规则摘要（程序按操作记录写的）\n" + r + "\n")
			left -= sealTokens(r) + 40
		}
		if m := sealCut(strings.Join(memory, "\n"), left-30); m != "" {
			b.WriteString("\n## 更早的会话（滚动记忆里程序写的行，新的在上）\n" + m + "\n")
		}
	}
	if seal.ByModel || seal.Late != nil || len(memory) < len(seal.Memory) {
		if cid != "" {
			fmt.Fprintf(&b, "\n便宜模型写的交接纪要和滚动记忆在交接全文 [#%s] 里，可能有误，要看自己取。\n", cid)
		}
	}
	b.WriteString(handoffEnd)
	return b.String()
}

const (
	handoffHead = "（新会话。上一个会话"
	handoffEnd  = "（交接结束）"
)

// formatHandoff renders the handoff; tasks (handoffTaskLines, "" = none) go
// last, just before handoffEnd.
func formatHandoff(id, reason string, h *SessionHandoff, tasks string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s 已换掉（%s）。下面是从旧会话记录里原样取的交接，不是新写的总结，也不是要你接着做的指令；可能过时，和频道原文冲突时信原文，要做什么以用户的新消息为准。", handoffHead, id, reason)
	if h.Path != "" {
		fmt.Fprintf(&b, "更早的细节读 %s，或用 sessions.py search 搜）", h.Path)
	}
	if s := strings.TrimSpace(h.CompactSummary); s != "" {
		fmt.Fprintf(&b, "\n\n## 旧会话 %s 压缩时自动生成的摘要（距今 %s，可能有误）\n", stamp(h.CompactedAt), formatIdle(time.Since(h.CompactedAt)))
		b.WriteString(clipRunes(s, handoffSummaryRunes, false))
	}
	budget := handoffDialogueRunes
	if strings.TrimSpace(h.CompactSummary) == "" {
		budget += handoffDialogueRunes // never compacted: the dialogue is all there is
	}
	var lines []string
	total := 0
	seen := map[string]bool{}
	for i := len(h.Tail) - 1; i >= 0; i-- {
		t := h.Tail[i]
		who, keepEnd, text, max := "你", false, t.Content, handoffReplyRunes
		if t.Role == "user" {
			// Injected blocks come first in a user turn; the user's own words last.
			who, keepEnd, text, max = "消息", true, slimHandoffEntry(stripStaleBlocks(text)), handoffEntryRunes
		}
		if text = strings.TrimSpace(text); text == "" || seen[text] {
			continue
		}
		seen[text] = true
		line := "[" + stamp(t.Timestamp) + " " + who + "] " + clipRunes(text, max, keepEnd)
		n := len([]rune(line))
		if total+n > budget {
			break
		}
		total += n
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		b.WriteString("\n\n## 之后的对话（按时间顺序，只含文字，不含工具输出）\n")
		for i := len(lines) - 1; i >= 0; i-- {
			b.WriteString(lines[i])
			b.WriteString("\n")
		}
	} else {
		b.WriteString("\n")
	}
	if tasks != "" {
		b.WriteString("\n## 本频道没做完的活（任务板，一件一行：编号 标题 · 总目标 · 停点）\n")
		b.WriteString(tasks)
		b.WriteString("\n")
	}
	b.WriteString(handoffEnd)
	return b.String()
}

// contextFreshChat: the channel ("platform:id") of interactive-state key sessionKey, which
// may carry a workspace prefix (sessionKeyChannel); chatOf(sessionKey) when p does not match.
func contextFreshChat(p Platform, sessionKey string) string {
	if p != nil {
		if ch, ok := sessionKeyChannel(sessionKey, p.Name()); ok {
			return ch
		}
	}
	return chatOf(sessionKey)
}

// goalHeading: the task file's 总目标 section.
const goalHeading = "总目标"

// handoffTaskLines: one line per open task-board item shown in sessionKey's channel (shownIn,
// the same items its pinned board counts), so a fresh context still knows every job the channel
// has going: 「#编号 标题 · 总目标：… · 停点：…」. 总目标 is the handoff file's 总目标 section; a
// handoff without one gives the title and the first paragraph of its 用户原话. 停点 is the item's
// status (or why it is paused). Finished items and items whose workspace ended the handoff are
// left out. The list is cut by whole lines (cutTeamBoardLines, renderTeamTaskBoardFit's cutter)
// to the handoff's tail budget. "" outside team mode or when the channel has no open item.
func (e *Engine) handoffTaskLines(sessionKey string) string {
	dir := e.teamStatusDir()
	if dir == "" || sessionKey == "" {
		return ""
	}
	chat := teamChatKey(sessionKey)
	iso := e.loadChannelIsolator()
	now := time.Now()
	var lines []string
	for _, it := range placeTeamTaskBoard(e.teamTaskBoardPlacer(), readTeamTaskBoard(dir)) {
		if !it.shownIn(chat) {
			continue
		}
		if (it.own != "" && iso.IsDenied(e.name, it.own, nil)) ||
			(it.parent != "" && iso.IsDenied(e.name, it.parent, nil)) ||
			(it.Chat != "" && iso.IsDenied(e.name, it.Chat, nil)) {
			continue
		}
		if st, _ := teamTaskBoardStateOf(it, now); st == teamTaskHidden {
			continue
		}
		lines = append(lines, handoffTaskLine(it))
	}
	if len(lines) == 0 {
		return ""
	}
	return cutTeamBoardLines(strings.Join(lines, "\n"), handoffTailRunes, "")
}

// handoffTaskLine: one item. The title is the board's short name (teamTaskBoardShort); the goal
// and the stop are each clipped like one handoff entry (handoffEntryRunes), so one long item
// cannot take the whole list.
func handoffTaskLine(it teamTaskBoardItem) string {
	goal := oneLine(handoffSection(it.Where, goalHeading))
	if goal == "" {
		goal = "（交接没写）" + boardLabel(it.What)
		if words := oneLine(firstParagraph(handoffSection(it.Where, userWordsHeading))); words != "" {
			goal += "；用户原话：" + words
		}
	}
	stop := oneLine(it.Status)
	if it.Paused != "" {
		stop = "暂停 " + it.Paused
		if why := oneLine(it.PauseWhy); why != "" {
			stop += "（" + why + "）"
		}
	}
	if stop == "" {
		stop = "-"
	}
	return fmt.Sprintf("#%d %s · 总目标：%s · 停点：%s", it.ID, teamTaskBoardShort(it),
		clipRunes(goal, handoffEntryRunes, false), clipRunes(stop, handoffEntryRunes, false))
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.Local().Format("01-02 15:04")
}

// Blocks cc-connect put before a user's words that were only true at the time,
// with what ends each (see stripStaleBlocks).
var staleBlocks = []struct{ head, end string }{
	{taskCheckpointHead, taskCheckpointEnd},
	{"（队友状态", "\n\n"},
	{"（可能相关的 wiki 页", "\n\n"},
	{lifePageHead, lifePageEnd}, // life_page (lifepage.go): the next context gets the page anew
	// approved products (deliver_approved.go): the next context gets them anew, too
	{deliverApprovedHead, deliverApprovedEnd},
	// A fresh context's MEMORY.md (memoryBlock) is cut by stripReinjectedPrefix:
	// its head line also reads like something a user could quote, so the whole
	// block's shape is checked there rather than dropping any paragraph that
	// starts with the head.
	{handoffHead, handoffEnd}, // an earlier handoff
	{"（本频道进展总结", ""},          // removed 2026-10-14; still in older transcripts
	// Per-turn notes of adapters without a system prompt (antigravity).
	{modelControlHead, modelControlEnd},             // PrependModelSwitchInstructions
	{bridgeInstructionsHead, bridgeInstructionsEnd}, // contextRules, CLIs without a system prompt
	{channelReplyGuidanceHead, "\n\n"},              // formatting advice belongs to the current output channel
	{"[Task lifecycle]", "\n\n"},                    // antigravity taskLifecycleInstructions
	{taskStateHead, "\n\n"},                         // task_state (team_workspace_check.go): re-read every turn
}

// stripStaleBlocks drops the stale blocks from a user turn, keeping the
// channel backfill and the user's own words.
func stripStaleBlocks(text string) string {
	var out []string
	paras := strings.Split(text, "\n\n")
	for i := 0; i < len(paras); i++ {
		p := stripReinjectedPrefix(paras[i])
		if p == "" {
			continue
		}
		matched := false
		for _, sb := range staleBlocks {
			if !strings.HasPrefix(p, sb.head) {
				continue
			}
			matched = true
			switch sb.end {
			case "\n\n": // one paragraph
			case "": // the old summary: its "## …" sections and removal list follow
				for i+1 < len(paras) && isSummaryPara(paras[i+1]) {
					i++
				}
			default:
				for i < len(paras) && !strings.Contains(paras[i], sb.end) {
					i++
				}
			}
			break
		}
		if !matched {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n\n")
}

// stripReinjectedPrefix drops the per-delivery blocks that open a user turn and
// keeps what the user wrote after them. The identity anchor and the team-mode
// rules are re-sent on every delivery, and a fresh context's MEMORY.md on its
// first turn, so carrying them in a handoff only spends the tail budget on text
// the new context already has: on jingyu's sessions of 2026-10-26 each user turn
// opened with ~2.6k runes of them, and the 8000-rune tail kept 3.6 entries on
// average (21 of 36 sessions: 3 or fewer, so the handoff ended mid-conversation).
//
// They all sit in one paragraph (withAgentIdentity joins them with "\n"), which
// is why the paragraph-level staleBlocks list cannot drop them: that would also
// drop the user's own words when they share the paragraph.
//
// Each block is matched by its whole shape, not just its first line: a user may
// paste or quote one of these markers, and their text must survive that.
func stripReinjectedPrefix(text string) string {
	t := strings.TrimSpace(text)
	if strings.HasPrefix(t, agentIdentityHead) {
		if i, ok := identityBlockEnd(t); ok {
			t = t[i:]
		}
	}
	t = strings.TrimPrefix(t, teamRulesPrefix(t))
	return cutMemoryIndex(t)
}

// identityBlockEnd returns where the identity block ends in t when t really is
// one (the anchor, its fixed sentence about the conversation name, and the
// [Request and reference material] marker this engine writes), else ok=false.
func identityBlockEnd(t string) (int, bool) {
	const (
		anchor = "\nYour conversation name is \""
		marker = "\n[Request and reference material]\n"
	)
	if !strings.HasPrefix(t, agentIdentityHead) || !strings.Contains(t, "as configured by the operator") {
		return 0, false
	}
	i := strings.Index(t, anchor)
	if i < 0 {
		return 0, false
	}
	j := strings.Index(t[i:], marker)
	if j < 0 {
		return 0, false
	}
	return i + j + len(marker), true
}

// cutMemoryIndex removes a fresh context's MEMORY.md block (memoryindex.go: a
// one-line head, then one "- [name](path) — desc" line per domain) wherever it
// sits in t, keeping the text after it. Lines that do not look like that block
// are left alone.
func cutMemoryIndex(t string) string {
	for {
		i := strings.Index(t, memoryIndexHead)
		if i < 0 {
			return t
		}
		if i > 0 && t[i-1] != '\n' {
			return t // inside a sentence, not the block
		}
		rest := t[i:]
		line, after, _ := strings.Cut(rest, "\n")
		if !strings.Contains(line, "新会话系统自动附上，不用回应") {
			return t
		}
		kept, ok := cutIndexList(after)
		if !ok {
			return t
		}
		t = strings.TrimSpace(strings.TrimSuffix(t[:i], "\n") + "\n" + kept)
	}
}

// cutIndexList drops the leading "- [name](path) — desc" lines of s and returns
// what follows them; ok=false when s does not start with one.
func cutIndexList(s string) (string, bool) {
	lines := strings.Split(s, "\n")
	n := 0
	for n < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[n]), "- [") {
		n++
	}
	if n == 0 {
		return "", false
	}
	return strings.Join(lines[n:], "\n"), true
}

// teamRulesPrefix returns the team-mode rules text, plus the newline that
// separates them from what follows, when text opens with it for some mode (the
// old session may have run under another one). "" when none matches: rules
// edited since then are kept rather than guessed at.
func teamRulesPrefix(text string) string {
	for _, mode := range []string{DispatchSolo, DispatchTeam, DispatchMixed} {
		if r := teamModeRulesFor(mode) + "\n"; strings.HasPrefix(text, r) {
			return r
		}
	}
	for _, mode := range []string{DispatchSolo, DispatchTeam, DispatchMixed} {
		if r := WorkspaceRulesFor(mode) + "\n"; strings.HasPrefix(text, r) {
			return r
		}
	}
	if r := workspaceRulesText + "\n"; strings.HasPrefix(text, r) { // sessions from before #2182
		return r
	}
	return ""
}

// slimHandoffEntry keeps what a user turn says, not what came with it: lines this bot account
// posted itself (timers, watch nudges, ⏰/📬 notices), delivery notes, model footers, image paths
// and the team rules go; in the channel backfill each message keeps its first line only, and a
// quoted reply keeps its start. The words after the backfill (the message itself) stay whole.
func slimHandoffEntry(text string) string { return slimEntry(text, true) }

// slimEntry is slimHandoffEntry; clip=false keeps each backfilled message and quoted reply whole
// (dialogueText).
func slimEntry(text string, clip bool) string {
	var out []string
	inQuote, inRules, backfill, own := false, false, false, false
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if own {
			// a backfilled message this bot account posted outside the session (cron output, progress
			// posts, handbacks, task links): all its lines go, up to the next message or the end of the
			// backfill
			if own = backfill && !isBackfillHead(t) && !isReplyMarkLine(t) && !strings.HasPrefix(t, "（频道里你上次看到之后的消息"); own {
				continue
			}
		}
		if inQuote {
			inQuote = !strings.HasSuffix(t, "]")
			continue
		}
		if inRules {
			inRules = t != ""
			continue
		}
		switch {
		case t == "":
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		case t == handoffEnd: // an earlier handoff that stripStaleBlocks could not see the start of
			out = out[:0]
			continue
		case strings.HasPrefix(t, "（频道里你上次看到之后的消息"):
			backfill = true
			continue
		case isReplyMarkLine(t):
			backfill = false
			continue
		case strings.HasPrefix(t, "[团队模式规矩"), strings.HasPrefix(t, "[工作区规矩"), strings.HasPrefix(t, "[Bridge delegation policy"):
			inRules = true
			continue
		case strings.Contains(t, "（你这个账号，但不是你在会话里写的"):
			own = backfill
			continue
		case strings.HasPrefix(t, "（用户这条明确 @ 了你"), strings.HasPrefix(t, "（新会话：旧会话里看过的频道图片"),
			strings.HasPrefix(t, "(Images also saved locally"), strings.HasPrefix(t, "看门："),
			strings.HasPrefix(t, "⏰"), strings.HasPrefix(t, "📬"),
			strings.HasPrefix(t, "*") && strings.Contains(t, " · "):
			continue
		case backfill && clip:
			if !strings.HasPrefix(t, "[") {
				continue // a backfilled message's later lines
			}
			t = clipRunes(t, 120, false)
		case clip && strings.HasPrefix(t, "[replying to "):
			inQuote = !strings.HasSuffix(t, "]")
			t = "[回复：" + clipRunes(strings.TrimPrefix(t, "[replying to "), 60, false) + "]"
		}
		out = append(out, t)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// backfillHead matches historyPrefix's "[15:04，N 分钟前] who: " head of a backfilled message.
var backfillHead = regexp.MustCompile(`^\[\d{1,2}:\d{2}，`)

func isBackfillHead(line string) bool { return backfillHead.MatchString(line) }

func isSummaryPara(p string) bool {
	p = strings.TrimSpace(p)
	return strings.HasPrefix(p, "## ") || strings.HasPrefix(p, "已移除") || strings.HasPrefix(p, "- ")
}

func clipRunes(s string, max int, keepEnd bool) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if keepEnd {
		return "…" + string(r[len(r)-max:])
	}
	return string(r[:max]) + "…"
}

func formatIdle(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%.1f 小时", d.Hours())
	}
	return fmt.Sprintf("%d 分钟", int(d.Minutes()))
}

func formatWan(n int) string {
	return fmt.Sprintf("%.1f 万", float64(n)/10000)
}

// SetHandoffFrom records the agent session a fresh context should inherit from.
func (s *Session) SetHandoffFrom(agentSessionID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.HandoffFrom, s.HandoffReason = agentSessionID, reason
}

// TakeHandoffFrom returns and clears the pending handoff source. It is kept
// aside until SettleHandoff says whether the turn carrying it was sent.
func (s *Session) TakeHandoffFrom() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, reason := s.HandoffFrom, s.HandoffReason
	s.HandoffFrom, s.HandoffReason = "", ""
	if id != "" {
		s.handoffTaken = [2]string{id, reason}
	}
	return id, reason
}

// SettleHandoff puts a taken handoff back when its turn never reached the
// agent, so the next turn carries it instead.
func (s *Session) SettleHandoff(delivered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if delivered && s.outboundTaken > 0 {
		s.PendingOutbound = append([]ChannelHistoryMessage(nil), s.PendingOutbound[s.outboundTaken:]...)
		s.outboundTaken = 0
	}
	if !delivered && s.handoffTaken[0] != "" && s.HandoffFrom == "" {
		s.HandoffFrom, s.HandoffReason = s.handoffTaken[0], s.handoffTaken[1]
	}
	s.handoffTaken = [2]string{}
	if !delivered && s.freshTaken {
		s.freshCtx = true // maomao fork: the fresh-context images too (freshContextImages)
	}
	if !delivered && s.memTaken {
		s.memCtx = true // maomao fork: and the MEMORY.md block (memoryBlock)
	}
	s.memTaken = false
	s.settleOnceLocked(delivered) // every once-per-context block (inject.go)
	if delivered && s.freshDonePending != "" {
		s.freshDoneUpTo = s.freshDonePending
	}
	s.freshTaken, s.freshDonePending = false, ""
	s.settleInterrupted(delivered)
}

// freshImagesDoneUpTo returns the newest post whose images an earlier fresh context already
// got back, and records upTo to take its place once this turn is sent (SettleHandoff).
func (s *Session) freshImagesDoneUpTo(upTo string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.freshDonePending = upTo
	return s.freshDoneUpTo
}

// SkipFreshContextImages suppresses re-attaching old channel images on the
// next fresh context when the previous context failed due to image limits.
func (s *Session) SkipFreshContextImages() {
	s.mu.Lock()
	s.freshCtx = false
	s.skipFreshImages = true
	s.mu.Unlock()
}

// MarkFreshContext records that the agent process was started without resuming, so the next
// turn's context holds none of the channel's earlier images (maomao fork, freshContextImages).
func (s *Session) MarkFreshContext() {
	s.mu.Lock()
	if s.skipFreshImages {
		s.skipFreshImages = false
	} else {
		s.freshCtx = true
	}
	s.memCtx = true // and its MEMORY.md (memoryBlock; only when memory_index is set)
	s.mu.Unlock()
}

// TakeFreshContext returns and clears the fresh-context mark; SettleHandoff puts it back when
// the turn carrying it was not sent.
func (s *Session) TakeFreshContext() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.freshCtx
	s.freshCtx = false
	if f {
		s.freshTaken = true
	}
	return f
}
