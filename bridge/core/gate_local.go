package core

// Built-in busy rules, used when no gate service is configured (gate_url empty) and gate_local is
// on (the default). Source: user 2026-10-23 「默认打开」, after asking whether stop and mid-turn
// insertion work for people who install from the repo without the Python gate and its model.
//
// Only a busy session and a human message that calls the bot (an @, a reply to it, or a DM) are
// affected:
//   - the message is just a stop word → the running turn is cancelled (same path as the gate's
//     "abort") and the stop word itself starts no new turn;
//   - an explicit stop-and-redirect → cancel the running turn, then start the replacement task;
//   - anything else → written into the running turn (same path as the gate's busy "reply"), when
//     the agent supports mid-turn input.
// Everything else (idle sessions, messages that don't call the bot, agents without mid-turn input,
// a refused injection, a turn idle for deadTurnAfter) keeps the upstream path: a normal turn or the
// busy queue. A stop word with nothing to cancel is answered like /stop and dropped.
// A stop word that calls no bot (no @, no reply, no DM) is not handled here: handleMessage treats
// it like "/stop all", so every bot in the channel stops (stop_all.go isUnaddressedStop).
//
// "Calls the bot" comes from the platform: Message.Mentioned (an @ or a reply to the bot) and
// Message.Direct (a private chat). Set by discord, telegram, cloud-web, feishu, slack
// (both), wecom (Direct only) and qq, qqbot (both: an @ or a reply to the bot in a
// group, a DM for Direct).

import (
	"log/slog"
	"regexp"
	"strings"
)

// localStopWords are whole messages that cancel the running turn.
// Source: 自定（橘，2026-10-23，用户未给词表）: 「暂停」「停一下」「别做了」 plus English stop / pause.
// The exact single-character stop comes from the owner-DM replay acceptance case (2026-10-25).
var localStopWords = map[string]bool{
	"停":     true,
	"暂停":    true,
	"停一下":   true,
	"别做了":   true,
	"stop":  true,
	"pause": true,
}

var (
	// "[replying to X: …]\n" prepended by the Discord adapter (applyReferencedMessage).
	localReplyPrefix = "[replying to "
	// Explicit cancellation followed by a nonempty replacement task.
	localRedirectRe = regexp.MustCompile(`^(?:先)?别做(?:这个|了)[，,、；;]?\s*改(?:做|成)\s*\S`)
	// The "@name(你)" label the Discord adapter leaves for this bot's own @ (labelSelfMention);
	// the name may contain spaces. Other people's mentions (<@id>, @everyone, @name) are kept, so
	// "@彩虹猫 暂停" in a reply to this bot is not a stop for this bot.
	localSelfMentionRe = regexp.MustCompile(`@[^@\n]+?\(你\)`)
)

// localGateText removes adapter reply context, self mentions and surrounding punctuation.
// Mentions of other recipients remain so they cannot match a local control instruction.
func localGateText(text string) string {
	if strings.HasPrefix(text, localReplyPrefix) {
		i := strings.LastIndex(text, "]\n")
		if i < 0 {
			return ""
		}
		text = text[i+2:]
	}
	text = localSelfMentionRe.ReplaceAllString(text, " ")
	text = strings.TrimFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '　' ||
			strings.ContainsRune("。.!！~～、,，…", r)
	})
	return text
}

func isLocalStopWord(text string) bool {
	return localStopWords[strings.ToLower(localGateText(text))]
}

func isLocalRedirect(text string) bool {
	return localRedirectRe.MatchString(localGateText(text))
}

// SetGateLocal turns the built-in busy rules on or off; they only apply while no gate service is
// set (SetGate with an empty url).
func (e *Engine) SetGateLocal(on bool) {
	e.gateLocal = on
	if on && e.gate.Load() == nil {
		slog.Info("gate: built-in busy rules enabled (stop words, mid-turn insert)")
	}
}

// applyLocalStop cancels the running turn when msg is a person's bare stop word ("暂停", stop …)
// addressed to this bot. It returns true when the message has been fully handled. It runs with no
// gate configured (applyLocalGate) and when a configured gate could not judge (applyGate).
func (e *Engine) applyLocalStop(p Platform, msg *Message, session *Session, interactiveKey string) bool {
	if !e.gateLocal || !msg.steersWork() || !(msg.Mentioned || msg.Direct) || !session.Busy() || !isLocalStopWord(userTextOf(msg)) {
		return false
	}
	noteTurnOutcome(e, interactiveKey, outcomeStopped(outcomeReasonStopWord))
	stopped := e.stopInteractiveSession(interactiveKey, p, msg.ReplyCtx)
	if !stopped {
		// Same fallback as /stop (cmdStop): the state may be stored under a workspace-prefixed key.
		if found := e.findInteractiveKeyForSession(msg.SessionKey); found != "" && found != interactiveKey {
			noteTurnOutcome(e, found, outcomeStopped(outcomeReasonStopWord))
			stopped = e.stopInteractiveSession(found, p, msg.ReplyCtx)
		}
	}
	if !stopped {
		// Nothing to cancel: answer like /stop does and drop the stop word, so it never becomes
		// the next turn's prompt.
		slog.Info("gate(local): stop word but no running turn to cancel", "session", msg.SessionKey)
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNoExecution))
		return true
	}
	slog.Info("gate(local): stop word cancelled the running turn", "session", msg.SessionKey)
	e.replyNotice(p, msg.ReplyCtx, e.i18n.T(MsgLocalGateStopped))
	// Let the cancelled turn release the session, as the gate's abort does.
	if e.waitForSessionLock(session, recalledStopLockWait) {
		session.UnlockWithoutUpdate()
	}
	return true
}

