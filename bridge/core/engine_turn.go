package core

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// ──────────────────────────────────────────────────────────────
// Interactive agent processing
// ──────────────────────────────────────────────────────────────

func (e *Engine) processInteractiveMessage(p Platform, msg *Message, session *Session) {
	e.processInteractiveMessageWith(p, msg, session, e.agent, e.sessions, msg.SessionKey, "", "")
}

// processInteractiveMessageWith is the core interactive processing loop.
// It accepts an explicit agent, interactiveKey (for the interactiveStates map),
// and workspaceDir so that multi-workspace mode can route to per-workspace agents.
// ccSessionKey, when non-empty, is used for CC_SESSION_KEY in the agent env; otherwise interactiveKey is used.
func (e *Engine) processInteractiveMessageWith(p Platform, msg *Message, session *Session, agent Agent, sessions *SessionManager, interactiveKey string, workspaceDir string, ccSessionKey string) {
	if err := e.checkTurnAuthorization(msg.authorization, "task.resume"); err != nil {
		e.failAuthorizedTurn(msg.authorization)
		session.Unlock()
		slog.Warn("queued turn authorization denied", "error", err)
		return
	}
	if e.IsPaused() {
		session.Unlock()
		msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("engine %q is paused", e.name)})
		settleWakeReturn(msg.wakeID, "", fmt.Errorf("engine %q is paused", e.name))
		return
	}
	if !e.beginMessageWork() {
		session.Unlock()
		msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("engine stopped")})
		settleWakeReturn(msg.wakeID, "", fmt.Errorf("engine stopped"))
		return
	}
	defer e.messageWorkers.Done()

	if msg.inputTurn != nil {
		defer msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("input turn ended without a terminal result")})
	}
	// `cc-connect session new --after-turn`: runs after the unlock below,
	// i.e. once this turn (and anything queued behind it) has replied.
	resetKey := msg.SessionKey
	if ccSessionKey != "" {
		resetKey = ccSessionKey
	}
	// The reset key may differ from this turn's session (a cron/timer turn
	// on a side session injects the main key), so a reset requested from
	// inside the turn checks this count, not only the main session's lock.
	e.beginResetTurn(resetKey)
	defer func() {
		msg.turnEnd = snapshotTurnEnd(session)
		e.endResetTurn(resetKey)
		e.applyPendingReset(resetKey)
		startRetiredQueue(e, session, sessions, interactiveKey, agent, workspaceDir) // exits that never reach the final queue check
		e.applyPendingAutoCompact(interactiveKey, msg.SessionKey, session, sessions, agent, workspaceDir)
		if agent == e.agent && !isScheduledSideKey(interactiveKey) {
			go e.sealAheadAfterTurn(msg.SessionKey, contextFreshChat(p, interactiveKey), session)
		}
	}()
	// session.Unlock() is NOT deferred here — it is called explicitly in
	// the drain loop below while holding state.mu to close the race window
	// between "queue is empty" and "session unlocked". A deferred fallback
	// ensures the lock is released on early-return paths.
	unlocked := false
	defer func() {
		if !unlocked {
			if msg.postTurnRestore != nil {
				e.interactiveMu.Lock()
				st := e.interactiveStates[interactiveKey]
				e.interactiveMu.Unlock()
				if st != nil {
					drainWithRestore(e, msg.postTurnRestore, st, session, sessions, interactiveKey, resetKey, agent, workspaceDir)
					unlocked = true
					return
				}
				msg.postTurnRestore()
			}
			session.Unlock()
		}
	}()

	if e.ctx.Err() != nil {
		return
	}
	if (!msg.isolationChecked && e.isChatDenied(msg.SessionKey, nil)) || (ccSessionKey != "" && ccSessionKey != msg.SessionKey && e.isChatDenied(ccSessionKey, nil)) {
		rejectIsolatedTurn(e, msg.authorization, msg.inputTurn, msg.wakeID)
		return
	}
	if why := workspaceTurnRefused(e, msg.SessionKey, turnTriggerOf(msg), msg.FromBot); why != "" {
		msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("%s", why)})
		settleWakeReturn(msg.wakeID, "", fmt.Errorf("%s", why))
		e.journalTurnEnd(msg.resumedFrom, outcomeStopped(outcomeReasonWorkspaceRefused)) // #2532: a refused resume is over; left in the journal it came back at every restart
		return
	}

	// #2481: the bridge is draining for a restart; the next process runs this turn.
	if holdMessageForRestart(e, msg, interactiveKey, workspaceDir, session) {
		session.UnlockWithoutUpdate() // nothing ran here: the retiring process's state stays the newer one
		unlocked = true
		return
	}
	// #2481: a retiring process still runs a turn on this chat; it is run when that one lets go.
	if holdMessageForPeer(e, p, msg, interactiveKey, workspaceDir, session) {
		session.UnlockWithoutUpdate() // nothing ran here: the retiring process's state stays the newer one
		unlocked = true
		return
	}
	// All interactive ingress paths own the session lock here, including
	// no-gate messages, scheduled jobs and capacity redelivery.
	if msg.cronPin == nil {
		if err := e.applyPendingSwitchOnAgent(agent, interactiveKey, msg.SessionKey, ccSessionKey); err != nil {
			msg.inputTurn.finish(inputTurnResult{err: err})
			e.send(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err.Error()))
			return
		}
		// A relay/side session may have applied a switch while this conversation
		// was idle. Recycle its old process only now, at its next owned turn.
		if msg.inputTurn == nil {
			target := e.admissionQuotaScope(agent, interactiveKey, msg.SessionKey, ccSessionKey)
			e.interactiveMu.Lock()
			old := e.interactiveStates[interactiveKey]
			stale := old != nil && old.agentSession != nil && old.quotaScope != target
			e.interactiveMu.Unlock()
			if stale {
				e.cleanupInteractiveState(interactiveKey, nil)
			}
		}
	}

	turnStart := time.Now()
	origMsg := *msg // maomao fork: re-delivered as-is after a capacity cooldown

	// #2711: the chat is busy from here, the backend gets nothing until the prompt below is sent. A message the
	// gate puts into this turn meanwhile is held and goes out with that prompt (preturn.go). A local input turn
	// answers only its own input, and a native command is the whole prompt as typed: neither takes others.
	if msg.inputTurn == nil && !msg.nativeCommand {
		openPreTurn(session)
		defer func() {
			// Still held: the turn ended before sending (early return). Queue them and drain unless done.
			left := takePreTurn(session)
			if len(left) == 0 {
				return
			}
			requeuePreTurn(e, interactiveKey, left)
			if unlocked {
				return
			}
			e.interactiveMu.Lock()
			st := e.interactiveStates[interactiveKey]
			e.interactiveMu.Unlock()
			if st != nil && drainWithRestore(e, msg.postTurnRestore, st, session, sessions, interactiveKey, resetKey, agent, workspaceDir) {
				unlocked = true
			}
		}()
	}

	e.i18n.DetectAndSet(msg.Content)
	if !msg.freshRetried { // maomao fork: a prompt-too-long re-run is already in the history
		session.AddHistory("user", msg.Content)
	}
	// Persist user message immediately so crashes between user input and
	// assistant reply don't lose it (the assistant-side Save below depends
	// on the turn completing without a process crash).
	sessions.Save()
	// #618 K1: record the running turn right after its user message is saved,
	// before the agent (cold) starts; a bridge killed mid-turn leaves it on disk.
	journalTurnID := e.journalTurnBegin(msg, interactiveKey, workspaceDir, session)
	if msg.inputTurn == nil {
		emitMessageEvent(e, msg)
	}
	// The entry ends with the outcome of the last turn run on it (this one, or a queued one
	// drained into it below), as recorded on state by whatever ended that turn.
	var state *interactiveState
	defer func() { e.journalTurnEnd(journalTurnID, state.endedOutcome()) }()

	// Use the agent override when available (multi-workspace mode)
	var agentOverride Agent
	if agent != e.agent {
		agentOverride = agent
	}
	selectionKey := ccSessionKey
	if selectionKey == "" {
		selectionKey = interactiveKey
	}
	// #2819: only for this start; a model the job itself picked (TimerJob.Model) stays.
	tierModel := scheduledTierModel(e, msg, selectionKey)
	if e.turnModelFor(interactiveKey) != "" {
		tierModel = ""
	}
	if tierModel != "" {
		e.setTurnModel(interactiveKey, tierModel)
	}
	state = e.getOrCreateInteractiveStateWith(interactiveKey, p, msg.ReplyCtx, session, sessions, agentOverride, ccSessionKey, msg.inputTurn)
	if tierModel != "" {
		e.setTurnModel(interactiveKey, "")
	}
	// #1421: messages that queued between this turn being accepted and its
	// journal entry existing had nothing to attach to. enqueueForBusySession
	// syncs through j.Active(interactiveKey), which is empty until
	// journalTurnBegin above, and the drain-time sync (#1399) only runs when
	// the queue is consumed — a shutdown in this window kept the messages in
	// memory, logged them as kept, and wrote none of them to disk, so the
	// restart resumed the turn without them. Now that the entry exists, attach
	// whatever arrived first.
	e.journalSyncQueued(state, interactiveKey)
	if msg.inputTurn != nil {
		state.mu.Lock()
		state.localInputOnly = msg.inputTurn
		state.mu.Unlock()
		defer func() {
			state.mu.Lock()
			if state.localInputOnly == msg.inputTurn {
				state.localInputOnly = nil
			}
			state.mu.Unlock()
		}()
	}

	// Set workspaceDir on the state for idle reaper identification
	if workspaceDir != "" {
		state.mu.Lock()
		state.workspaceDir = workspaceDir
		state.mu.Unlock()
	}

	// Update reply context for this turn
	state.mu.Lock()
	if state.currentMessageID != msg.MessageID {
		state.lastRecallProbeMessageID = ""
		state.lastRecallProbeAt = time.Time{}
		state.recallProbeInFlight = false
	}
	state.platform = p
	state.authorization = msg.authorization
	state.replyCtx = msg.ReplyCtx
	state.injectedReplyCtxs = nil
	state.currentMessageID = msg.MessageID
	state.currentTurnUserMessageTimeMs = msg.UserMessageTimeMs
	state.turnUserID = msg.UserID
	state.markTurnStartLocked()
	state.mu.Unlock()
	state.lastEventAt.Store(time.Now().UnixNano())
	// #699 B: the turn fact every "is this workspace running a turn" reads (team_turn_fact.go).
	// Ends when this function returns, after the drain of the queued messages.
	endTurnFact := beginTeamTurn(teamTurnFact{Chat: msg.SessionKey, Session: msg.SessionKey, Engine: e.name,
		TaskID: e.teamTaskTurnStarted(msg.SessionKey), lastEvent: &state.lastEventAt})
	defer func() {
		endTurnFact()
		// #699 design §4 row 12: the workspace goes back to the pool because its task's state
		// says handed back, when the last turn there has ended — not on a timer after a reply.
		// In its own goroutine: the release talks to the platform under teamWorkspaceOpMu, and
		// a turn's end (and the cron/timer run waiting on it) must not wait behind that
		// (agentm 11-24: cron turns that had replied were recorded as 30-minute timeouts).
		go e.releaseReturnedWorkspace(msg.SessionKey)
	}()
	stopRecallMonitor := e.startMessageRecallMonitor(interactiveKey)
	defer stopRecallMonitor()

	// Read the agent session once, under the lock: cleanupInteractiveState nils state.agentSession
	// under state.mu while this turn runs (idle close, reset, engine stop), and the unlocked
	// re-reads below panicked on nil (#1516, CI run 43195773186 and a local core run, both at the
	// drainEvents call, reached from bounceWorkspaceExit's heartbeat). A session closed meanwhile
	// makes the turn fail through its normal error path instead.
	state.mu.Lock()
	agentSession := state.agentSession
	startErr := state.startErr
	startErrNotice := state.startErrNotice
	resumeStartFailed := state.resumeStartFailed
	state.resumeStartFailed = false
	state.mu.Unlock()
	// The resume prompt assumes the old context; when the process could not load it
	// (resumeStartFailed) this turn runs on a fresh session and sends the full fallback.
	resumeFallback, freshPrompt := msg.resumeFallback, ""
	if resumeStartFailed && resumeFallback != "" {
		freshPrompt, resumeFallback = resumeFallback, ""
		slog.Info("turn resume: saved session not resumable at start, sending the original message in full", "session", interactiveKey)
	}
	if answer := directComparison(e, msg); answer != "" && !state.isStopped() {
		session.mu.Lock()
		standalone := len(session.preTurn.items) == 0
		session.mu.Unlock()
		if standalone {
			if err := e.replyWithError(p, msg.ReplyCtx, answer); err != nil {
				state.noteOutcome(outcomeBroken(outcomeReasonSendFailed))
			} else {
				session.AddHistory("assistant", answer)
				sessions.Save()
				state.noteOutcome(outcomeDone())
			}
			requeuePreTurn(e, interactiveKey, takePreTurn(session))
			unlocked = drainWithRestore(e, msg.postTurnRestore, state, session, sessions, interactiveKey, resetKey, agent, workspaceDir)
			return
		}
	}
	if agentSession == nil {
		state.noteOutcome(outcomeBroken(outcomeReasonStartFailed))
		msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("start session: %s", startErr)})
		settleWakeReturn(msg.wakeID, "", fmt.Errorf("start session: %s", startErr))
		text := e.i18n.T(MsgFailedToStartAgentSession)
		if startErrNotice != "" {
			text += "：" + startErrNotice + "\n" + e.i18n.T(MsgAgentStartupLogHint)
		} else if startErr != "" {
			text += "：" + truncateRunes(startErr, 200)
		}
		if startErr != "" {
			// Inputs queued during the failed start cannot run. A retry sent as
			// soon as the error appears needs a fresh start after we unlock.
			e.notifyDroppedQueuedMessages(state, fmt.Errorf("agent session ended"))
			state.mu.Lock()
			state.startErr, state.startErrNotice = "", ""
			state.mu.Unlock()
		}
		e.reply(inputOutputPlatform(p, msg.inputTurn), msg.ReplyCtx, text)
		return
	}
	e.journalTurnAgent(journalTurnID, agentSession)  // #618 K1
	e.armResumeRetry(state, session, resumeFallback) // #618 K4 S1
	e.cancelAgentSessionIdleClose(state)

	if workspaceDir != "" && e.workspacePool != nil {
		ws := e.workspacePool.GetOrCreate(workspaceDir)
		ws.BeginTurn()
		defer ws.EndTurn()
	}

	// Apply per-message permission mode override (e.g. cron jobs with mode = "bypassPermissions").
	// maomao fork: it lasts for this message's turn only; a queued message chained after it gets
	// its own mode (setTurnMode in processInteractiveEvents), and the deferred restore is the
	// fallback for an early return.
	e.setTurnMode(state, agentSession, msg.ModeOverride)
	defer e.restoreTurnMode(state)

	// Start typing indicator if platform supports it.
	// Ownership is transferred to processInteractiveEvents which manages
	// stopping/restarting it across queued message turns.
	var stopTyping func()
	if ti, ok := inputOutputPlatform(p, msg.inputTurn).(TypingIndicator); ok {
		stopTyping = e.startAuthorizedTyping(ti, msg.ReplyCtx, msg.authorization)
	}
	defer func() {
		// Stop typing if ownership was NOT transferred to processInteractiveEvents
		// (i.e. an early return before that call).
		if stopTyping != nil {
			stopTyping()
		}
	}()

	// Stop the unsolicited reader (if running) and hand off event channel
	// ownership to this foreground turn. Only drain events when the previous
	// turn ended abnormally (eventsNeedResync=true, the default).
	e.stopUnsolicitedReader(state)
	state.mu.Lock()
	needResync := state.eventsNeedResync
	state.mu.Unlock()
	if msg.inputTurn != nil {
		strict, ok := agentSession.(StrictResumeSession)
		if !ok {
			msg.inputTurn.finish(inputTurnResult{err: fmt.Errorf("strict resume unsupported")})
			return
		}
		if err := strict.PrepareResumed(msg.inputTurn.expectedID); err != nil {
			msg.inputTurn.finish(inputTurnResult{err: err})
			return
		}
		// A normal exec turn can publish its result before cmd.Wait reports a
		// late error. Drain only after that reader has fully stopped, before
		// starting this turn, so its events can never complete/fail this input.
		needResync = true
	}
	if needResync {
		drainEvents(agentSession.Events())
	}

	// maomao fork: while the model cools down after "at capacity", the message waits
	// for the cooldown instead of reaching the agent. Checked before withTurnBlocks so
	// nothing (wiki pages, team status, handoff) is marked sent for an unsent message.
	// A local input turn (msg.inputTurn) is never deferred: its caller waits on it.
	// A real person's new message asks the model once even while cooling down
	// (2026-11-01: 「复活」之后发一句话就该恢复正常). Bots, cron/timer/heartbeat
	// turns and th give wake-ups still wait: they are not someone sitting
	// there, and key suffixes alone do not prove where a message came from.
	//
	// The same holds for a quota cooldown: a deadline is a prediction, and a person
	// calling the role is the moment to check it (2026-11-11 用户「我主动去叫正在冷却的人
	// 就会自动解除桥的冷却锁 重新看看能不能正常了」). The turn's own result decides:
	// an answer clears the cooldown (recoverQuotaFor), a quota error records it again.
	capWait := e.capacityWait(state.quotaScope)
	if msg.cronPin != nil {
		capWait = max(time.Until(e.quotaCoolingFor(state.quotaScope)), 0)
	}
	humanAsks := msg.inputTurn == nil && !msg.FromBot &&
		!scheduledTurnUser(msg.UserID) && msg.UserID != "handoff" && !isScheduledSideKey(interactiveKey)
	probeCapacity := capWait > 0 && humanAsks
	// Only a person calling this role (an @, a reply to it, its name at the line
	// start: Message.Mentioned) is that check. A person talking to someone else
	// in the same channel is not asking this role to try again.
	humanCalls := humanAsks && msg.Mentioned
	// One clock read for both the decision and the text: two reads let a deadline that
	// is microseconds away at the check pass before the format, printing 「大约还要 0s」
	// (复核 2026-11-06 观察①).
	now := quotaCoolingNow()
	if until := e.quotaCoolingForAt(state.quotaScope, now); !until.IsZero() && !humanCalls {
		// 用户 2026-11-04 报「没有正确显示什么时候恢复」：不再直接打印 RFC3339，
		// 换成本地时间带偏移量，再按当前时刻算一次大约还要等多久（quota_cooling_display.go）。
		// quotaCoolingForAt 只在截止值还在 now 之后时才返回非零值，
		// 所以这里不需要「未知/已过期」的分支。
		when, wait := quotaCoolingWhen(until), quotaCoolingWait(until, now)
		state.noteOutcome(outcomeBrokenBy(outcomeReasonQuotaCooling, errClassOther, until, "")) // #2885: told; no supervision
		// #1549 / #2868：被 @ 派活时不只回一句冷却：@ 回派活的人，说没送到并附人选（quota_reassign.go）。
		if !e.quotaReassignMention(p, msg, until) {
			e.send(p, msg.ReplyCtx, e.i18n.Tf(MsgQuotaCooling, when, wait))
		}
	} else if msg.FromBot && msg.Mentioned && msg.inputTurn == nil && quotaProbeExhausted(e, state.quotaScope) &&
		e.quotaReassignMention(p, msg, time.Time{}) {
		// #2868: exhausted with no reset time (Grok's 402 gives none) has no deadline for the branch
		// above to see, so a teammate's @ started the role, the turn died on the same 402 and the
		// work went nowhere. A teammate's call gets the same @ back to the caller; a person's call still
		// starts the role, and so does the hourly cron trial: those are how recovery is found.
		state.noteOutcome(outcomeBrokenBy(outcomeReasonQuotaCooling, errClassOther, time.Time{}, "")) // #2885: told; no supervision
		slog.Info("quota exhausted: a teammate's call was not started", "project", e.name, "session", msg.SessionKey)
	} else if capWait > 0 && msg.inputTurn == nil && !probeCapacity {
		state.noteOutcome(outcomeBrokenBy(outcomeReasonCapacityDeferred, errClassCapacity, time.Time{}, "")) // re-delivered after the cooldown
		msg.capacityHeld = true
		e.deferForCapacity(p, origMsg, agent, sessions, interactiveKey, workspaceDir, capWait, true)
	} else {
		if msg.FromBot && msg.Mentioned && msg.inputTurn == nil && msg.UserID != "" {
			id := msg.UserID
			state.botCaller.Store(&id)
		} else {
			state.botCaller.Store(nil)
		}
		// Local copy, not msg.Content: the caller may still read *msg (data race).
		content := session.renderReference(msg.Content, msg.Reference)
		if freshPrompt != "" {
			content = freshPrompt
		}
		images := msg.Images
		promptContent := content // #2041: a native command is the whole prompt, as typed
		if !msg.nativeCommand {
			if note, imgs := e.freshContextImages(p, session, msg, images); note != "" {
				// maomao fork: first turn of a fresh context gets the recent channel images back.
				content = note + "\n\n" + content
				images = append(imgs, images...)
			}
			content, promptContent = prepareContextTurn(e, content, msg, p, session, state, agent, workspaceDir, turnTriggerOf(msg))
			content = withVoiceNote(content, msg.FromVoice && !msg.voiceMarked)
		}
		// The public-progress run is minted per attempt (beginAttempt): a capacity
		// retry's earlier attempt closed its run when its event loop ended.
		intake, ticket := beginNextIntake(e, p, msg, agent, sessions, interactiveKey)

		var attemptPrompt string
		files := msg.Files
		preTurnMerged, heldText := false, ""

		sendStart := time.Now()
		state.mu.Lock()
		state.currentMessageID = msg.MessageID
		state.fromVoice = msg.FromVoice
		state.sideText = ""
		state.turnSentTexts = nil
		state.turnSentNonText = false
		state.turnDesc = boardDescOf(msg) // maomao fork: channel task board
		state.turnScheduled = scheduledTurnUser(msg.UserID)
		state.currentJobID = msg.timerJobID
		state.currentWakeID = msg.wakeID
		state.retireAfterTurn = msg.postTurnRestore != nil
		state.mu.Unlock()
		e.armScheduledTurnTimeout(state, interactiveKey, msg.turnTrigger, msg.timerJobID, msg.cronJobID, msg.UserID, false)
		e.armTurnSpendCap(state, session, interactiveKey, msg.turnTrigger, msg.timerJobID, msg.cronJobID, msg.SessionKey)

		// Run Send concurrently with processInteractiveEvents. Some agents block inside
		// Send until the prompt turn finishes (e.g. ACP session/prompt); they may emit
		// EventPermissionRequest while blocked — the event loop must run in parallel.
		// The agent session is captured under lock per attempt inside runTurnWithCapacityRetry.
		e.runTurnWithCapacityRetry(state, session, sessions, interactiveKey, msg.MessageID, turnStart, stopTyping, msg.ReplyCtx, msg.inputTurn, msg,
			func() {
				state.mu.Lock()
				state.currentJobID = msg.timerJobID // re-armed for a capacity retry
				state.currentWakeID = msg.wakeID
				state.externalTaskInput = msg.externalInput
				state.authorization = msg.authorization
				state.mu.Unlock()
				e.noteCallerTurn(msg.SessionKey, msg.Platform, msg.UserID, msg.UserName, msg.ChannelKey, msg.FromBot, msg.timerJobID != "" || msg.cronJobID != "", msg.inputTurn != nil, false)
				attemptPrompt = promptContent
				if !msg.nativeCommand {
					attemptPrompt = e.withPublicProgress(promptContent, state, msg.SessionKey, msg.FromBot, msg.FromVoice || msg.inputTurn != nil)
				}
				attemptPrompt += heldText
			},
			func(as AgentSession) error {
				if as == nil {
					session.SettleHandoff(false)
					return fmt.Errorf("agent session became nil")
				}
				if err := e.recordTurnAgent(msg.authorization, agent); err != nil {
					return err
				}
				if msg.externalInput != nil {
					if err := msg.externalInput.beforeSend(); err != nil {
						return err
					}
				}
				checkpointDir := workspaceDir
				if checkpointDir == "" {
					checkpointDir = e.baseWorkDir
				}
				maybeCreateTurnGitCheckpoint(checkpointDir, e.name, interactiveKey, msg.MessageID)
				var err error
				if !preTurnMerged {
					// #2711: what was said while this turn was being prepared goes out with its first prompt.
					preTurnMerged = true
					before := len(attemptPrompt)
					attemptPrompt, images, files = mergePreTurn(session, state, interactiveKey, attemptPrompt, images, files)
					heldText = attemptPrompt[before:] // a capacity retry re-sends it
				}
				promptContent := attemptPrompt
				if intake != nil && heldText == "" {
					promptContent = intake.instruction(ticket) + promptContent
				}
				if msg.inputTurn != nil {
					if strict, ok := as.(StrictResumeSession); ok {
						err = strict.SendResumed(promptContent, msg.MessageID, sniffImageMimes(images), msg.Files, msg.inputTurn.expectedID)
					} else {
						err = fmt.Errorf("live session does not support strict resume")
					}
				} else {
					err = as.Send(promptContent, msg.MessageID, sniffImageMimes(images), files)
				}
				session.SettleHandoff(err == nil) // maomao fork: put an undelivered handoff back
				if msg.externalInput != nil {
					err = msg.externalInput.afterSend(err)
				}
				return err
			},
			probeCapacity,
			func(wait time.Duration) {
				// cooling: a probe failed while a cooldown was already running, so
				// the honest notice is "still cooling", not "3 tries failed".
				msg.capacityHeld = true
				e.deferForCapacity(p, nextRetryMessage(origMsg, state.nextRun), agent, sessions, interactiveKey, workspaceDir, wait, probeCapacity)
			})
		if intake != nil {
			endNextIntake(e, ticket)
		}
		// Failed local turns can leave queued ordinary messages for the outer
		// drain. Release only this turn's outbound guard before handing them off.
		if msg.inputTurn != nil {
			state.mu.Lock()
			if state.localInputOnly == msg.inputTurn {
				state.localInputOnly = nil
			}
			state.mu.Unlock()
		}
		if elapsed := time.Since(sendStart); elapsed >= slowAgentSend {
			slog.Warn("slow agent send", "elapsed", elapsed, "session", msg.SessionKey, "content_len", len(content))
		}
		stopTyping = nil // ownership transferred; prevent defer from double-stopping
		// maomao fork: the provider refused the prompt as too long; re-run on a fresh session.
		if errMsg, q := state.takePromptTooLong(); errMsg != "" {
			retryP, retry := p, origMsg
			if q != nil {
				retryP, retry = q.platform, queuedToMessage(*q)
			}
			if e.retryFreshOnPromptTooLong(retryP, retry, errMsg, state, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey) {
				unlocked = true
				return
			}
		}
		// #618 K4 S1: the resumed session failed at once; re-run on a fresh one.
		if errMsg, q := state.takeResumeFailed(); errMsg != "" {
			retryP, retry := p, origMsg
			if q != nil {
				retryP, retry = q.platform, queuedToMessage(*q)
			}
			if e.retryFreshOnResumeError(retryP, retry, errMsg, state, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey) {
				unlocked = true
				return
			}
		}
		// #1414: the upstream classifier refused the turn; re-run once on a fresh session.
		if errMsg, q := state.takeRefused(); errMsg != "" {
			retryP, retry := p, origMsg
			if q != nil {
				retryP, retry = q.platform, queuedToMessage(*q)
			}
			if e.retryFreshOnRefusal(retryP, retry, errMsg, state, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey) {
				unlocked = true
				return
			}
		}
		// #1562: a workspace turn on a cheap lane ended with an API error; re-run on the lead model.
		if errMsg, q := state.takeCheapFailed(); errMsg != "" {
			retryP, retry := p, origMsg
			if q != nil {
				retryP, retry = q.platform, queuedToMessage(*q)
			}
			if e.retryOnLeadAfterCheapFailure(retryP, retry, errMsg, state, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey) {
				unlocked = true
				return
			}
		}
	}

	// #2711: held for a prompt that was never sent (quota cooling, capacity wait): queued for the drain below.
	requeuePreTurn(e, interactiveKey, takePreTurn(session))

	// Guard against a narrow race: a message may have been queued between
	// processInteractiveEvents observing an empty queue and returning here
	// (session is still locked, so handleMessage's TryLock fails and routes
	// the message to queueMessageForBusySession). Drain any such orphans.
	if drainWithRestore(e, msg.postTurnRestore, state, session, sessions, interactiveKey, resetKey, agent, workspaceDir) {
		unlocked = true
	}
}

