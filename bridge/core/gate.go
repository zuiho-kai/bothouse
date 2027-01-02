package core

// maomao fork: fast-brain gate.
//
// Before a user message reaches the agent, an external gate service decides:
//   - "silent": keep it in a per-session buffer; it is delivered with the next message that goes through.
//   - "insert": supplementary info. Busy → written straight into the running turn (mid-turn
//               injection, like typing while Claude Code works). Idle → sent as a turn that may
//               answer NO_REPLY.
//   - "context": like silent, but attachments don't force a turn (they are noted as text). For
//               sub agents that hear every message but only speak when @-ed (main + subs setup).
//   - "abort":  the user is calling off what the bot is doing (stop / pause / do something else).
//               Busy → the running turn is cancelled (same path as /stop) and this message starts
//               a new turn, instead of waiting for the old one to finish. Idle → same as "reply".
//   - "reply":  the user wants an answer. Busy → also injected into the running turn, whose
//               final reply then covers it. Idle → normal turn.
// Any gate error or timeout falls back to gate_fallback (default "reply", so the bot never goes deaf);
// a bot that was @-mentioned replies regardless, and a message that @-s another bot only gives context.
// A gate without a judging model (/decide 503) never falls back to "reply" for what names no one.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const insertNote = "（以下是补充信息，不是提问。若它不改变你之前的结论、也无需动作，只回复 NO_REPLY；否则简短回应。）"

// withLatestMark puts latestMark before content once; empty content (attachments only) stays
// empty so the injection fallback still applies.
func withLatestMark(content string) string {
	if strings.TrimSpace(content) == "" || strings.HasPrefix(content, latestMark) {
		return content
	}
	return latestMark + "\n" + content
}

// mentionedNote goes before a person's message that called this bot (an @ of the bot or its role,
// a bare @, or a reply to its message) when the gate says reply: such a turn must not end in a bare
// NO_REPLY. 2026-10-22, user: 「好像我回你的时候同时艾特彩虹猫，你们都不理我，然后还有空@也不理我」
// (both times the gate said reply and the model answered NO_REPLY).
const mentionedNote = "（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）"

// gateReplyNote goes before a person's message the gate gave this bot to answer without an @ (a
// conversation carrying on with it): the gate decides who speaks, the lead only has priority.
// 2026-11-22 20:04/20:05 the gate gave 大豆包 reply and everyone else context, 大豆包 answered
// NO_REPLY because its duty layer said a member speaks only when @-ed, and nobody spoke. User:
// 「这规矩有问题啊 和门闸冲突了 不是说门闸判断谁接话吗 只是优先主角是」
const gateReplyNote = "（门闸把这一轮判给你回：没 @ 你也由你接，必须回复，不要只回 NO_REPLY。）"

// bufferedBacklogNote heads the silent backlog handed into a later turn. The attribution
// metadata is not decoration: answering an older question without quoting or mentioning its
// author makes the answer look attached to whatever message happened to wake the bot
// (2026-11-26, Eicy's fork question answered after 石英's monitor notice).
const bufferedBacklogNote = "（之前没回复的消息，按时间顺序。每条 [backlog-message ...] 都带原消息的 message_id 和 sender_id。回答其中较早的问题时，必须先用 bothouse send --reply-to <那条的 message_id> --message \"...\" 引用原消息；平台不能引用时用 bothouse send --at-users <那条的 sender_id> -m \"...\" @ 原提问人。不要把答案裸接在当前最新消息后面。）"

// gateState is one published gate configuration plus a pointer to the running state. The
// configuration fields are never written after the value is stored in Engine.gate: a setter
// copies it, changes the copy and swaps the pointer (Engine.updateGate), so a message goroutine
// that loaded the pointer keeps a consistent configuration. The running state (gateRuntime) is
// shared by every copy, so a config reload keeps the silent context and bursts being collected.
type gateState struct {
	url             string
	project         string
	timeout         time.Duration
	fallback        string        // action on gate error/timeout
	inject          bool          // agent folds mid-turn input into the running turn (claudecode only)
	injectDyn       func() bool   // agent says per message whether it can (SupportsMidTurnInput: codex app-server, ACP steer)
	textBurstWindow time.Duration // per-project idle text debounce; attachments keep the default
	// Same-sender silent wait (gate_sender_silence): one person's ordinary messages are held until
	// that person falls quiet for silenceFor, at most silenceMax from the burst's first message.
	silence    bool
	silenceFor time.Duration
	silenceMax time.Duration
	*gateRuntime
}

// gateRuntime is what the gate has collected so far; it outlives configuration changes.
type gateRuntime struct {
	secretary secretaryRuntime
	mu        sync.Mutex
	buf       map[string][]string // interactiveKey → silent messages not yet delivered
	bufVoice  map[string][]bool   // #215: whether the same buffered entry came from speech, so the next turn can mark each part at its own place
	held      map[string]*heldMsg // holdKey → burst being collected (busy or idle)
	gbuf      map[string][]string // maomao fork: the same messages as the user wrote them (no media notes), for the gate
}

func newGateRuntime() *gateRuntime {
	return &gateRuntime{buf: map[string][]string{}, bufVoice: map[string][]bool{}, held: map[string]*heldMsg{}, gbuf: map[string][]string{}}
}

// Discord (and most IM clients) split "image + caption" into two messages, in either order,
// and people often send a few lines in a row. Busy or idle, a message is held burstWindow
// (attachment-only: attachmentHold) and anything arriving meanwhile joins it, so a burst
// becomes one turn instead of a turn plus an injection that ends up answered twice.
// maxBuffered caps the silent buffer; subs hear every message and may stay quiet for a long time.
const maxBuffered = 30

const (
	burstWindow    = 1500 * time.Millisecond
	attachmentHold = 3 * time.Second
	// senderSilence / senderSilenceMax follow 石英's defaults (cneicy/astrbot_plugin_shrink
	// services/debounce.py: same sender silent 1.5s, at most 6s), see
	// ~/wiki/refs/astrbot-plugin-shrink.md and user 2026-11-09「同一个人连发几条合并成一次回」.
	// A project overrides them with gate_sender_silence_ms / gate_sender_silence_max_ms.
	senderSilence    = 1500 * time.Millisecond // 来源：石英默认 1.5s（用户 2026-11-09 转来该插件）
	senderSilenceMax = 6 * time.Second         // 来源：石英最长 6s（同上）
)

// holdWindow is how long an idle message is held for its burst: attachments without text wait
// attachmentHold, the rest burstDelay. Judged on what the user wrote, so a media note (e.g. NAS
// not mounted) doesn't shorten it.
func (g *gateState) holdWindow(msg *Message) time.Duration {
	if strings.TrimSpace(userTextOf(msg)) == "" && (len(msg.Images) > 0 || len(msg.Files) > 0) {
		return attachmentHold
	}
	return g.burstDelay(msg)
}

// silenceApplies reports whether msg opens/joins a same-sender silent wait. Only a plain typed
// message from one person, addressed to nobody in particular, while this session is idle: an @ of
// this bot, a message @-ing another role, a DM / one-to-one room, an attachment, a command and a
// teammate bot all keep their existing timings (a busy turn keeps the short burst, so an @-ed
// follow-up still gets in instead of waiting out the silence).
func (g *gateState) silenceApplies(msg *Message, busy bool) bool {
	if !g.silence || busy || msg.IsPermissionResponse {
		return false
	}
	if msg.FromBot || msg.Mentioned || msg.AddressedOther || msg.Direct || msg.PrivateRoom {
		return false
	}
	if personKey(msg) == "" || len(msg.Images) > 0 || len(msg.Files) > 0 || msg.Audio != nil {
		return false
	}
	text := strings.TrimSpace(userTextOf(msg))
	return text != "" && !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!")
}

// holdKey scopes a burst to its sender when the silent wait is on, so two people talking in one
// session never get merged into one turn; every other case keeps the old per-session key. Called
// with g.mu held: a message that is not plain itself (an @ of this bot, an attachment) still joins
// this sender's silent burst already being collected, so it can't overtake that earlier text.
//
// A session-level burst (one opened by a message that does not wait for silence: an @ of this bot,
// an attachment, a command) only takes in the person who opened it, or a message that itself does
// not wait for silence. Another person's plain message opens its own batch instead: folded into
// someone else's burst it would lose its own silent window and its own hard cap (#1484 follow-up).
func (g *gateState) holdKey(interactiveKey string, msg *Message, busy bool) string {
	sender := ""
	if g.silence && !busy && !msg.FromBot {
		sender = personKey(msg)
	}
	if sender == "" {
		return interactiveKey
	}
	key := interactiveKey + "\x00" + sender
	if g.held[key] != nil {
		return key // this sender already has a silent batch: join it
	}
	if h := g.held[interactiveKey]; h != nil {
		// A burst that does not wait for silence is already collecting.
		if h.sender == sender || !g.silenceApplies(msg, busy) {
			return interactiveKey
		}
		return key
	}
	if g.silenceApplies(msg, busy) {
		return key
	}
	return interactiveKey
}