// applyLocalGate applies the built-in busy rules to msg. It returns true when the message has been
// fully handled (turn cancelled, or injected into the running turn).
func (e *Engine) applyLocalGate(p Platform, msg *Message, session *Session, interactiveKey string) bool {
	if !e.gateLocal || !(msg.Mentioned || msg.Direct) || !session.Busy() {
		return false
	}
	if msg.FromBot {
		// #1570: a teammate that @-s a busy bot is folded into the running turn too (agentm
		// 2026-11-13: Claude told 鲸鱼娘 #91 was taken over and got 「将在当前任务完成后处理」 while she
		// kept checking it). Stop words and redirects stay a person's: a bot only adds input.
		return e.injectLocal(p, msg, session, interactiveKey)
	}
	if msg.Guest {
		// #2186 二审: a guest's 「停」 or redirect never cancels the owner's turn; it queues as a message.
		return false
	}
	if e.applyLocalStop(p, msg, session, interactiveKey) {
		return true
	}
	stopOnly := false
	if isLocalRedirect(userTextOf(msg)) && e.turnCancelKeepsQueue(interactiveKey) && e.turnIdleFor(interactiveKey) < deadTurnAfter {
		// The replacement task is queued first, then the turn is cancelled (handleMessage →
		// abortForQueuedFront), so it is answered before what queued behind the old turn — as the
		// gate's abort does (gate.go).
		msg.abortFront = true
		return false
	}
	if stopOnly || isLocalRedirect(userTextOf(msg)) {
		noteTurnOutcome(e, interactiveKey, outcomeSuperseded(outcomeReasonRedirect))
		stopped := e.stopInteractiveSession(interactiveKey, p, msg.ReplyCtx)
		if !stopped {
			// Same fallback as /stop (cmdStop): the state may be stored under a workspace-prefixed key.
			if found := e.findInteractiveKeyForSession(msg.SessionKey); found != "" && found != interactiveKey {
				noteTurnOutcome(e, found, outcomeSuperseded(outcomeReasonRedirect))
				stopped = e.stopInteractiveSession(found, p, msg.ReplyCtx)
			}
		}
		if !stopped {
			if !stopOnly {
				return false // queue the replacement rather than inject it into the old turn
			}
			// Nothing to cancel: answer like /stop does and drop the stop word, so it never becomes
			// the next turn's prompt.
			slog.Info("gate(local): stop word but no running turn to cancel", "session", msg.SessionKey)
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNoExecution))
			return true
		}
		slog.Info("gate(local): stop word cancelled the running turn", "session", msg.SessionKey)
		e.replyNotice(p, msg.ReplyCtx, e.i18n.T(MsgLocalGateStopped))
		// Let the cancelled turn release the session, as the gate's abort does.
		if e.waitForSessionLock(session, recalledStopLockWait) {
			session.UnlockWithoutUpdate()
		}
		return stopOnly // a redirect continues through normal dispatch as a new turn
	}
	return e.injectLocal(p, msg, session, interactiveKey)
}

// injectLocal writes msg into the running turn when the agent takes mid-turn input.
func (e *Engine) injectLocal(p Platform, msg *Message, session *Session, interactiveKey string) bool {
	if !e.canInjectInto(e.agent, interactiveKey) || !canInjectFromSender(e, msg) {
		return false // no mid-turn input, or a stuck turn: queue it instead of pretending to deliver
	}
	content := msg.Content
	if strings.TrimSpace(content) == "" {
		content = "（补充附件，和刚才的消息是一起发的）"
	}
	r := injectOrHold(e, p, session, msg, interactiveKey, e.buildSenderPrompt(withVoiceNote(content, msg.FromVoice && !msg.voiceMarked), msg.UserID, msg.UserName, msg.Platform, msg.SessionKey, msg.ChannelKey), msg.Images, msg.Files)
	if r == injectFailed {
		return false
	}
	noteCarried(e, interactiveKey, msg.MessageID)
	e.noteCallerTurn(msg.SessionKey, msg.Platform, msg.UserID, msg.UserName, msg.ChannelKey, msg.FromBot, false, msg.inputTurn != nil, true)
	e.teamNoteTurn(msg, session)
	e.insertNotice(p, msg.ReplyCtx, insertReceipt(e, r, e.i18n.T(MsgLocalGateInserted)))
	return true
}