// drainWithRestore ensures a per-turn model switch (e.g. acceptance review) is restored and
// its temporary interactive process retired before unlocking the session or handing queued turns
// onward, so queued turns do not run on the review model.
func drainWithRestore(e *Engine, postRestore func(), state *interactiveState, session *Session, sessions *SessionManager, interactiveKey, resetKey string, agent Agent, workspaceDir string) bool {
	if postRestore == nil {
		return e.drainPendingMessages(state, session, sessions, interactiveKey)
	}
	state.mu.Lock()
	state.resetHandoff = true
	state.mu.Unlock()
	postRestore()
	state.mu.Lock()
	if !state.stopped && state.agentSession != nil {
		state.resetHandoff = false
		state.retireAfterTurn = false
		state.mu.Unlock()
		return e.drainPendingMessages(state, session, sessions, interactiveKey)
	}
	held := state.pendingMessages
	state.pendingMessages = nil
	state.mu.Unlock()
	session.Unlock()
	if len(held) > 0 {
		e.handOffQueuedAfterReset(sessions, resetKey, interactiveKey, held, agent, workspaceDir)
	}
	return true
}

// getOrCreateWorkspaceAgent returns (or creates) a per-workspace agent and session manager.
// workspace must be a normalized path (from resolveWorkspace or normalizeWorkspacePath).
func (e *Engine) getOrCreateWorkspaceAgent(workspace string) (Agent, *SessionManager, error) {
	e.interactiveMu.Lock()
	if e.workspacePool == nil {
		e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	}
	pool := e.workspacePool
	e.interactiveMu.Unlock()

	ws := pool.GetOrCreate(workspace)
	ws.mu.Lock()
	defer ws.mu.Unlock()

	if ws.agent != nil {
		return ws.agent, ws.sessions, nil
	}

	// Create a new agent instance with this workspace's work_dir
	opts := make(map[string]any)
	// Let the agent seed its own base options (e.g. tmux session name)
	if snapshotter, ok := e.agent.(WorkspaceAgentOptionSnapshotter); ok {
		for k, v := range snapshotter.WorkspaceAgentOptions() {
			opts[k] = v
		}
	}

	// workspace-specific overrides always win
	opts["work_dir"] = workspace
	// #2751: a channel folder runs in its folder and keeps the role's own directory
	// (persona, hooks) and the channel's extra folders (channel_folder.go).
	if folder, ok := channelFolderSpec(workspace); ok {
		opts["work_dir"] = folder.primary
		if role := roleWorkDir(e.agent); role != "" {
			opts[OptChannelRoleDir] = role
		}
		if len(folder.adds) > 0 {
			opts[OptChannelAddDirs] = append([]string(nil), folder.adds...)
		}
	} else if isChannelFolderKey(workspace) {
		return nil, nil, fmt.Errorf("channel folder %q is not known (not a directory any more?)", strings.TrimPrefix(workspace, channelFolderKeyPrefix))
	}

	if e.projectState != nil {
		if m := e.projectState.WorkspaceModelOverride(workspace); m != "" {
			opts["model"] = m
		}
	}

	// Copy model from original agent if possible
	if _, ok := opts["model"]; !ok {
		if ma, ok := e.agent.(interface{ GetModel() string }); ok {
			if m := ma.GetModel(); m != "" {
				opts["model"] = m
			}
		}
	}
	// Copy permission mode
	if _, ok := opts["mode"]; !ok {
		if ma, ok := e.agent.(interface{ GetMode() string }); ok {
			if m := ma.GetMode(); m != "" {
				opts["mode"] = m
			}
		}
	}
	// Copy run_as_user (and run_as_env) for OS-level isolation. Without
	// this, per-workspace agents silently bypass the project-level
	// run_as_user config because their opts map is freshly constructed
	// above, not inherited from the project-level opts that main.go
	// already decorated. See cc-connect#496 and the cc-connect/core/runas.go
	// preamble for why run_as_user has to survive this copy.
	if _, ok := opts["run_as_user"]; !ok {
		if u := e.runAsUser(); u != "" {
			opts["run_as_user"] = u
		}
	}
	if _, ok := opts["run_as_env"]; !ok {
		if ma, ok := e.agent.(interface{ GetRunAsEnv() []string }); ok {
			if env := ma.GetRunAsEnv(); len(env) > 0 {
				opts["run_as_env"] = env
			}
		}
	}

	agent, err := CreateAgent(e.agent.Name(), opts)
	if err != nil {
		return nil, nil, fmt.Errorf("create workspace agent for %s: %w", workspace, err)
	}

	// #2230: the account picked for the project, also when switched after start.
	if s, ok := agent.(AccountHomeSwitcher); ok {
		s.SetAccountHome(accountHomeOf(e.agent))
	}

	// Wire providers if original agent has them
	if ps, ok := e.agent.(ProviderSwitcher); ok {
		if ps2, ok2 := agent.(ProviderSwitcher); ok2 {
			ps2.SetProviders(ps.ListProviders())
			if active := ps.GetActiveProvider(); active != nil && active.Name != "" {
				ps2.SetActiveProvider(active.Name)
			}
		}
	}

	// Create per-workspace session manager
	h := sha256.Sum256([]byte(workspace))
	sessionFile := filepath.Join(filepath.Dir(e.sessions.StorePath()),
		fmt.Sprintf("%s_ws_%s.json", e.name, hex.EncodeToString(h[:4])))
	sessions := NewSessionManager(sessionFile)

	ws.agent = agent
	ws.sessions = sessions
	return agent, sessions, nil
}