// holdFor is how long a silence burst waits after its newest message: the configured silence,
// clamped to what is left of the hard cap measured from the burst's first message (石英: at most
// 6s, so a person typing without pause still gets an answer).
func (g *gateState) holdFor(h *heldMsg, now time.Time) time.Duration {
	window := g.silenceFor
	if left := g.silenceMax - now.Sub(h.firstAt); left < window {
		window = left
	}
	if window < 0 {
		window = 0
	}
	return window
}

type heldMsg struct {
	msg     *Message
	timer   *time.Timer
	firstAt time.Time // start of a same-sender silent wait, for the hard cap
	silence bool      // this burst waits for its sender to fall quiet (gate_sender_silence)
	sender  string    // personKey of the message that opened this burst ("" = no person)
}

type gateRequest struct {
	SessionKey string   `json:"session_key"`
	Content    string   `json:"content"`
	Mentioned  bool     `json:"mentioned"`
	Busy       bool     `json:"busy"`
	HasImages  bool     `json:"has_images"`
	HasFiles   bool     `json:"has_files"`
	Buffered   []string `json:"buffered"`
	// FromBot (maomao fork): sent by a teammate bot. The gate tells a user's message that @-s the lead
	// and a sub together (the sub answers, the lead waits for its @) from the sub's answer @-ing the
	// lead (issue #182).
	FromBot bool `json:"from_bot,omitempty"`
	// Parts (maomao fork): the messages a burst folded into this one, each as it was sent; nil
	// for a single message. Content mixes them, so the gate judges "@-ed the lead and a sub together"
	// on each part (issue #184).
	Parts []gatePart `json:"parts,omitempty"`
	// LastReply is the tail of this bot's last answer in the session, so the gate can tell
	// "可以" answering its question from idle chatter. LastReplyAge is seconds since then.
	LastReply    string `json:"last_reply,omitempty"`
	LastReplyAge int    `json:"last_reply_age_s,omitempty"`
	// NoInsert (maomao fork): busy, and this turn can't take the message mid-turn (agent can't fold
	// input in, or the turn has stopped moving), so a reply or insert would queue until it ends. The
	// gate then aborts for a message waiting on her answer (user 2026-10-30: nagging a busy DSH
	// member queued behind its 24-minute turn).
	NoInsert bool `json:"no_insert,omitempty"`
	// Private: a person's private chat (DM) with this bot, or a server channel only that person
	// and bots can see (Message.PrivateRoom). Every message there is addressed to this bot, so the
	// fallbacks answer it without an @ (user 2026-11-06「允许私聊不用艾特」「这个都是基本常识能力」).
	Private bool `json:"private,omitempty"`
}

// gatePart is one message of a merged burst: what the user wrote, whether it @-ed this bot, and
// whether a teammate bot sent it.
type gatePart struct {
	Content   string `json:"content"`
	Mentioned bool   `json:"mentioned"`
	FromBot   bool   `json:"from_bot,omitempty"`
}

const lastReplyMaxRunes = 600

// lastReply returns the tail of the session's latest assistant message and its age in seconds.
func lastReply(session *Session) (string, int) {
	h := session.GetHistory(4)
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role != "assistant" {
			continue
		}
		r := []rune(strings.TrimSpace(h[i].Content))
		if len(r) > lastReplyMaxRunes {
			r = r[len(r)-lastReplyMaxRunes:]
		}
		return string(r), int(time.Since(h[i].Timestamp).Seconds())
	}
	return "", 0
}

type gateResponse struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
	// Tier (maomao fork) tags the message "chat" or "task" so idle turns can pick a model;
	// empty = no suggestion.
	Tier string `json:"tier,omitempty"`
	// Fallback marks an answer the bridge made up because the gate could not judge (error,
	// timeout, no model): the built-in stop words still apply then (applyLocalStop).
	Fallback bool `json:"-"`
}

// SetGate enables the gate; an empty url disables it. fallback is the action used when the gate
// errors or times out ("" = "reply"). Called again on a running engine (config reload) it changes
// the configuration only: the burst window and sender silence stay as they were until their own
// setters run, and the running state is kept.
func (e *Engine) SetGate(url string, timeoutMs int, fallback string) {
	if url == "" {
		e.gate.Store(nil)
		return
	}
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	switch fallback {
	case "reply", "insert", "silent", "context":
	default:
		fallback = "reply"
	}
	inject, injectDyn := midTurnInjectCaps(e.agent)
	e.gateSetMu.Lock()
	next := &gateState{textBurstWindow: burstWindow}
	if old := e.gate.Load(); old != nil {
		cp := *old
		next = &cp
	}
	if next.gateRuntime == nil {
		next.gateRuntime = e.heard() // one listen buffer for both modes (call_context.go)
	}
	next.project = e.name
	next.url, next.timeout, next.fallback = url, time.Duration(timeoutMs)*time.Millisecond, fallback
	next.inject, next.injectDyn = inject, injectDyn
	e.gate.Store(next)
	e.gateSetMu.Unlock()
	slog.Info("gate enabled", "url", url, "timeout_ms", timeoutMs, "fallback", fallback, "mid_turn_inject", next.canInject())
}

// updateGate publishes a changed copy of the gate configuration; nil when the gate is off.
func (e *Engine) updateGate(change func(*gateState)) *gateState {
	e.gateSetMu.Lock()
	defer e.gateSetMu.Unlock()
	old := e.gate.Load()
	if old == nil {
		return nil
	}
	next := *old
	change(&next)
	e.gate.Store(&next)
	return &next
}

// midTurnInjectCaps reports whether agent folds input sent during a turn into that turn.
// Claude Code merges stdin input into the running turn, Codex app-server via turn/steer;
// codex exec would start a second process, so other agents get busy inserts as a queued turn.
// injectDyn is asked per message: ACP learns it from the agent's handshake, after setup.
func midTurnInjectCaps(agent Agent) (inject bool, injectDyn func() bool) {
	inject = agent != nil && agent.Name() == "claudecode"
	if m, ok := agent.(interface{ SupportsMidTurnInput() bool }); ok {
		injectDyn = m.SupportsMidTurnInput
	}
	return inject, injectDyn
}

// SetGateBurstWindow configures idle text coalescing. Nonpositive values preserve the default
// 1500ms window. Attachment bursts retain the original image/caption coalescing delays.
func (e *Engine) SetGateBurstWindow(windowMs int) {
	g := e.updateGate(func(g *gateState) {
		g.textBurstWindow = burstWindow
		if windowMs > 0 {
			g.textBurstWindow = time.Duration(windowMs) * time.Millisecond
		}
	})
	if g != nil {
		slog.Info("gate text burst window", "window_ms", g.textBurstWindow.Milliseconds())
	}
}

func (g *gateState) burstDelay(msg *Message) time.Duration {
	if len(msg.Images) > 0 || len(msg.Files) > 0 || g.textBurstWindow <= 0 {
		return burstWindow
	}
	return g.textBurstWindow
}

// SetGateSenderSilence turns the same-sender silent wait on/off and sets its two windows.
// Nonpositive values keep the defaults (1.5s, at most 6s, see senderSilence); a max below the
// silence means every burst waits exactly max.
func (e *Engine) SetGateSenderSilence(on bool, silenceMs, maxMs int) {
	g := e.updateGate(func(g *gateState) {
		g.silence = on
		g.silenceFor, g.silenceMax = senderSilence, senderSilenceMax
		if silenceMs > 0 {
			g.silenceFor = time.Duration(silenceMs) * time.Millisecond
		}
		if maxMs > 0 {
			g.silenceMax = time.Duration(maxMs) * time.Millisecond
		}
	})
	if g != nil {
		slog.Info("gate sender silence", "on", g.silence,
			"silence_ms", g.silenceFor.Milliseconds(), "max_ms", g.silenceMax.Milliseconds())
	}
}

// fallbackFor is the action when the gate can't answer: a bot that was @-mentioned
// still replies (being named directly needs no judgement); otherwise gate_fallback applies (the
// fallback role "reply", other roles "context"). A message calling someone else never gets here
// (addresseeOf).
func (g *gateState) fallbackFor(req gateRequest) string {
	if req.Mentioned || (req.Private && !req.FromBot) {
		return "reply"
	}
	return g.fallback
}

// noModelFallback is the action when the gate runs but has no model to judge with (/decide 503,
// contrib/gate/gate.py NO_JEV): that is not a passing outage, so even the fallback role does not
// answer every message; only an @-mentioned bot replies (a reply to its message counts, see
// discord humanReplyRoute), or a person in a private chat (DM or one-to-one channel).
func (g *gateState) noModelFallback(req gateRequest) string {
	if req.Mentioned || (req.Private && !req.FromBot) {
		return "reply"
	}
	return "context"
}