func (e *Engine) resolveChannelWorkDir(workspace, interactiveKey string) string {
	if e.projectState == nil {
		return workspace
	}
	override := e.projectState.WorkspaceDirOverride(interactiveKey)
	if override == "" {
		return workspace
	}
	if info, err := os.Stat(override); err == nil && info.IsDir() {
		return override
	}
	e.projectState.ClearWorkspaceDirOverride(interactiveKey)
	e.projectState.Save()
	return workspace
}

func (e *Engine) workspaceContext(workspace, sessionKey string) (Agent, *SessionManager, string, string, error) {
	interactiveKey := workspace + ":" + sessionKey
	effectiveDir := e.resolveChannelWorkDir(workspace, interactiveKey)
	wsAgent, wsSessions, err := e.getOrCreateWorkspaceAgent(effectiveDir)
	if err != nil {
		return nil, nil, "", "", err
	}
	return wsAgent, wsSessions, interactiveKey, effectiveDir, nil
}

// adoptPendingMessages moves queued messages from existing to newState.
// When preserveApproveAll is true (replacing a placeholder), approveAll is also carried over;
// when false (recycling a finished session), per-session permission flags are reset.
// Must be called under interactiveMu.
func adoptPendingMessages(existing, newState *interactiveState, preserveApproveAll bool) {
	if existing == nil || existing == newState {
		return
	}
	existing.mu.Lock()
	if preserveApproveAll && existing.approveAll {
		newState.approveAll = true
	}
	if len(existing.pendingMessages) > 0 {
		newState.pendingMessages = append(newState.pendingMessages, existing.pendingMessages...)
		existing.pendingMessages = nil
	}
	existing.mu.Unlock()
}

func agentSessionNeedsRecycle(as AgentSession) bool {
	rc, ok := as.(SessionRecycleChecker)
	return ok && rc.NeedsRecycle()
}

// IsActiveWriterConflict reports the error Codex returns when another app-server
// owns the thread, including when the desktop app opened it between turns.
func IsActiveWriterConflict(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "already has an active writer")
}

// When agentOverride is non-nil it is used instead of e.agent to start the session.
// ccSessionKey, when non-empty, is used for CC_SESSION_KEY env injection; otherwise sessionKey is used.
func (e *Engine) getOrCreateInteractiveStateWith(sessionKey string, p Platform, replyCtx any, session *Session, sessions *SessionManager, agentOverride Agent, ccSessionKey string, inputs ...*inputTurn) *interactiveState {
	ccKey := sessionKey
	if ccSessionKey != "" {
		ccKey = ccSessionKey
	}
	settings := e.sessionSettingsFor(ccKey)
	if m := e.turnModelFor(sessionKey); m != "" {
		settings.Model = m // a review side turn on its tier model (TimerJob.Model)
		settings.Provider = ""
	}
	if agentOverride != nil {
		settings.Mode = channelAccessMode(e, agentOverride, ccKey)
	}
	if settings.Provider != "" {
		slog.Info("workspace exec: session starts on workspace provider", "session", ccKey, "provider", settings.Provider, "model", settings.Model)
	}
	e.interactiveMu.Lock()
	var input *inputTurn
	if len(inputs) > 0 {
		input = inputs[0]
	}
	if input != nil && (input.expectedID == "" || session.GetAgentSessionID() != input.expectedID || sessions.ActiveSessionID(ccSessionKey) != session.ID) {
		e.interactiveMu.Unlock()
		return &interactiveState{startErr: "original session binding changed"}
	}

	state, ok := e.interactiveStates[sessionKey]
	for ok && (state.agentCloseDone != nil || state.agentStartDone != nil) {
		closed := state.agentCloseDone
		started := state.agentStartDone
		e.interactiveMu.Unlock()
		if closed != nil {
			select {
			case <-closed:
			case <-e.ctx.Done():
				e.interactiveMu.Lock()
				defer e.interactiveMu.Unlock()
				return &interactiveState{startErr: "engine stopped while closing the previous process"}
			}
		} else if started != nil {
			select {
			case <-started:
			case <-e.ctx.Done():
				e.interactiveMu.Lock()
				defer e.interactiveMu.Unlock()
				return &interactiveState{startErr: "engine stopped while starting the process"}
			}
		}
		e.interactiveMu.Lock()
		if e.interactiveStates[sessionKey] == state {
			if state.agentCloseDone == closed {
				state.agentCloseDone = nil
			}
		}
		state, ok = e.interactiveStates[sessionKey]
	}
	var recycledState *interactiveState
	newTask := input == nil && freshForNewTask(e, session, ccKey)
	if newTask {
		sessions.Save()
	}
	if ok && state.agentSession != nil && state.agentSession.Alive() {
		// Claim under the same map lock the closer uses. Cancelling later in the
		// foreground worker leaves a window in which cleanup can close this process.
		e.cancelAgentSessionIdleClose(state)
		// Verify the running agent session matches the current active session.
		// After /new or /switch the active session changes, but the old agent
		// process may still be alive. Reusing it would send messages to the
		// wrong conversation context.
		wantID := session.GetAgentSessionID()
		currentID := state.agentSession.CurrentSessionID()
		// Reuse only when the live process matches what the Session expects:
		// - IDs match (same Claude session), or
		// - the process has not reported an ID yet (startup; empty want is OK).
		// If wantID is empty (/new, cleared session) but the process already has
		// a concrete ID, reusing would keep --resume context — recycle (#238).
		needRecycle := (currentID != "" && (wantID == "" || wantID != currentID)) || state.modelSettings != settings
		// #2230: the account was switched since this process started: its reply has ended, the next turn
		// starts under the new login (same conversation, resumed).
		needRecycle = needRecycle || state.accountHome != accountHomeOf(state.agent)
		if input != nil {
			_, supported := state.agentSession.(StrictResumeSession)
			if !supported || currentID != input.expectedID {
				e.interactiveMu.Unlock()
				return &interactiveState{startErr: "live session cannot strictly resume the original binding"}
			}
		}
		if input == nil && !needRecycle && currentID != "" && currentID == wantID {
			// maomao fork: the live process has piled up images; recycle it
			// into a fresh context with a handoff.
			agent := e.agent
			if agentOverride != nil {
				agent = agentOverride
			}
			e.noteContextWindow(currentID, state.agentSession)
			notice := e.freshOnContextSize(agent, session, contextFreshChat(p, sessionKey))
			if notice == "" {
				notice = e.freshOnImageBloat(agent, session)
			}
			if notice != "" {
				sessions.Save()
				go e.sendFreshNotice(p, replyCtx, sessionKey, notice)
				wantID, needRecycle = "", true
			}
		}
		restartForTask := newTask
		if input == nil && !needRecycle && e.staleHandoffEnv(ccKey, state.handoffID) {
			// The process was started outside the task now in work in this workspace; its
			// CC_HANDOFF is fixed. Start it again (same agent session) for that task.
			slog.Info("interactive session: started outside the workspace's task in work, restarting it for that task",
				"session_key", sessionKey, "had_handoff", state.handoffID)
			needRecycle, restartForTask = true, true
		}
		if input == nil && !needRecycle && agentSessionNeedsRecycle(state.agentSession) {
			slog.Info("interactive session needs recycle, restarting to resume",
				"session_key", sessionKey, "agent_session", currentID)
			needRecycle = true
		}
		if !needRecycle {
			state.mu.Lock()
			state.processClaimed = true
			state.mu.Unlock()
			e.interactiveMu.Unlock()
			return state
		}
		// Tear down the stale agent so we start one that matches the Session below.
		slog.Info("interactive session mismatch, recycling",
			"session_key", sessionKey,
			"want_agent_session", wantID,
			"have_agent_session", currentID,
		)
		e.stopUnsolicitedReader(state)
		state.markStopped()
		// Close synchronously to prevent race condition where old agent
		// continues outputting while new agent starts (issue #327).
		if rc, isRestartCloser := state.agentSession.(AgentSessionRestartCloser); restartForTask && isRestartCloser {
			// A process alive here was kept for its background work and does not
			// leave on stdin close; the task's first turn must not wait that out.
			e.closeAgentSessionBy(sessionKey, state.agentSession, nil, rc.CloseForRestart)
		} else {
			e.closeAgentSessionWithTimeout(sessionKey, state.agentSession)
		}
		// interactiveMu is held here; the notice is platform I/O.
		go notifyUndeliveredMidTurnMessages(e, state, state.agentSession)
		recycledState = state
		delete(e.interactiveStates, sessionKey)
		ok = false // prevent reading stale settings below
	}

	// Select the agent to use for this session
	agent := e.agent
	if agentOverride != nil {
		agent = agentOverride
	}

	// Prepare per-session env vars so the agent subprocess can call `cc-connect cron add` etc.
	env := roleRuntimeEnv(e, ccKey)
	if agent.Name() == e.agent.Name() {
		env = append(env, liveSecretEnvOf(e)...)
	}
	env = scheduledRunEnv(env, sessionKey)
	handoffID := roleEnvValue(env, "CC_HANDOFF") // kept for an agent that takes no env too, so it is not restarted every turn (staleHandoffEnv)
	agentEnv := append(env, "CC_AGENT="+agent.Name())
	e.applySessionModel(agent, ccKey)
	if m := e.turnModelFor(sessionKey); m != "" {
		if inj, ok := agent.(SessionModelInjector); ok {
			inj.SetSessionModel(m)
		}
	}
	e.applySessionInstructions(agent, ccKey)

	// Inject platform-specific formatting instructions into the agent's system prompt.
	// Clear the prompt first so instructions from a previous platform don't leak
	// into sessions for platforms that don't provide their own instructions.
	if ppi, ok := agent.(PlatformPromptInjector); ok {
		prompt := ""
		if fip, ok := p.(FormattingInstructionProvider); ok {
			prompt = fip.FormattingInstructions()
		}
		ppi.SetPlatformPrompt(prompt)
	}

	// Check if context is already canceled (e.g. during shutdown/restart)
	if e.ctx.Err() != nil {
		slog.Debug("skipping session start: context canceled", "session_key", sessionKey)
		newState := &interactiveState{platform: p, replyCtx: replyCtx, agent: agent, eventsNeedResync: true}
		adoptPendingMessages(recycledState, newState, false)
		adoptPendingMessages(e.interactiveStates[sessionKey], newState, true)
		e.interactiveStates[sessionKey] = newState
		e.interactiveMu.Unlock()
		return newState
	}

	// Restore the agent's active provider from the session before starting a
	// new sub-process. The provider choice is persisted to disk by
	// `/provider switch`; without restoring it here, a cc-connect process
	// restart silently drops the user's choice while keeping the resumed
	// agent_session_id, producing "model X does not exist" errors when
	// the model name is sent to the wrong base_url
	// (cc-connect internal task t-20260614-qp7xnl).
	restoreActiveProviderFromSession(agent, session)

	if input == nil {
		if notice := e.freshOnColdCache(agent, session); notice != "" {
			sessions.Save()
			go e.sendFreshNotice(p, replyCtx, sessionKey, notice)
		}
		if notice := e.freshOnContextSize(agent, session, contextFreshChat(p, sessionKey)); notice != "" {
			sessions.Save()
			go e.sendFreshNotice(p, replyCtx, sessionKey, notice)
		}
		if notice := e.freshOnImageBloat(agent, session); notice != "" {
			sessions.Save()
			go e.sendFreshNotice(p, replyCtx, sessionKey, notice)
		}
	}

	// Resume only when we have a concrete saved agent session ID. If the session
	// is unbound, force a fresh start instead of attaching to whichever CLI
	// conversation happens to be "latest" in this workspace.
	startSessionID := session.GetAgentSessionID()
	// Cross-project session leakage guard (issue #599): if a session ID was
	// inherited from a different project's workspace (e.g. another
	// cc-connect project that happens to share a Session row), the agent
	// can detect the mismatch and we should clear the ID rather than
	// resume a conversation that has nothing to do with this project.
	if startSessionID != "" {
		if validator, ok := agent.(SessionIDValidator); ok && !validator.ValidateSessionID(e.ctx, startSessionID) {
			if input != nil {
				e.interactiveMu.Unlock()
				return &interactiveState{startErr: "original agent session failed validation"}
			}
			slog.Warn("session ID does not belong to this project, clearing it",
				"session_key", sessionKey, "invalid_session_id", startSessionID)
			session.SetAgentSessionID("", agent.Name())
			sessions.Save()
			startSessionID = ""
		}
	}
	isResume := startSessionID != ""
	startedFresh := !isResume // maomao fork: see MarkFreshContext below

	startDone := make(chan struct{})
	effectiveMode := effectiveApproveAllMode(agent, settings.Mode)
	accountHome := accountHomeOf(agent)
	approveAll := startApproveAll(agent, settings)
	if recycledState != nil {
		session.clearApproveAll()
	} else if !startedFresh && session.checkApproveAll(effectiveMode, accountHome) {
		approveAll = true
	}
	placeholder := &interactiveState{
		modelSettings:    settings,
		accountHome:      accountHome,
		handoffID:        handoffID,
		agentStartDone:   startDone,
		platform:         p,
		replyCtx:         replyCtx,
		agent:            agent,
		session:          session,
		eventsNeedResync: true,
		approveAll:       approveAll,
	}
	adoptPendingMessages(recycledState, placeholder, false)
	adoptPendingMessages(e.interactiveStates[sessionKey], placeholder, true)
	e.interactiveStates[sessionKey] = placeholder
	e.interactiveMu.Unlock()

	// A paused task can come back before the process that ran it is gone (kept for
	// background work, or closing slowly). Resuming the same saved conversation then
	// starts a second claude on the same worktree (#2404: session 51ed8057, pids
	// 31643 and 51785, each ran a set of subtasks into one tree). Stop the old
	// process first; it carries this bridge's agent-prompts marker and is its own
	// group leader, so nothing else is signalled.
	if startSessionID != "" {
		stopAgentProcessesResuming(e.dataDir, startSessionID)
	}

	startAt := time.Now()
	var agentSession AgentSession
	var err error
	if input != nil {
		strict, ok := agent.(StrictResumeAgent)
		if !ok || !strict.SupportsStrictResume() {
			err = errors.New("strict resume unsupported")
		} else {
			agentSession, err = startWithSessionEnv(agent, agentEnv, func() (AgentSession, error) {
				return strict.StartSessionStrict(WithSessionSettings(e.ctx, settings), startSessionID)
			})
		}
	} else {
		agentSession, err = startWithSessionEnv(agent, agentEnv, func() (AgentSession, error) {
			return agent.StartSession(WithSessionSettings(e.ctx, settings), startSessionID)
		})
	}
	startElapsed := time.Since(startAt)
	// A Codex app-server can still be releasing the thread after it exits.
	// Retry the same ID once before treating it as unavailable.
	if startSessionID != "" && input == nil && IsActiveWriterConflict(err) {
		select {
		case <-time.After(750 * time.Millisecond):
			agentSession, err = startWithSessionEnv(agent, agentEnv, func() (AgentSession, error) {
				retry := settings
				retry.RetryWriterConflict = true
				return agent.StartSession(WithSessionSettings(e.ctx, retry), startSessionID)
			})
		case <-e.ctx.Done():
			err = e.ctx.Err()
		}
		startElapsed = time.Since(startAt)
	}
	if err != nil {
		// If resume/continue failed, try a fresh session as fallback.
		if startSessionID != "" && input == nil && e.ctx.Err() == nil {
			level := slog.LevelError
			reason := "旧会话恢复失败"
			noticeKey := MsgSessionResumeFailed
			logMessage := "session resume failed, falling back to fresh session"
			if errors.Is(err, ErrSessionPermissionChanged) {
				level = slog.LevelInfo
				reason = "session permission settings changed"
				noticeKey = MsgSessionPermissionChanged
				logMessage = "session permissions changed, starting fresh session"
			}
			slog.Log(e.ctx, level, logMessage,
				"session_key", sessionKey, "failed_session_id", startSessionID,
				"error", RedactDiagnosticSecrets(err.Error()), "elapsed", startElapsed)
			// Clear the stale session ID so CompareAndSetAgentSessionID can
			// write the new ID, matching the relay fallback at line 12640.
			session.SetAgentSessionID("", agent.Name())
			_, canHandoff := agent.(SessionHandoffReader)
			if canHandoff {
				session.SetHandoffFrom(startSessionID, reason)
			}
			sessions.Save()
			startAt = time.Now()
			agentSession, err = startWithSessionEnv(agent, agentEnv, func() (AgentSession, error) {
				return agent.StartSession(WithSessionSettings(e.ctx, settings), "")
			})
			startElapsed = time.Since(startAt)
			startedFresh = true
			if err == nil {
				slog.Info("fresh session started after resume fallback",
					"session_key", sessionKey, "elapsed", startElapsed)
				// Next keeps automatic recovery in the log. A permission
				// change still affects what the user can ask the role to do.
				if e.next == nil || noticeKey == MsgSessionPermissionChanged {
					notice := e.i18n.T(noticeKey)
					if canHandoff {
						notice += e.i18n.T(MsgSessionFallbackHandoff)
					} else {
						notice += e.i18n.T(MsgSessionFallbackHistory)
					}
					go e.send(p, replyCtx, notice)
				}
			}
		}
	}

	e.interactiveMu.Lock()
	defer e.interactiveMu.Unlock()
	defer close(startDone)
	placeholder.agentStartDone = nil

	if placeholder.stopped || e.interactiveStates[sessionKey] != placeholder {
		if agentSession != nil {
			go e.closeAgentSessionWithTimeout(sessionKey, agentSession)
		}
		if placeholder.startErr == "" {
			placeholder.startErr = "session cleaned up during startup"
		}
		return placeholder
	}

	if err != nil {
		diagnostic := RedactDiagnosticSecrets(err.Error())
		slog.Error("failed to start interactive session", "project", e.name, "session_key", ccKey,
			"agent", agent.Name(), "error", diagnostic, "elapsed", startElapsed)
		e.emitEvent(HookEvent{
			Event:      HookEventError,
			SessionKey: sessionKey,
			Platform:   p.Name(),
			Error:      "failed to start session: " + diagnostic,
		})
		newState := &interactiveState{
			platform: p, replyCtx: replyCtx, agent: agent, eventsNeedResync: true,
			startErr: diagnostic, startErrNotice: agentStartupNotice(e.i18n, err, diagnostic),
		}
		adoptPendingMessages(placeholder, newState, false)
		e.interactiveStates[sessionKey] = newState
		return newState
	}

	if startElapsed >= slowAgentStart {
		slog.Warn("slow agent session start", "elapsed", startElapsed, "agent", agent.Name(), "session_id", startSessionID)
	}

	if input != nil {
		_, supported := agentSession.(StrictResumeSession)
		if agentSession == nil || !supported || agentSession.CurrentSessionID() != input.expectedID {
			if agentSession != nil {
				_ = agentSession.Close()
			}
			placeholder.startErr = "strict resume returned a different or unsupported session"
			return placeholder
		}
	}

	// Surface any startup warning (e.g. permission mode downgrade under root) to the IM user.
	if warner, ok := agentSession.(StartupWarner); ok {
		if msg := warner.StartupWarning(); msg != "" {
			e.send(inputOutputPlatform(p, input), replyCtx, msg)
		}
	}

	forked := false
	if newID := agentSession.CurrentSessionID(); newID != "" {
		// Track the latest session ID Claude reports. Each --resume forks a new
		// session_id, so the stored ID must follow the live process or a later
		// resume (after /stop or /model) would target a stale node and lose
		// context. Session naming binds only on first assignment to avoid
		// polluting sessionNames with every forked ID.
		wasEmpty := session.GetAgentSessionID() == ""
		if session.GetAgentSessionID() != newID {
			// A native fork contains the original prompt history. Keep the
			// delivery receipt for the same scope, but never copy a grant.
			if fork, ok := agentSession.(interface{ ForkedFrom() string }); ok && !startedFresh && fork.ForkedFrom() == startSessionID {
				forked = true
				session.clearApproveAll()
				session.UpdateTurnCtx(func(sent *TurnCtxSent) {
					if d := sent.delivery; d != nil && d.confirmedID == startSessionID {
						d.confirmedID = newID
					}
				})
			}
			session.SetAgentSessionID(newID, agent.Name())
			if wasEmpty {
				pendingName := session.GetName()
				if pendingName != "" && pendingName != "session" && pendingName != "default" {
					sessions.SetSessionName(newID, pendingName)
				}
			}
			sessions.Save()
		}
	}

	if startedFresh {
		// maomao fork: the new context holds none of the channel's earlier images;
		// the first turn re-attaches the recent ones (freshContextImages).
		session.MarkFreshContext()
	}
	resumeFallback := isResume && startedFresh
	if resumeFallback {
		session.clearApproveAll()
	}
	newApproveAll := startApproveAll(agent, settings)
	if recycledState == nil && !resumeFallback && session.checkApproveAll(effectiveMode, placeholder.accountHome) {
		newApproveAll = true
	}
	newState := &interactiveState{
		modelSettings:    settings,
		accountHome:      placeholder.accountHome,
		handoffID:        handoffID,
		agentSession:     agentSession,
		processClaimed:   true,
		quotaScope:       e.quotaScopeOfSession(agent, agentSession),
		platform:         p,
		replyCtx:         replyCtx,
		agent:            agent,
		session:          session,
		eventsNeedResync: true,
		approveAll:       newApproveAll,
		// a resume asked for (isResume) that fell back to a fresh session
		resumeStartFailed: resumeFallback,
	}
	adoptPendingMessages(placeholder, newState, !resumeFallback && !forked)
	e.interactiveStates[sessionKey] = newState

	slog.Info("session spawned", "session_key", sessionKey, "agent_session", session.GetAgentSessionID(), "is_resume", !startedFresh, "elapsed", startElapsed)

	e.emitEvent(HookEvent{
		Event:      HookEventSessionStarted,
		SessionKey: sessionKey,
		Platform:   p.Name(),
		Extra: map[string]any{
			"agent_session_id": session.GetAgentSessionID(),
			"is_resume":        !startedFresh,
		},
	})

	return newState
}