func (g *gateState) decide(ctx context.Context, req gateRequest) gateResponse {
	body, _ := json.Marshal(req)
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.liveURL(), bytes.NewReader(body))
	if err != nil {
		return gateResponse{Action: g.fallbackFor(req), Reason: "gate request: " + err.Error(), Fallback: true}
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return gateResponse{Action: g.fallbackFor(req), Reason: "gate unreachable: " + err.Error(), Fallback: true}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusServiceUnavailable {
		return gateResponse{Action: g.noModelFallback(req), Reason: "gate has no model: 503", Fallback: true}
	}
	var out gateResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		return gateResponse{Action: g.fallbackFor(req), Reason: fmt.Sprintf("gate bad response: %d %v", resp.StatusCode, err), Fallback: true}
	}
	switch out.Action {
	case "reply", "insert", "silent", "context", "abort":
		return out
	}
	return gateResponse{Action: g.fallbackFor(req), Reason: "gate unknown action " + out.Action, Fallback: true}
}

// applyGate runs the gate for msg. It returns true when the message has been fully handled
// (buffered or injected) and must not continue down the normal path. Otherwise it may have
// rewritten msg.Content (buffered context prepended, insert note) for the normal turn.
func (e *Engine) applyGate(p Platform, msg *Message, session *Session, interactiveKey string) bool {
	WarmEmbed() // #2447: the vector / rerank models start loading when the message arrives, not on its turn's push
	if msg.authorization != nil {
		// The durable admission already selected this role. A routing model
		// cannot merge the task into another turn or widen its authority.
		return e.checkTurnAuthorization(msg.authorization, "task.resume") != nil
	}
	g := e.gate.Load()
	if msg.FromBot && !msg.Mentioned && e.isTeamLead() && isBotErrorNotice(msg.Content) {
		// maomao fork: a teammate reporting a failure is the lead's job, not background chatter.
		msg.Mentioned = true
		keepUserText(msg)
		msg.Content = "（队友 " + msg.UserName + " 报错了。你是负责人：查原因，告诉用户，必要时换人接手）\n" + msg.Content
	}
	if msg.FromBot && !msg.Mentioned && e.workspaceTaskFromLead(p, msg) {
		// The primary role handed this role a task in a workspace channel without @-ing it: start, not just listen.
		msg.Mentioned = true
		slog.Info("gate: workspace task from the primary role", "session", msg.SessionKey, "from", msg.UserName, "project", e.name)
	}
	if msg.FromBot && !msg.Mentioned {
		// A teammate talking to someone else: only listen. Never start a turn from it, gate or
		// not, so bots can't chain each other into a loop.
		e.heard().bufferContext(interactiveKey, msg)
		slog.Info("gate: teammate context", "session", msg.SessionKey, "from", msg.UserName, "len", len(msg.Content))
		return true
	}
	if msg.AutomatedNotice {
		// A monitor/status notice is worth remembering as context, but it is not a
		// conversation turn: it must never consult the wake model or start a reply.
		e.heard().bufferContext(interactiveKey, msg)
		slog.Info("gate: automated notice context", "session", msg.SessionKey, "from", msg.UserName, "len", len(msg.Content))
		return true
	}
	if msg.nativeCommand {
		// #2041: handleCommand marked it on a message that calls this role. The agent runs it only
		// as typed, so nothing below may hold, merge, route or annotate it.
		return false
	}
	// A private chat with the owner (an explicit admin_from ID) has no third party: whatever
	// the owner says there is addressed to this bot, so it is never filed as overheard context.
	// While idle it skips the gate (nothing to judge). While a turn is running it goes through
	// the gate like a group @-mention, so "stop / do X instead" aborts the turn and anything
	// else is inserted, the same as in a group. DMs from anyone else always go through the gate.
	_, projectChat := p.(projectChatPlatform)
	ownerDM := msg.Direct && !msg.FromBot && (projectChat || e.isDMOwner(msg.UserID))
	if ownerDM {
		msg.Mentioned = true
	}
	switch action, answer := secretaryRoute(e, msg, session, g); action {
	case secretaryDuplicate:
		return true
	case secretaryReply:
		// A send may have reached the platform even on a transport error. Never
		// replay it as a second reply from a different model.
		runMessageAccepted(msg)
		if e.replyWithError(p, msg.ReplyCtx, answer) == nil {
			session.backfillMu.Lock()
			markSeen(p, session, msg)
			session.backfillMu.Unlock()
		}
		return true
	case secretaryQueue:
		keepUserText(msg)
		e.withHeardContext(p, msg, session, interactiveKey)
		e.teamNoteTurn(msg, session)
		if g != nil {
			msg.TurnCtx, msg.TurnCtxQuery, msg.TurnCtxSender = true, userTextOf(msg), personKey(msg)
		}
		return false
	}
	busy := session.Busy()
	_, queuedRoom := p.(QueuedRoomPlatform)
	if g == nil || msg.IsPermissionResponse || (!busy && (ownerDM || (queuedRoom && msg.Guest))) {
		msg.burstDone = false // held while busy, released after the turn ended: nothing left to judge
		if !msg.IsPermissionResponse {
			if g == nil && !ownerDM && e.suppressUnaddressedGroup(p, msg) {
				// Not called here: only listened to. It goes into the same buffer the gate uses,
				// so the turn that calls this role later gets it (withCallContext).
				e.heard().bufferContext(interactiveKey, msg)
				return true
			}
			keepUserText(msg)
			if g == nil {
				// No routing model: the turn still gets what this role only listened to (user
				// 2026-11-26「关掉了就默认就不是全带入吗」). Same step as the gate path below.
				e.withHeardContext(p, msg, session, interactiveKey)
			}
			if g == nil && e.applyLocalGate(p, msg, session, interactiveKey) {
				return true
			}
			e.teamNoteTurn(msg, session)
			if g != nil {
				if ownerDM && !msg.Guest && e.isDMOwner(msg.UserID) && directPlanningRequest.MatchString(userTextOf(msg)) {
					msg.TurnCtx, msg.TurnCtxQuery, msg.TurnCtxSender = true, userTextOf(msg), personKey(msg)
				}
				// #1856/#2254: the owner-DM fast path with a gate installed also hands the message to
				// a turn; mark it seen so restart catch-up does not answer it again.
				if msg.MessageID != "" {
					markSeen(p, session, msg)
				}
				msg.Content = withLatestMark(msg.Content)
			}
		}
		return false
	}

	g.mu.Lock()
	holdKey := g.holdKey(interactiveKey, msg, busy)
	// Each task reply carries its own authenticated text and target. Combining
	// it with another message would invalidate that source before intake.
	if msg.burstDone || (e.next != nil && msg.nativeOrigin && nextReceiptReply(msg.ReplyCtx)) {
		msg.burstDone = false
	} else if h := g.held[holdKey]; h != nil {
		// Same burst: fold this message into the held one and wait a bit longer.
		// Each part is kept as it was for the gate (issue #184: "@sub do X" then "@lead watch it"
		// merged read as one message @-ing both), and the reply context keeps what any part says
		// about its trigger, as for a message injected into a running turn.
		if h.msg.gateParts == nil {
			h.msg.gateParts = []gatePart{{Content: userTextOf(h.msg), Mentioned: h.msg.Mentioned, FromBot: h.msg.FromBot}}
		}
		h.msg.gateParts = append(h.msg.gateParts, gatePart{Content: userTextOf(msg), Mentioned: msg.Mentioned, FromBot: msg.FromBot})
		if m, ok := p.(InjectedReplyMerger); ok {
			h.msg.ReplyCtx = m.MergeInjectedReply(h.msg.ReplyCtx, msg.ReplyCtx)
		}
		// Fold only the sender's own words: msg.Content already carries its own ambient chat,
		// which would otherwise appear once per message of the burst. bufferedText drops it
		// wherever a quote or note put it, the same rule the silent buffer uses.
		body := bufferedText(msg)
		// #215: a burst also mixes typed and spoken parts. Mark each voice part where it
		// sits, and the held message's own words the first time a part joins it, so the
		// voice note below never wraps typed text; voiceMarked stops that second mark.
		if h.msg.FromVoice && !h.msg.voiceMarked {
			h.msg.Content, h.msg.voiceMarked = withVoiceNoteBeforeUserText(h.msg.Content, h.msg), true
		}
		h.msg.Content = strings.TrimSpace(h.msg.Content + "\n" + withVoiceNote(body, msg.FromVoice))
		if h.msg.userTextSet || msg.userTextSet {
			h.msg.userText, h.msg.userTextSet = strings.TrimSpace(userTextOf(h.msg)+"\n"+userTextOf(msg)), true
		}
		h.msg.Images = append(h.msg.Images, msg.Images...)
		h.msg.Files = append(h.msg.Files, msg.Files...)
		h.msg.Mentioned = h.msg.Mentioned || msg.Mentioned
		h.msg.AddressedOther = h.msg.AddressedOther || msg.AddressedOther
		if msg.Folder != nil {
			h.msg.Folder = msg.Folder // the latest statement of the channel's folder
		}
		h.msg.SeenUpToID = msg.MessageID
		if h.silence && !g.silenceApplies(msg, busy) {
			// An @, an attachment or a command joined the silent burst: answer it on the normal
			// window instead of holding a message that now calls this bot until silence.
			h.silence = false
		}
		if h.silence {
			h.timer.Reset(g.holdFor(h, time.Now()))
		} else {
			h.timer.Reset(g.burstDelay(h.msg))
		}
		g.mu.Unlock()
		return true
	} else {
		// Busy or idle, the burst is collected the same way (burstWindow / attachmentHold above):
		// held only while idle, a busy bot judged "@别人 看这个" and its image one by one, and the
		// image alone — no text, no @ — was inserted into the lead's running turn (user 2026-10-23
		// 「我都艾特你了，他还在判断」; ~1.5s extra wait accepted).
		// A plain message from one person waits for that person to fall quiet instead
		// (gate_sender_silence, see silenceApplies), so three lines in a row become one turn.
		h := &heldMsg{msg: msg, firstAt: time.Now(), silence: g.silenceApplies(msg, busy), sender: personKey(msg)}
		window := g.holdWindow(msg)
		if h.silence {
			window = g.holdFor(h, h.firstAt)
		}
		if h.silence {
			slog.Info("gate: same-sender silent wait", "session", msg.SessionKey, "sender", personKey(msg),
				"window_ms", window.Milliseconds(), "max_ms", g.silenceMax.Milliseconds())
		}
		h.timer = time.AfterFunc(window, func() {
			g.mu.Lock()
			delete(g.held, holdKey)
			h.msg.burstDone = true
			g.mu.Unlock()
			e.releaseHeldMessage(p, h.msg)
		})
		g.held[holdKey] = h
		g.mu.Unlock()
		return true
	}
	bufferedVoice := append([]bool(nil), g.bufVoice[interactiveKey]...)
	buffered := append([]string(nil), g.buf[interactiveKey]...)
	gateBuffered := append([]string(nil), g.gbuf[interactiveKey]...)
	g.mu.Unlock()
	switch e.addresseeOf(p, msg) {
	case AddrOther:
		// Calls another bot or a person, not this role (judged on the whole burst): only context. It never reaches the
		// routing model, is never queued and gets no 📬 notice (addresseeOf, #1453).
		g.bufferContext(interactiveKey, msg)
		slog.Info("gate: message calls someone else; listening only", "session", msg.SessionKey, "project", e.name)
		noticeWorkspaceNonOwnerCall(e, p, msg)
		return true
	case AddrSelf:
		e.noteCalled(msg.SessionKey)
	}

	// #215: the buffer mixes what people typed with transcripts of what they said. Mark the
	// transcripts where they sit, so the newest message's own mark (below) does not claim the
	// typed buffer as speech and a transcript in the buffer is not handed over as typing.
	for i := range buffered {
		if i < len(bufferedVoice) && bufferedVoice[i] {
			buffered[i] = withBufferedVoiceNote(buffered[i])
		}
	}

	last, lastAge := lastReply(session)
	dec := g.decide(e.ctx, gateRequest{
		SessionKey: msg.SessionKey, Content: userTextOf(msg), Mentioned: msg.Mentioned, FromBot: msg.FromBot, Parts: msg.gateParts, Busy: busy,
		HasImages: len(msg.Images) > 0, HasFiles: len(msg.Files) > 0, Buffered: gateBuffered,
		LastReply: last, LastReplyAge: lastAge,
		Private:  !msg.FromBot && (msg.Direct || msg.PrivateRoom),
		NoInsert: busy && !(g.canInject() && canInjectFromSender(e, msg) && e.turnIdleFor(interactiveKey) < deadTurnAfter),
	})
	slog.Info("gate decision", "session", msg.SessionKey, "action", dec.Action, "busy", busy,
		"mentioned", msg.Mentioned, "buffered", len(buffered), "tier", dec.Tier, "reason", dec.Reason)
	if dec.Fallback && e.applyLocalStop(p, msg, session, interactiveKey) {
		// The gate could not judge (down, or no model): a person's "暂停" to this bot still stops
		// it, the same as with no gate configured, instead of being inserted as a plain remark.
		g.mu.Lock()
		g.dropBuffered(interactiveKey, len(buffered))
		g.mu.Unlock()
		return true
	}

	if ownerDM && (dec.Action == "silent" || dec.Action == "context") {
		// The owner's private chat is always addressed to this bot (see above): never drop it.
		dec.Action = "reply"
	}
	// Attachments can't be buffered as text; never silence them.
	if dec.Action == "silent" && (len(msg.Images) > 0 || len(msg.Files) > 0) {
		dec.Action = "insert"
	}
	if dec.Action == "context" {
		g.bufferContext(interactiveKey, msg)
		return true
	}
	if dec.Action == "silent" {
		if text := backlogTextFor(msg); text != "" {
			g.bufferVoice(interactiveKey, text, userTextOf(msg), msg.FromVoice && !msg.voiceMarked)
		}
		return true
	}
	e.teamNoteTurn(msg, session)

	if dec.Action == "abort" && msg.Guest {
		// #2186 二审: a guest cannot call off the owner's turn; their words queue as a reply.
		dec.Action = "reply"
	}
	if dec.Action == "abort" {
		// maomao fork: "stop / pause / do X instead" while busy must not wait for the turn to end.
		if busy && e.turnCancelKeepsQueue(interactiveKey) && e.turnIdleFor(interactiveKey) < deadTurnAfter {
			// Queued first, then cancelled (handleMessage → abortForQueuedFront): the cancelled turn's
			// drain answers this message next, restarting the process if required. Cancelling first and waiting for the lock lost it to
			// that drain, which ran a cron turn and an earlier message queued behind the turn first
			// (10-30: 「暂停」 answered third, 2 min later, after a "queued" notice).
			msg.abortFront = true
		} else if busy {
			noteTurnOutcome(e, interactiveKey, outcomeStopped(outcomeReasonGateAbort))
			if e.stopInteractiveSessionForAbort(interactiveKey) {
				e.replyNotice(p, msg.ReplyCtx, "⏹ 已打断当前这一轮")
				// Let the cancelled turn release the session (same wait as a recalled message),
				// so this message starts the new turn instead of queueing behind the old one.
				if e.waitForSessionLock(session, recalledStopLockWait) {
					session.UnlockWithoutUpdate()
				}
			}
			busy = session.Busy()
		}
		dec.Action = "reply"
	}

	if busy && g.canInject() && canInjectFromSender(e, msg) && !msg.abortFront {
		if idle := e.turnIdleFor(interactiveKey); idle >= deadTurnAfter {
			// maomao fork: don't pretend to deliver into a turn that has stopped moving.
			// The message stays in the channel; backfill hands it to the next turn
			// (so it must not be marked seen).
			// A bridge notice like ⏹ above, not a reply the turn produced: quiet chats (QQ groups)
			// log it instead of showing it. 2026-11-05 18:00 qq:g:1109769308 got this line although
			// the same engine already kept ⏰ and ↪ out of that group.
			e.replyNotice(p, msg.ReplyCtx, fmt.Sprintf("⚠️ 当前这一轮已经 %d 分钟没有动静，可能卡住了，这条没插进去；发 /new 可重置", int(idle.Minutes())))
			return true
		}
	}
	content := msg.Content
	if dec.Action == "reply" && !msg.FromBot {
		if msg.Mentioned {
			content = mentionedNote + "\n" + content
		} else {
			content = gateReplyNote + "\n" + content
		}
	}
	// #215: mark this message's own words here, before any buffered or backfilled history is
	// put above them: the mark is about this message only, and withVoiceNote on the assembled
	// prompt would call the typed history speech. voiceMarked tells the turn build and the
	// mid-turn injection below not to mark it a second time.
	if msg.FromVoice && !msg.voiceMarked {
		content, msg.voiceMarked = withVoiceNoteBeforeUserText(content, msg), true
	}
	content = e.withCallContext(p, msg, session, content, buffered)

	inject := content
	injected := injectFailed
	if strings.TrimSpace(inject) == "" {
		inject = "（补充附件，和刚才的消息是一起发的）"
	}
	if busy && g.canInject() && canInjectFromSender(e, msg) && !msg.abortFront {
		injected = injectOrHold(e, p, session, msg, interactiveKey, e.buildSenderPrompt(inject, msg.UserID, msg.UserName, msg.Platform, msg.SessionKey, msg.ChannelKey), msg.Images, msg.Files)
	}
	if injected != injectFailed {
		g.mu.Lock()
		g.dropBuffered(interactiveKey, len(buffered))
		g.mu.Unlock()
		e.noteInjectedMessage(interactiveKey, msg.MessageID)
		noteCarried(e, interactiveKey, msg.MessageID)
		e.noteCallerTurn(msg.SessionKey, msg.Platform, msg.UserID, msg.UserName, msg.ChannelKey, msg.FromBot, false, msg.inputTurn != nil, true)
		e.insertNotice(p, msg.ReplyCtx, insertReceipt(e, injected, "↪ 已插入"))
		return true
	}

	g.mu.Lock()
	g.dropBuffered(interactiveKey, len(buffered))
	g.mu.Unlock()
	if dec.Action == "insert" {
		content = insertNote + "\n" + content
	}
	if !busy {
		e.applyPendingSwitch(interactiveKey, msg.SessionKey) // the agent asked to switch during its last turn
		e.applyModelTier(p, msg, dec.Tier)
	}
	msg.TurnCtx, msg.TurnCtxQuery, msg.TurnCtxSender = true, userTextOf(msg), personKey(msg)
	keepUserText(msg) // board, progress card and team status show the user's words, not these notes
	msg.Content = content
	return false
}