func agentStartupNotice(i18n *I18n, err error, diagnostic string) string {
	if runtime.GOOS == "windows" {
		const privilegeNotHeld = syscall.Errno(1314) // ERROR_PRIVILEGE_NOT_HELD
		var linkErr *os.LinkError
		if errors.As(err, &linkErr) && linkErr.Op == "symlink" && errors.Is(linkErr, privilegeNotHeld) {
			return i18n.T(MsgAgentStartupSymlinkPrivilege)
		}
	}
	line := strings.Join(strings.Fields(diagnostic), " ")
	runes := []rune(line)
	if len(runes) <= 200 {
		return line
	}
	// Keep the operation at the beginning and the underlying cause at the end.
	return string(runes[:60]) + " … " + string(runes[len(runes)-137:])
}

// cleanupInteractiveState removes the interactive state for the given session key
// and closes its agent session. When an expected state is provided, cleanup is
// skipped if the map entry has been replaced by a different state — this prevents
// a stale goroutine (still running after /new created a fresh Session object and
// a new turn started on it) from accidentally destroying the replacement state.
//
// IMPORTANT: The state is deleted from the map AFTER the agent session is closed
// to avoid race conditions where concurrent requests see an empty map while the
// agent session is still being shut down (which can take up to 130s for Stop hooks).
func (e *Engine) cleanupInteractiveState(sessionKey string, expected ...*interactiveState) {
	e.interactiveMu.Lock()
	if len(expected) == 0 {
		if op := e.nativeCompactions[sessionKey]; op != nil {
			op.cancel()
		}
	}
	state, ok := e.interactiveStates[sessionKey]
	if len(expected) > 0 && expected[0] != nil && state != expected[0] {
		// Another turn has already replaced the state — skip cleanup.
		e.interactiveMu.Unlock()
		return
	}
	// Capture the agent session and nil it out atomically to prevent a
	// concurrent cleanup (without expected) from closing the same session.
	var agentSession AgentSession
	if ok && state != nil {
		state.mu.Lock()
		agentSession = state.agentSession
		state.agentSession = nil
		if state.agentSessionIdleCancel != nil {
			state.agentSessionIdleCancel()
			state.agentSessionIdleCancel = nil
		}
		state.mu.Unlock()
	}
	e.interactiveMu.Unlock()

	// Notify senders of any queued messages that will never be processed.
	if ok && state != nil {
		// Stop unsolicited reader before marking stopped to avoid goroutine leak.
		e.stopUnsolicitedReader(state)

		state.markStopped()

		// Resolve any pending permission so the reader goroutine (or event
		// loop) does not block on <-pending.Resolved forever.
		state.mu.Lock()
		pending := state.pending
		state.pending = nil
		state.mu.Unlock()
		if pending != nil {
			pending.resolve()
		}

		e.notifyDroppedQueuedMessages(state, fmt.Errorf("session reset"))
	}

	// Close the agent session BEFORE deleting from the map.
	// This prevents race conditions where /stop during cleanup sees
	// an empty map and reports "No execution in progress" while
	// the agent session Close() is still blocking (up to 130s).
	if agentSession != nil {
		e.closeAgentSessionWithTimeout(sessionKey, agentSession)
		notifyUndeliveredMidTurnMessages(e, state, agentSession)
	}

	// Now delete the state from the map after the session is closed.
	e.interactiveMu.Lock()
	// Re-check that the state hasn't been replaced during the close: delete only the state this
	// cleanup found. #2851: a reset with no expected state closed a process for two minutes, a new
	// turn started its own state in that window, and the delete dropped it without closing it; the
	// next message then started a second process for the same session.
	currentState, currentOk := e.interactiveStates[sessionKey]
	if currentOk && currentState != state {
		// Another turn has replaced the state during our close — don't delete it.
		e.interactiveMu.Unlock()
		return
	}
	delete(e.interactiveStates, sessionKey)
	e.interactiveMu.Unlock()
}

// scheduledRunEnv adds to env, the role env of the agent process started for the interactive key
// sessionKey, whether that process is a scheduled run. A cron/timer run in a session of its own
// (new_per_run) shares CC_SESSION_KEY with its chat, so hooks could not tell it from the chat's
// own session; CC_SCHEDULED_RUN=1 says it is a scheduled run (#2271: the chat-only "small edits"
// hook made a judge run rewrite its whole judgment file).
func scheduledRunEnv(env []string, sessionKey string) []string {
	if isScheduledSideKey(sessionKey) {
		env = append(env, "CC_SCHEDULED_RUN=1")
	}
	return env
}

// emitMessageEvent puts a message that starts a turn on the event stream; queued ones go on it when the
// session takes them in (emitQueuedMessageEvent; #2410: they were not on it, so a seal could not tell which
// corrections the person wrote).
// human: a person sent it (not a teammate bot, guest, timer or cron).
func emitMessageEvent(e *Engine, msg *Message) {
	if msg.eventEmitted { // #3160: a queued message is on the stream from admission already
		return
	}
	trig := turnTriggerOf(msg)
	human := msg.steersWork() && trig == TurnTriggerUser
	data := map[string]any{"user": msg.UserName, "trigger": trig, "human": human}
	if human && msg.Reference != nil && msg.Reference.ID != "" && msg.Reference.Full != "" {
		data["reply_digest"] = taskRequestDigest(msg.Reference.Full)
	}
	e.emitStreamEvent(StreamEventMessage, msg.SessionKey, msg.Content, data)
}