// turnCancelKeepsQueue reports whether stopping interactiveKey's running turn keeps its queue
// (a turn cancelled in place, a close-and-resume, or a native /compact).
func (e *Engine) turnCancelKeepsQueue(interactiveKey string) bool {
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	compacting := e.nativeCompactions[interactiveKey] != nil
	e.interactiveMu.Unlock()
	if compacting {
		return true
	}
	if state == nil {
		return false
	}
	state.mu.Lock()
	ok := state.agentSession != nil
	state.mu.Unlock()
	return ok
}

// abortForQueuedFront cancels the running turn after msg (abortFront) was queued first, unless
// that turn ended meanwhile and its drain already started msg.
func (e *Engine) abortForQueuedFront(p Platform, msg *Message, interactiveKey string) {
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil {
		return
	}
	state.mu.Lock()
	started := msg.MessageID != "" && state.currentMessageID == msg.MessageID
	state.mu.Unlock()
	if started {
		return
	}
	state.noteOutcome(outcomeSuperseded(outcomeReasonNewMessage))
	if e.stopInteractiveSessionForAbort(interactiveKey) {
		e.replyNotice(p, msg.ReplyCtx, "⏹ 已打断当前这一轮")
	}
}

// bufferVoice is buffer with the entry's origin: a transcript that arrives while the bot is
// silent must still be marked as speech when it is finally handed to the next turn (#215).
// The mark goes on this entry, not on the whole assembled prompt: the buffer mixes typed and
// spoken messages, so one mark for the turn would call the typed ones speech.
func (g *gateRuntime) bufferVoice(interactiveKey, text, gateText string, fromVoice bool) {
	g.mu.Lock()
	b := append(g.buf[interactiveKey], text)
	gb := append(g.gbuf[interactiveKey], gateText)
	gv := append(g.bufVoice[interactiveKey], fromVoice)
	if len(b) > maxBuffered {
		b, gb, gv = b[len(b)-maxBuffered:], gb[len(gb)-maxBuffered:], gv[len(gv)-maxBuffered:]
	}
	g.buf[interactiveKey], g.gbuf[interactiveKey], g.bufVoice[interactiveKey] = b, gb, gv
	g.mu.Unlock()
}