// emitQueuedHumanMessageEvent puts a person's message on the event stream when the busy session
// accepts it into the queue (#3160). Waiting behind a turn is not a turn: queued messages used to
// reach the stream only when a turn took them in (emitQueuedMessageEvent), so a bridge restarted
// first folded them into the resume prompt and no message event ever named the person or their
// words — th give could not find the real request (#3160, 12-15 18:48).
//
// The event names the chat it came in on and its project, marks it human with the sender, and
// carries request_digest for this message under data (an identity for the same message). The
// top-level RequestDigest is deliberately left empty: contrib/lead/_dispatch.py substitutes that
// field with the same words looked up in the session history, and a message that never started a
// turn has no such history after a restart — setting it would empty exactly the words this event
// exists to keep. The text is cut to streamEventMaxText like every other message event.
func (e *Engine) emitQueuedHumanMessageEvent(q *queuedMessage) {
	if e == nil || e.dataDir == "" || q == nil || !q.human || q.fromBot {
		return
	}
	sessionKey := q.msgSessionKey
	if sessionKey == "" {
		sessionKey = q.channelKey
	}
	data := map[string]any{"user": q.userName, "trigger": TurnTriggerUser, "human": true, "queued": true,
		"request_digest": taskRequestDigest(q.content)}
	if q.reference != nil && q.reference.ID != "" && q.reference.Full != "" {
		data["reply_digest"] = taskRequestDigest(q.reference.Full)
	}
	if q.messageID != "" {
		data["msg_id"] = q.messageID
	}
	ev := StreamEvent{Type: StreamEventMessage, Project: e.name, SessionKey: sessionKey, Source: "bridge",
		Text: q.content, Data: data}
	var err error
	if q.messageID == "" { // no stable identity: every message is its own
		err = AppendStreamEvent(e.dataDir, ev)
	} else {
		key := strings.Join([]string{e.dataDir, e.name, sessionKey, q.messageID}, "\x00")
		_, err = appendStreamEventOnce(key, e.dataDir, ev)
	}
	if err != nil {
		slog.Debug("event stream: queued message append failed", "project", e.name, "error", err)
		return
	}
	// Written now, or by an earlier delivery of this same message: either way the stream has it.
	q.eventEmitted = true
}

// emitQueuedMessageEvent is emitMessageEvent for a queued message when the running session takes it in
// (its content final: a timer's backfill is added at dequeue). The role status is left as the turn set it.
func emitQueuedMessageEvent(e *Engine, sessionKey string, q *queuedMessage) {
	if e == nil || e.dataDir == "" {
		return
	}
	if q.eventEmitted { // #3160: a person's message already landed when it was queued
		return
	}
	if q.msgSessionKey != "" { // the key the message came in on, as emitMessageEvent uses
		sessionKey = q.msgSessionKey
	}
	data := map[string]any{"user": q.userName, "trigger": queuedTurnTrigger(q), "human": q.human, "queued": true}
	if err := AppendStreamEvent(e.dataDir, StreamEvent{Type: StreamEventMessage, Project: e.name, SessionKey: sessionKey,
		Source: "bridge", Text: q.content, Data: data}); err != nil {
		slog.Debug("event stream: append failed", "project", e.name, "error", err)
	}
}