// dropBuffered removes the first n buffered messages (delivered with this turn). Caller holds g.mu.
func (g *gateRuntime) dropBuffered(interactiveKey string, n int) {
	g.buf[interactiveKey] = g.buf[interactiveKey][min(n, len(g.buf[interactiveKey])):]
	g.gbuf[interactiveKey] = g.gbuf[interactiveKey][min(n, len(g.gbuf[interactiveKey])):]
	if vs := g.bufVoice[interactiveKey]; len(vs) > 0 {
		g.bufVoice[interactiveKey] = vs[min(n, len(vs)):]
	}
}

// bufferedText is what the gate files for a later turn. It keeps the sender label,
// platform-supplied quote context and media notes, but drops this message's bridge control
// head: otherwise every buffered entry repeats the message-ID line and the native-reply
// instructions, burying the attribution the model needs (2026-11-26). The ambient group
// log is dropped too, because the turn that finally answers brings its own.
func bufferedText(msg *Message) string {
	text := strings.TrimSpace(msg.Content)
	if identity := chatIdentityBlock(msg); identity != "" {
		text = strings.ReplaceAll(text, identity+"\n", "")
		text = strings.ReplaceAll(text, identity, "")
	}
	if strings.Contains(text, "[Message IDs:") {
		lines := strings.Split(text, "\n")
		kept := lines[:0]
		for _, line := range lines {
			if !strings.HasPrefix(strings.TrimSpace(line), "[Message IDs:") {
				kept = append(kept, line)
			}
		}
		text = strings.Join(kept, "\n")
	}
	text = strings.ReplaceAll(text, nativeQuotedReplyInstructions+"\n", "")
	text = strings.ReplaceAll(text, nativeQuotedReplyInstructions, "")
	text = strings.TrimSpace(text)
	return stripAmbientChat(text, msg.AmbientChat)
}

func stripAmbientChat(text, ambient string) string {
	ambient = strings.TrimSpace(ambient)
	if ambient == "" {
		return text
	}
	if strings.HasPrefix(text, ambient) {
		return strings.TrimSpace(strings.TrimPrefix(text, ambient))
	}
	if i := strings.Index(text, ambient); i >= 0 {
		// An older path could put another block (e.g. a quote) before the ambient chat;
		// strip it there too so callers never keep a duplicate or stale copy.
		return strings.TrimSpace(text[:i] + text[i+len(ambient):])
	}
	return text
}

// withBufferedVoiceNote marks the spoken part of one buffered backlog entry. The
// backlog attribution header is metadata, so the note goes under it, immediately above
// the speaker's words; otherwise the voice mark looks like it belongs to the header and
// the transcript itself reads as typed text (#215).
func withBufferedVoiceNote(entry string) string {
	if head, rest, ok := strings.Cut(entry, "\n"); ok && strings.HasPrefix(head, "[backlog-message ") {
		return head + "\n" + voiceNoteMark + "\n" + rest
	}
	return withVoiceNote(entry, true)
}

// withVoiceNoteBeforeUserText places the voice note immediately above this message's own
// words. msg.Content already carries bridge control blocks by the time the gate marks it;
// wrapping the whole decorated content would leave the note above those blocks instead of
// above the transcript (#215).
func withVoiceNoteBeforeUserText(content string, msg *Message) string {
	body := strings.TrimSpace(senderText(msg, userTextOf(msg)))
	if body == "" {
		body = strings.TrimSpace(userTextOf(msg))
	}
	if body != "" {
		if i := strings.LastIndex(content, body); i >= 0 {
			return strings.TrimRight(content[:i], "\n") + "\n" + voiceNoteMark + "\n" + content[i:]
		}
	}
	return withVoiceNote(content, true)
}

// backlogText is bufferedText plus the attribution a later turn needs to answer the
// original speaker rather than appear to answer the message that happened to wake the bot.
func backlogText(msg *Message) string {
	text := bufferedText(msg)
	if text == "" {
		return text
	}
	var attrs []string
	if msg.MessageID != "" {
		attrs = append(attrs, "message_id="+msg.MessageID)
	}
	if msg.UserID != "" {
		attrs = append(attrs, "sender_id="+msg.UserID)
	}
	if msg.UserName != "" {
		safeName := strings.NewReplacer(`"`, `'`, "\n", " ", "\r", "").Replace(msg.UserName)
		attrs = append(attrs, fmt.Sprintf("sender_name=%q", safeName))
	}
	if len(attrs) == 0 {
		return text
	}
	return "[backlog-message " + strings.Join(attrs, " ") + "]\n" + text
}

// backlogTextFor keeps teammate-bot context in its existing structured quote form;
// human backlog gets the quote-target attribution header.
func backlogTextFor(msg *Message) string {
	if msg.FromBot {
		return bufferedText(msg)
	}
	return backlogText(msg)
}

// bufferContext buffers msg as listen-only context; attachments become a note.
func (g *gateRuntime) bufferContext(interactiveKey string, msg *Message) {
	text, gateText := backlogTextFor(msg), userTextOf(msg)
	if n := len(msg.Images) + len(msg.Files); n > 0 {
		note := fmt.Sprintf("（附了 %d 个图片/文件）", n)
		text, gateText = strings.TrimSpace(text+note), strings.TrimSpace(gateText+note)
	}
	if text != "" {
		if msg.FromBot {
			// Keep authorship even when sender-header injection is disabled. JSON
			// quoting prevents embedded newlines from looking like new metadata.
			author := msg.UserName
			if author == "" {
				author = msg.UserID
			}
			if author == "" {
				author = "unidentified teammate"
			}
			quoted, _ := json.Marshal(struct {
				Author  string `json:"author"`
				Content string `json:"content"`
			}{Author: author, Content: text})
			text = "[Quoted teammate message]\n" + string(quoted)
		}
		g.bufferVoice(interactiveKey, text, gateText, msg.FromVoice && !msg.voiceMarked)
	}
}

// injectIntoRunningTurn writes text (and any attachments) to the live agent's stdin while a
// turn is in flight; covers "text first, image 300ms later" splits too.
// Claude Code folds it into the current turn (one result), exactly like typing mid-turn.
func (e *Engine) injectIntoRunningTurn(interactiveKey, content string, replyCtx any, images []ImageAttachment, files []FileAttachment) bool {
	return injectInto(e, nil, interactiveKey, preTurnInput{content: content, replyCtx: replyCtx, images: images, files: files}) != injectFailed
}

// injectInto is injectIntoRunningTurn. For a person's message (in.msg), a turn that has taken the session but
// not sent its first prompt yet (opening a new session, sealing the old one, starting the CLI) holds it for that
// prompt (#2711, preturn.go): the backend has no turn to take it. A bridge note is not held: if that turn ended
// unsent there would be no message to queue, and its caller already handles a refusal.
func injectInto(e *Engine, s *Session, interactiveKey string, in preTurnInput) injectResult {
	result, _ := injectWithReceipt(e, s, interactiveKey, in)
	return result
}

// ErrMidTurnUnconfirmed marks a written input whose acknowledgement was lost.
var ErrMidTurnUnconfirmed = errors.New("mid-turn delivery unconfirmed")

// ErrMidTurnTurnEnding marks an expected race where the running turn already
// entered its closing phase before mid-turn input was accepted, so the bridge
// should quietly queue the message for the next turn.
var ErrMidTurnTurnEnding = errors.New("mid-turn input rejected: turn is ending")

func injectWithReceipt(e *Engine, s *Session, interactiveKey string, in preTurnInput) (injectResult, error) {
	if in.msg == nil || s == nil {
		// fall through to the running turn
	} else if held, fresh := holdForStartingTurn(s, interactiveKey, in); held {
		if fresh {
			return injectHeldFresh, nil
		}
		return injectHeld, nil
	}
	content, replyCtx, images, files := in.content, in.replyCtx, in.images, in.files
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil {
		return injectFailed, nil
	}
	state.mu.Lock()
	as := state.agentSession
	localInput := state.localInputOnly != nil
	cancelled := state.turnCancelled
	statePlatform := state.platform
	state.mu.Unlock()
	// A local voice turn answers only its own input; queue the message instead.
	// maomao fork: a cancelled turn that has not ended yet (gate abort waited recalledStopLockWait
	// in vain) must not take the message either: it would be lost or answered by another turn.
	// Queued, it is answered by the next turn once the cancelled one ends.
	if as == nil || !as.Alive() || localInput || cancelled {
		return injectFailed, nil
	}
	platform := in.platform
	if platform == nil {
		platform = statePlatform
	}
	var auth *AuthorizationTurn
	if in.msg != nil {
		auth = in.msg.authorization
	}
	var token string
	if _, ok := as.(MidTurnUndeliveredDrainer); ok {
		token = fmt.Sprintf("mt-%d", midTurnTokenSeq.Add(1))
	}
	// The injected message becomes part of this turn's input, so the turn's final answer must also
	// carry what its reply context says about the trigger (InjectedReplyMerger, e.g. the lead
	// dispatched it). Recorded before Send: the agent may finish the turn as soon as it reads it.
	rec := &injectedReply{
		ctx:           replyCtx,
		token:         token,
		platform:      platform,
		authorization: auth,
		human:         isHumanMidTurnInput(in.msg),
		internal:      in.msg == nil,
	}
	state.mu.Lock()
	state.injectedReplyCtxs = append(state.injectedReplyCtxs, rec)
	if token != "" {
		state.midTurnSent = append(state.midTurnSent, rec)
	}
	state.mu.Unlock()
	send := as.Send
	if m, ok := as.(MidTurnSender); ok {
		send = m.SendMidTurn // never starts a turn of its own (a blocking Send would)
	}
	// The running turn's context already has the standing blocks (inject.go).
	if err := send(content, token, images, files); err != nil {
		if errors.Is(err, ErrMidTurnTurnEnding) {
			slog.Debug("gate: mid-turn inject skipped because turn is ending; queueing", "error", err)
		} else {
			slog.Warn("gate: mid-turn inject failed", "error", err)
		}
		state.mu.Lock()
		state.injectedReplyCtxs = withoutInjectedReply(state.injectedReplyCtxs, rec)
		state.midTurnSent = withoutInjectedReply(state.midTurnSent, rec)
		state.mu.Unlock()
		return injectFailed, err
	}
	slog.Info("gate: injected into running turn", "interactive_key", interactiveKey, "len", len(content))
	go e.releaseForegroundSubTask(interactiveKey, state, as, replyCtx)
	return injectSent, nil
}

// releaseForegroundSubTask keeps a message injected into a running turn from waiting behind a
// foreground sub-agent. The CLI hands an injected message to the model only between tool calls,
// and a foreground sub-agent is one tool call that can last many minutes (2026-11-11: 20 minutes,
// the person saw 「↪ 已插入」 and nothing else). The sub-agent is moved to the background: it
// keeps working, the turn reads the message at once. A backend that cannot move it gets a notice
// that says what the turn is waiting for, so the person is not left with a bare receipt.
func (e *Engine) releaseForegroundSubTask(interactiveKey string, state *interactiveState, as AgentSession, replyCtx any) {
	r, ok := as.(SubTaskReporter)
	if !ok {
		return
	}
	t, ok := foregroundSubTask(r)
	if !ok {
		return
	}
	err := errors.New("backend cannot move a sub-agent to the background")
	if b, ok := as.(SubTaskBackgrounder); ok {
		err = b.BackgroundSubTask(t.ID)
	}
	if err == nil {
		slog.Info("gate: foreground sub-agent moved to the background for an injected message",
			"interactive_key", interactiveKey, "sub_task", t.ID, "description", t.Description, "ran", time.Since(t.StartedAt).Round(time.Second))
		return
	}
	slog.Warn("gate: injected message waits behind a foreground sub-agent", "interactive_key", interactiveKey,
		"sub_task", t.ID, "description", t.Description, "error", err)
	state.mu.Lock()
	p := state.platform
	state.mu.Unlock()
	if p == nil {
		return
	}
	e.replyNotice(p, replyCtx, subAgentBlocksNotice(e.i18n.IsZhLike(), t, time.Since(t.StartedAt)))
}

// MidTurnSender is an AgentSession whose ordinary Send runs a whole turn (ACP); injection uses
// SendMidTurn, which joins the running turn or fails so the message is queued.
type MidTurnSender interface {
	SendMidTurn(prompt string, messageID string, images []ImageAttachment, files []FileAttachment) error
}

// canInject reports whether a busy message may be injected into the running turn.
func (g *gateState) canInject() bool { return injectAllowed(g.inject, g.injectDyn) }

// injectAllowed combines the two results of midTurnInjectCaps.
func injectAllowed(inject bool, injectDyn func() bool) bool {
	return inject || (injectDyn != nil && injectDyn())
}

// canInjectInto reports whether a message may be folded into the running turn of interactiveKey:
// agent folds mid-turn input into its turn (midTurnInjectCaps), and the turn has not been idle for
// deadTurnAfter (a stuck turn would swallow it). If not, the caller queues the message instead.
func (e *Engine) canInjectInto(agent Agent, interactiveKey string) bool {
	return injectAllowed(midTurnInjectCaps(agent)) && e.turnIdleFor(interactiveKey) < deadTurnAfter
}

// canInjectFromSender keeps a running turn owned by one sender from absorbing a different sender's message.
// Without a recorded caller, preserve the existing injection behavior for startup and legacy turns.
func canInjectFromSender(e *Engine, msg *Message) bool {
	if msg == nil {
		return false
	}
	current, ok := e.callerTurnOf(msg.SessionKey)
	if !ok {
		return true
	}
	return current.userID == msg.UserID && (current.kind == CallerBot) == msg.FromBot
}

var midTurnTokenSeq atomic.Uint64

// injectedReply is one message injected into the running turn (interactiveState.injectedReplyCtxs);
// a pointer so a failed Send removes exactly its own entry.
type injectedReply struct {
	ctx              any
	cardBoundaryRead bool // guarded by interactiveState.mu
	token            string
	platform         Platform
	authorization    *AuthorizationTurn
	human            bool
	internal         bool // a timer or bridge note: nobody was told 「已插入」, nobody can resend it
}

// withoutInjectedReply returns replies without rec, in a new array: a settled turn may still
// read the old one.
func withoutInjectedReply(replies []*injectedReply, rec *injectedReply) []*injectedReply {
	for i, r := range replies {
		if r == rec {
			return append(replies[:i:i], replies[i+1:]...)
		}
	}
	return replies
}

func isHumanMidTurnInput(msg *Message) bool {
	return msg != nil && !msg.FromBot && !scheduledTurnUser(msg.UserID)
}

func hasHumanInjectedReply(replies []*injectedReply) bool {
	for _, r := range replies {
		if r != nil && r.human {
			return true
		}
	}
	return false
}

// notifyUndeliveredMidTurnMessages checks whether a closed agent session left any
// accepted mid-turn messages unread and notifies each sender on their original reply
// context so an acknowledged mid-turn insert never vanishes silently.
func notifyUndeliveredMidTurnMessages(e *Engine, state *interactiveState, as AgentSession) {
	if e == nil || state == nil || as == nil {
		return
	}
	drainer, ok := as.(MidTurnUndeliveredDrainer)
	if !ok {
		return
	}
	ids := drainer.DrainUndeliveredMidTurn()
	if len(ids) == 0 {
		return
	}
	if e.isStoppingForJournal() {
		slog.Info("mid-turn undelivered notice skipped during shutdown", "count", len(ids))
		return
	}
	state.mu.Lock()
	byToken := make(map[string]*injectedReply, len(state.midTurnSent))
	for _, r := range state.midTurnSent {
		byToken[r.token] = r
	}
	state.midTurnSent = nil // the process is closed: everything else was read
	state.mu.Unlock()
	text := e.i18n.T(MsgMidTurnUndelivered)
	for _, id := range ids {
		r := byToken[id]
		if r == nil || r.internal || r.platform == nil {
			slog.Warn("mid-turn input undelivered, no sender to notify", "token", id)
			continue
		}
		ctx, err := e.turnOutputContext(r.authorization)
		if err != nil {
			slog.Warn("mid-turn undelivered notice not sent", "token", id, "error", err)
			continue
		}
		if !e.errorKeptOutOfChat(r.platform, r.ctx, text) {
			_ = e.sendWithErrorContext(ctx, r.platform, r.ctx, text)
		}
	}
}

// deadTurnAfter is how long a running turn may go without agent events before
// mid-turn inserts are refused (matches the stuck-turn watchdog).
var deadTurnAfter = 10 * time.Minute

// turnIdleFor returns how long the running turn of interactiveKey has had no agent event.
func (e *Engine) turnIdleFor(interactiveKey string) time.Duration {
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil {
		return 0
	}
	last := state.lastEventAt.Load()
	if last == 0 {
		return 0
	}
	return time.Since(time.Unix(0, last))
}

// botErrorLine matches a cc-connect error line (❌/⚠️) opening the text or opening a teammate's
// post. A teammate's message reaches core as "【name】text" (discord holdBotMessage, rh/cloudweb.py
// on_new), and a Discord burst of its posts is joined with blank lines, each with its own prefix
// (issue #184: the bare prefix check never matched, so no error ever reached the lead).
var botErrorLine = regexp.MustCompile(`^\s*(?:❌|⚠️)|(?m)^\s*【[^】\n]*】\s*(?:❌|⚠️)`)

// isBotErrorNotice reports whether a teammate message is an error report.
func isBotErrorNotice(text string) bool {
	return botErrorLine.MatchString(text)
}

// ---- maomao fork: middle and long context layers (served by the gate process) ----

var memoryComparisonQuestion = regexp.MustCompile(`^(?:外部(?:平台|系统|产品)|其他(?:平台|系统|产品)|别人?家|对方|他们|竞品)的?` +
	`((?:个性化|定制|智能|精准|内容|记忆|资料|兴趣|用户|信息|偏好|文章|帖子|话题)*(?:推荐|推送|画像|记忆检索|记忆排序|记忆反馈)|` +
	`(?:按|根据|基于)(?:用户|个人)?(?:兴趣|偏好|话题|喜好)(?:给(?:人|用户|读者|助手))?(?:选|挑|筛选|挑选|推荐|推送)(?:帖(?:子)?|文章|内容|资料|信息|记忆))` +
	`[，,]?(?:跟|和|与|比起|相比)(?:我们|咱们|本方|我方)(?:这边)?(?:相?比)?[，,]?(?:(?:有啥|有什么|有何|有哪些)?(?:区别|差别|不同|不一样|差距)|(?:还)?差(?:啥|什么|多少|在哪(?:里)?))[呢啊吗]?[?？]?$`)

var comparisonProgress = regexp.MustCompile(`^#[1-9][0-9]{0,17} (?:调研/核查|事项)(?:已结束|在办|已交回|待办)$`)

type memoryComparison struct {
	Source    string   `json:"source"`
	EveryTurn *bool    `json:"every_turn"`
	Profiles  bool     `json:"profiles"`
	Votes     bool     `json:"votes"`
	Night     bool     `json:"night"`
	Ranking   bool     `json:"ranking"`
	Progress  []string `json:"progress"`
}

func (facts memoryComparison) answer(topic string) string {
	if facts.Source != "memory_runtime_v1" || facts.EveryTurn == nil || len(facts.Progress) > 2 ||
		(strings.HasSuffix(topic, "画像") && !facts.Profiles) || (topic == "记忆排序" && !facts.Ranking) ||
		(topic == "记忆反馈" && !facts.Votes) {
		return ""
	}
	when := "会话开场或换话题时"
	if *facts.EveryTurn {
		when = "每轮对话中"
	}
	lines := []string{"对方（按你的描述）「" + topic + "」。未说明的对象、时机和反馈未知，实际实现未核实。",
		"本方（当前记忆配置）" + when + "按话题给助手选资料。新内容发布时是否实时推给用户，尚未核实。"}
	if facts.Profiles {
		lines = append(lines, "画像按本人原话夜间重写，按发言人给助手参考，同一会话同版只推一次。")
	}
	if facts.Votes {
		night := "夜间结算启用未核实。"
		if facts.Night {
			night = "已配置夜间结算。"
		}
		lines = append(lines, "按引用后用户下一句是否纠正给被引用的记忆计分，自报引用不算赞。"+night)
	}
	if facts.Ranking {
		lines = append(lines, "得分影响后续排序，低分记忆折叠沉底、不删。")
	}
	if len(facts.Progress) > 0 {
		for _, item := range facts.Progress {
			if !comparisonProgress.MatchString(item) {
				return ""
			}
		}
		lines = append(lines, "本方任务板 "+strings.Join(facts.Progress, "，")+"。相关功能的实现、启用和实测仍待核实。")
	}
	return strings.Join(lines, "\n")
}

var directPlanningRequest = regexp.MustCompile(`派活|派工|派给|交给工作区|(?:安排|让).{0,12}(?:开发|实现|改造|接入|做)|架构|机制|方案|怎么设计|新增|重构|改造|有没有现成|已有的复用`)

func directComparison(e *Engine, msg *Message) string {
	gate := e.gate.Load()
	if gate == nil || !msg.Direct || msg.SessionKey == "" || msg.GroupChat || msg.FromBot || msg.Guest || !e.isDMOwner(msg.UserID) ||
		msg.AddressedElsewhere || msg.AddressedOther || msg.AutomatedNotice || msg.nativeCommand || msg.IsPermissionResponse ||
		msg.inputTurn != nil || msg.externalInput != nil || msg.authorization != nil || msg.TaskForum != nil || msg.Reference != nil ||
		msg.FromVoice || msg.Audio != nil || msg.Location != nil || len(msg.Images)+len(msg.Files)+len(msg.gateParts) != 0 ||
		msg.ExtraContent != "" || msg.Recalled || msg.freshRetried || msg.resumedFrom != "" || turnTriggerOf(msg) != TurnTriggerUser {
		return ""
	}
	text := userTextOf(msg)
	if len(text) > 240 || (msg.Content != text && msg.Content != withLatestMark(text)) {
		return ""
	}
	match := memoryComparisonQuestion.FindStringSubmatch(strings.Trim(text, " \t"))
	if match == nil || e.isChatDenied(msg.SessionKey, nil) || e.isTeamWorkspaceChat(msg.SessionKey) {
		return ""
	}
	ctx, cancel := context.WithTimeout(e.ctx, 2*time.Second)
	defer cancel()
	var result struct {
		Facts memoryComparison `json:"memory_comparison"`
	}
	req := map[string]string{"comparison_only": "1", "key": msg.SessionKey, "bot": gate.bot(), "trigger": TurnTriggerUser, "text": match[1]}
	if err := gate.post(ctx, "/context", req, &result); err != nil {
		slog.Warn("gate: comparison lookup failed", "error", err)
		return ""
	}
	return result.Facts.answer(match[1])
}

type gateContextResponse struct {
	Wiki []struct {
		Path string `json:"path"`
		Desc string `json:"desc"`
	} `json:"wiki"`
	// Notice: lines for the people in this chat, not the agent (ctxsvc: the decision block went over
	// its warn line and was still sent whole, #2065). Posted like the house-rules notice (#2271).
	Notice []string `json:"notice"`
}

// bot returns the gate URL's ?bot= value ("" for the main bot). Every team's lead has a gate_url
// without one; the lead of a team that is not the local gate's main one is known by its project name.
func (g *gateState) bot() string {
	if u, err := url.Parse(g.url); err == nil && u.Query().Get("bot") != "" {
		return u.Query().Get("bot")
	}
	if subs := gateSubs.Load(); subs != nil && (*subs)[g.project] && isWizardGateURL(g.url) {
		return g.project
	}
	return ""
}

// liveURL: gate_url, with a wizard-written local gate URL pointed at the gate port in use now
// (the supervisor moves it when another install's gate holds the port: core/gate_proc.go step).
func (g *gateState) liveURL() string {
	if !isWizardGateURL(g.url) {
		return g.url
	}
	rest := strings.TrimPrefix(g.url, "http://127.0.0.1:")
	live := "http://" + localGateAddr() + rest[strings.Index(rest, "/"):]
	if bot := g.bot(); bot != "" && leadGateURL(live) {
		live += "?bot=" + url.QueryEscape(bot)
	}
	return live
}

// endpoint returns the gate URL with its path replaced (query dropped).
func (g *gateState) endpoint(path string) string {
	base := g.liveURL()
	if i := strings.Index(base, "?"); i >= 0 {
		base = base[:i]
	}
	if i := strings.LastIndex(base, "/"); i > len("http://") {
		base = base[:i]
	}
	return base + path
}

func (g *gateState) post(ctx context.Context, path string, req any, out any) error {
	body, _ := json.Marshal(req)
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint(path), bytes.NewReader(body))
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// turnContext returns the wiki pages matching this message as a block to put
// before it ("" when the gate has nothing or is down). The gate drops what it
// already pushed into this agent context (by entry id, per epoch); the bridge
// only names the context (turnEpoch) and does not parse the entries.
// sender: personKey of this turn's message ("" = no person: cron, timer, relay); ctxsvc pushes that person's
// 懂你 page and no one else's (#1160).
// trigger: what started this turn (turnTriggerOf: user, cron, timer, heartbeat, workspace, relay). ctxsvc skips the
// by-the-words wiki search on cron/timer/heartbeat turns that carry no task (2026-12-08); sender "" alone cannot say
// that, it is also empty for handoffs, relays and system messages.
func (e *Engine) turnContext(session *Session, sessionKey, text, sender, trigger string, envelopes ...*turnEnvelope) string {
	if e.isChatDenied(sessionKey, nil) {
		return ""
	}
	g := e.gate.Load()
	if g == nil {
		return ""
	}
	// 4s: ctxsvc.CONTEXT_BUDGET (3.5s) plus margin. Since the 11-26 4B reranker the opening-turn search block needs
	// 1.2-2.2s+, so the old 2s/1.5s pair dropped over half of those blocks (12-03: 84 of 152). Keep the two in step.
	ctx, cancel := context.WithTimeout(e.ctx, 4*time.Second)
	defer cancel()
	var out gateContextResponse
	// bot: the gate_url's ?bot= (a sub); ctxsvc then searches her own wiki first (maomao fork, 2026-10-20)
	req := map[string]string{"key": sessionKey, "text": text, "bot": g.bot(), "epoch": turnEpoch(session), "sender": sender, "trigger": trigger}
	session.UpdateTurnCtx(func(t *TurnCtxSent) {
		if t.delivery != nil {
			req["private_delivery"] = "full"
			if t.delivery.privateReuse {
				req["private_delivery"] = "delta"
			}
			if e.team != nil && e.dataDir != "" {
				req["task_source"] = "workspace"
			}
			req["delivery"] = "full"
			if t.delivery.reuse {
				req["delivery"] = "delta"
			}
		}
		if t.Continued {
			req["continued"] = "1"
		}
	})
	if err := g.post(ctx, "/context", req, &out); err != nil {
		session.UpdateTurnCtx(func(sent *TurnCtxSent) {
			if sent.Epoch == req["epoch"] {
				sent.Epoch = ""
			}
		})
		slog.Warn("gate: context fetch failed", "session", sessionKey, "error", err)
		return ""
	}
	if len(out.Notice) > 0 {
		text := strings.Join(out.Notice, "\n")
		go func() {
			if err := e.sendNoticeOrOwnerDM(sessionKey, text); err != nil {
				slog.Error("gate: context notice not sent", "session", sessionKey, "error", err, "notice", text)
			}
		}()
	}
	var wiki []string
	for _, w := range out.Wiki {
		// The context service returns standing team material alongside search results.
		if len(envelopes) > 0 && envelopes[0].chat && (strings.HasPrefix(w.Path, "【主角色") ||
			strings.HasPrefix(w.Path, "【任务板 ") || strings.HasPrefix(w.Path, "【常驻做法") ||
			strings.HasPrefix(w.Path, "【今天别的频道") || strings.HasPrefix(w.Path, "【记忆能力")) {
			continue
		}
		if req["task_source"] == "workspace" && strings.HasPrefix(w.Path, "【任务板 ") {
			continue
		}
		if strings.HasPrefix(w.Path, "【懂你 ") || strings.HasPrefix(w.Path, "【个人资料已失效】") {
			if len(envelopes) > 0 && (sender != "" || strings.HasPrefix(w.Path, "【个人资料已失效】")) {
				envelopes[0].add("profile", w.Path+" — "+w.Desc)
				owner := ""
				if strings.HasPrefix(w.Path, "【懂你 ") {
					owner = sealAheadHash(sender)
				}
				session.takeOnce("profile_sender", owner)
			}
			continue
		}
		wiki = append(wiki, "\n- "+w.Path+" — "+w.Desc)
	}
	if len(wiki) == 0 {
		return ""
	}
	return "（可能相关的 wiki 页，需要时去读）" + strings.Join(wiki, "")
}

// turnEpoch is this agent context's name for the gate's push dedup: made on first use and
// dropped with TurnCtx (/new, switched conversation, compaction), so a new context gets a new one.
// Whether that context also opens a conversation is TurnCtxSent.Continued.
func turnEpoch(session *Session) string {
	var ep string
	session.UpdateTurnCtx(func(t *TurnCtxSent) {
		if t.Epoch == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			t.Epoch = hex.EncodeToString(b)
		}
		ep = t.Epoch
	})
	return ep
}

// withTurnBlocksRef also puts the background of the work a reply quotes (ref, reply_task.go)
// right before the message, once per agent context.
func (e *Engine) withTurnBlocksRef(session *Session, sessionKey, query, sender, trigger, content string, turnCtx bool, ref *MessageReference, inputs ...turnEnvelope) string {
	var envelope turnEnvelope
	if len(inputs) > 0 {
		envelope = inputs[0]
	}
	// Every block goes through here: events pass (injectEvents), everything else is once per agent
	// context or in the short per-turn list (injectBlock, inject.go).
	add := func(name, c string) {
		if _, event := injectEvents[name]; !event {
			c = e.injectBlock(session, name, c)
		}
		if c == "" {
			return
		}
		envelope.add(name, c)
	}
	add("reply_task", e.replyTaskBlock(session, ref))
	taskTurn := !envelope.chat
	checkpoint := ""
	if taskTurn {
		if ref != nil && ref.task != nil && !ref.task.unsure && ref.task.board > 0 {
			query += fmt.Sprintf(" #%d", ref.task.board)
		}
		checkpoint = taskCheckpointBlock(e, session, sessionKey, query, ref)
		add("task_checkpoint", checkpoint)
		taskQuery := query
		if ref != nil && ref.OwnMessageURL != "" {
			taskQuery = strings.TrimPrefix(taskQuery, ref.Full)
		}
		add("task_state", (workspaceStateChecker{e}).taskSnapshot(session, sessionKey, taskQuery))
	}
	add("outbound", session.takeOutboundContext())
	add("lead_handoff", e.leadHandoffBlock(session, sessionKey))
	add("handoff", handoffWithBudget(e, session, sessionKey, checkpoint != "", taskTurn, envelope.remaining(session), content))
	ws := e.isTeamWorkspaceChat(sessionKey)
	if taskTurn || envelope.recall {
		add("memory", e.memoryBlock(session))
		if !ws {
			add("life_page", e.lifePageBlock())
		}
	}
	if taskTurn {
		if !ws {
			add("member", e.memberBlock(session))
		}
		add("approved", e.deliverApprovedBlock(session, sessionKey))
		add(teamQuotaBlockName, teamQuotaBlock(e, session))
	}
	add("handoff_note", handoffNotePrompt(session, e.i18n))
	if turnCtx {
		if taskTurn || envelope.recall {
			add("turn_ctx", e.turnContext(session, sessionKey, query, sender, trigger, &envelope))
		}
		if taskTurn && !ws {
			add("team", e.teamBlock(session, sessionKey))
		}
		add("interrupted", session.takeInterrupted())
	}
	// A plain turn skips /context, so the gate cannot retract a previous
	// speaker's profile. Keep the marker in Once so failed sends roll it back.
	var owner string
	session.UpdateTurnCtx(func(sent *TurnCtxSent) { owner = sent.Once["profile_sender"] })
	if owner != "" && owner != sealAheadHash(sender) && session.takeOnce("profile_sender", "") {
		envelope.add("profile", "【个人资料已失效】发送人已变更，不沿用前一人的资料。")
	}
	return envelope.render(e, session, sessionKey, content)
}

// teamBlock returns the teammate status once per agent context (maomao fork; #1903: not again
// when it changes, the lead looks at the board for the latest).
func (e *Engine) teamBlock(session *Session, sessionKey string) string {
	if !e.isTeamLead() {
		return ""
	}
	sum, _ := e.teamSummary(sessionKey)
	if sum == "" {
		sum = "（队友状态，系统自动附上，不用回应）\n现在都没有在忙或刚做完的事"
	}
	return sum + "\n（只在会话第一轮附；之后要看最新进度跑 board）" // once: withTurnBlocksRef → injectBlock
}
