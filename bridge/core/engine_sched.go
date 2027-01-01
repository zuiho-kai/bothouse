package core

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// cronQuotaExhausted skips a prompt cron job while the project's quota verdict is
// "exhausted" even though no reset time is recorded (probe_status=exhausted,
// cooling_until zero). Without it such a job started the agent every minute and
// each run died (2026-12-03: 412 empty-response failures). The verdict ends the
// way it always does: the probe in quotaTick, or a real answered turn. This is
// the one entry for both the schedule and `cron exec`. Shell jobs never reach it.
// One info line per job per exhausted period; no error, no failure record.
var cronQuotaSkipLog sync.Map // project+job id -> true: its skip in this exhausted period is already logged

func cronQuotaExhausted(e *Engine, job *CronJob) bool {
	return cronScopeExhausted(e, job, e.admissionQuotaScope(e.agent, job.SessionKey))
}

func cronScopeExhausted(e *Engine, job *CronJob, scope quotaScope) bool {
	logKey := e.name + "/" + job.ID
	if !quotaProbeExhausted(e, scope) {
		cronQuotaSkipLog.Delete(logKey)
		return false
	}
	if cronQuotaTrial(e, scope, time.Now()) {
		slog.Info("quota exhausted: cron job let through as the hourly trial", "project", e.name, "job", job.ID)
		cronQuotaSkipLog.Delete(logKey)
		return false
	}
	if _, logged := cronQuotaSkipLog.LoadOrStore(logKey, true); !logged {
		slog.Info("quota exhausted: cron skipped until the quota is available again", "project", e.name, "job", job.ID)
	}
	return true
}

// Configured targets can receive messages before any session exists.
func proactiveSessionTargets(platforms []Platform) []ProactiveSessionTarget {
	targets := []ProactiveSessionTarget{}
	for _, p := range platforms {
		provider, ok := p.(ProactiveSessionKeyProvider)
		if !ok {
			continue
		}
		for _, key := range provider.ProactiveSessionKeys() {
			targets = append(targets, ProactiveSessionTarget{SessionKey: key, Platform: p.Name()})
		}
	}
	return targets
}

// cronQuotaOut says why e has no model quota for sessionKey right now ("" = it
// has): a cooldown with a deadline, or an exhausted verdict without one (Grok
// gives no reset time). Used by manual runs and by the failure wake (#2877).
func cronQuotaOut(e *Engine, sessionKey string) string {
	if e == nil {
		return ""
	}
	scope := e.admissionQuotaScope(e.agent, sessionKey)
	return cronScopeOut(e, scope, e.capacityWait(scope))
}

func cronScopeOut(e *Engine, scope quotaScope, wait time.Duration) string {
	if wait > 0 {
		return "is cooling down until " + time.Now().Add(wait).Local().Format("01-02 15:04")
	}
	if quotaProbeExhausted(e, scope) {
		return "has its quota exhausted (no reset time known)"
	}
	return ""
}

func validateCronTarget(e *Engine, job *CronJob) error {
	guidance := func() string {
		if targets := proactiveSessionTargets(e.Platforms()); len(targets) > 0 {
			return e.i18n.Tf(MsgCronSessionTargetExample, targets[0].SessionKey)
		}
		return e.i18n.T(MsgCronSessionTargetPickExisting)
	}
	if strings.TrimSpace(job.SessionKey) == "" {
		return errors.New(e.i18n.Tf(MsgCronSessionKeyRequired, guidance()))
	}
	targetPlatform, platformName, sessionKey := e.sessionKeyPlatform(job.SessionKey)
	if targetPlatform == nil {
		return errors.New(e.i18n.Tf(MsgCronSessionPlatformInvalid, job.SessionKey, platformName, e.name, guidance()))
	}
	rc, ok := targetPlatform.(ReplyContextReconstructor)
	if !ok {
		return errors.New(e.i18n.Tf(MsgCronSessionPlatformPassive, job.SessionKey, platformName, guidance()))
	}
	if job.Mute && job.IsShellJob() {
		// Muted shell jobs never send; their key only anchors the project/workspace.
		return nil
	}
	if _, err := rc.ReconstructReplyCtx(sessionKey); err != nil {
		return errors.New(e.i18n.Tf(MsgCronSessionContextInvalid, job.SessionKey, guidance()))
	}
	return nil
}

// A replay must not post a second start notice. Next dispatches this callback
// only after admitting the model or shell. Existing non-Next engines notify now.
func scheduledStartNotice(e *Engine, p Platform, ctx any, desc, prompt, command string) func() {
	if desc == "" {
		desc = truncateStr(firstNonEmpty(command, prompt), 40)
	}
	send := func() { e.sendSystemNotice(p, ctx, "⏰ "+desc) }
	if e.next == nil {
		send()
		return nil
	}
	return send
}

// Removing a scheduled job withdraws work that has not started yet.
// Once dispatched, the running model or shell owns its own lifetime.
func scheduledWaitStopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

// Manual admission and execution must agree on the provider and permissions.
// An explicit work directory takes priority over the channel's normal route.
func cronJobRoute(e *Engine, job *CronJob, p Platform, key string) (messageRoute, error) {
	if job.WorkDir != "" {
		agent, sessions, err := e.getOrCreateWorkspaceAgent(job.WorkDir)
		if err == nil {
			return messageRoute{agent: agent, sessions: sessions, workspace: job.WorkDir}, nil
		}
		if job.Executor != "" {
			return messageRoute{}, fmt.Errorf("cron executor workspace: %w", err)
		}
		slog.Warn("cron: workspace agent creation failed, using channel route",
			"work_dir", job.WorkDir, "session_key", key, "error", err)
	}
	return sessionRoute(e, p, key), nil
}

// ExecuteCronJob runs a cron job by injecting a synthetic message into the engine.
// It finds the platform that owns the session key, reconstructs a reply context,
// and processes the message as if the user sent it.
func (e *Engine) ExecuteCronJob(job *CronJob) error {
	if scheduledWaitStopped(job.waitStop) {
		return context.Canceled
	}
	// Same as the scheduler (cron.go): a shell job does not use the model (#1492).
	if !job.IsShellJob() && job.Executor == "" {
		if until := e.quotaCoolingFor(e.admissionQuotaScope(e.agent, job.SessionKey)); !until.IsZero() {
			slog.Info("quota cooldown: cron skipped", "project", e.name, "job", job.ID, "cooling_until", until)
			return nil
		}
		if cronQuotaExhausted(e, job) {
			return nil
		}
	}
	if e.IsPaused() {
		return fmt.Errorf("engine %q is paused", e.name)
	}
	if job.Poll && job.IsShellJob() {
		// A poll always runs its check. A non-empty result may also start a model turn.
		var wake *CronJob
		err := nextShell(e, "", job.occurrenceKey(), func() error {
			var err error
			wake, err = e.pollCronJob(job)
			return err
		})
		if err != nil || wake == nil {
			return err
		}
		job = wake
	}
	if !job.Mute && isTestJob(job.Description, job.Prompt) {
		// test work never posts in a chat (core/test_noise.go)
		j := *job
		j.Mute = true
		job = &j
		slog.Info("cron: test job runs muted", "job", job.ID, "desc", job.Description)
	}
	// #1857: scheduled prompt jobs go through the proactive outbox — frequent ones share a per-chat
	// budget and back off when nobody answers; #2313: they run first and are judged at the door.
	var proactiveIDs []string
	if ob := e.outbox(); job.resumeCron == nil && !job.IsShellJob() && !job.IsEventJob() && ob != nil {
		if ok, why := ob.admit(job, proactiveChat(job.SessionKey)); !ok {
			slog.Info("proactive: cron run skipped", "project", e.name, "job", job.ID, "desc", job.Description, "why", why)
			return nil
		}
		// #2313: a frequent job runs first and is judged when it posts; its prompt carries the rule.
		job, proactiveIDs = ob.judgePrompt(job, proactiveChat(job.SessionKey)), []string{job.ID}
	}
	check := !job.Mute && isCheckJob(job.Description, job.Prompt)
	if job.resumeCron == nil {
		e.emitEvent(HookEvent{
			Event:      HookEventCronTriggered,
			SessionKey: job.SessionKey,
			Content:    job.Prompt,
			Extra:      map[string]any{"job_id": job.ID, "job_description": job.Description},
		})
	}

	sessionKey := job.SessionKey
	targetPlatform, platformName, resolvedKey := e.sessionKeyPlatform(sessionKey)
	if targetPlatform == nil {
		return fmt.Errorf("platform %q not found for session %q", platformName, sessionKey)
	}
	sessionKey = resolvedKey

	rc, ok := targetPlatform.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q does not support proactive messaging (cron)", platformName)
	}

	runSessionKey := sessionKey
	var replyCtx any
	var err error
	if job.resumeCron != nil {
		runSessionKey = job.resumeCron.SessionKey
	} else if !job.Mute {
		if resolver, ok := targetPlatform.(CronReplyTargetResolver); ok {
			resolvedSessionKey, resolvedReplyCtx, err := resolver.ResolveCronReplyTarget(sessionKey, cronRunTitle(job))
			if err != nil {
				if !errors.Is(err, ErrNotSupported) {
					return fmt.Errorf("resolve cron reply target: %w", err)
				}
			} else {
				if resolvedSessionKey != "" {
					runSessionKey = resolvedSessionKey
				}
				if resolvedReplyCtx != nil {
					replyCtx = resolvedReplyCtx
				}
			}
		}
	}
	if replyCtx == nil {
		replyCtx, err = rc.ReconstructReplyCtx(runSessionKey)
		if err != nil {
			if !job.Mute || !job.IsShellJob() {
				return fmt.Errorf("reconstruct reply context: %w", err)
			}
			// a muted shell job posts nothing, so it needs no chat to reply in: the setup wizard's wiki jobs on
			// cloud_web are anchored to a session no one chats in (core/setup_wizard.go cloudWebWikiSession)
			replyCtx = nil
		}
	}

	// Wrap platform to discard all outgoing messages when muted
	effectivePlatform := targetPlatform
	if job.Mute {
		effectivePlatform = &mutePlatform{targetPlatform}
	}

	var notify func()
	if job.resumeCron == nil && !job.Mute && !check && (e.cronScheduler == nil || !e.cronScheduler.IsSilent(job)) {
		notify = scheduledStartNotice(e, targetPlatform, replyCtx, job.Description, job.Prompt, job.Exec)
	}

	if scheduledWaitStopped(job.waitStop) {
		return context.Canceled
	}
	if job.IsShellJob() {
		return nextShell(e, platformName, job.occurrenceKey(), func() error {
			if notify != nil {
				notify()
			}
			if check {
				return e.runQuietOKShell(effectivePlatform, replyCtx, job.ID, job.Description, job.SessionKey, job.WorkDir, func(p Platform) error {
					return e.executeCronShell(p, replyCtx, job)
				})
			}
			return e.executeCronShell(effectivePlatform, replyCtx, job)
		})
	}

	content := job.Prompt
	if check && job.resumeCron == nil {
		content += e.i18n.TPrompt(MsgPromptCheckJob)
	}
	if strings.HasPrefix(content, "/") {
		parts := strings.Fields(content)
		if len(parts) > 0 {
			cmd := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
			if skill := e.skills.Resolve(cmd); skill != nil {
				content = BuildSkillInvocationPrompt(skill, parts[1:])
			}
		}
	}

	msg := &Message{
		nextStarted:  notify,
		turnTrigger:  TurnTriggerCron,
		nextEvent:    job.occurrenceKey(),
		cronJobID:    job.ID,
		SessionKey:   sessionKey,
		Platform:     platformName,
		UserID:       "cron",
		UserName:     "cron",
		Content:      content,
		ReplyCtx:     replyCtx,
		ModeOverride: job.Mode,
		// Only a workspace run needs task context.
		TurnCtx:      true,
		TurnCtxQuery: content,
		boardLabel:   "⏰ " + boardJobDesc(job.Description, job.Prompt, job.Exec), // maomao fork: channel task board
	}

	route, err := cronJobRoute(e, job, targetPlatform, sessionKey)
	if err != nil {
		return err
	}
	agent, sessions, workspaceDir := route.agent, route.sessions, route.workspace

	model := job.Model
	if job.Executor != "" {
		pin := &cronPin{JobID: job.ID, Executor: job.Executor, Target: job.SessionKey, Dir: roleWorkDir(agent), Mute: job.Mute}
		if en := job.resumeCron; en != nil {
			if en.CronPin.Dir != pin.Dir {
				return fmt.Errorf("%w: cron executor workspace changed", errCronPinObsolete)
			}
			msg.resumedFrom, msg.resumeNoProgress = en.TurnID, en.NoProgressCount
			if !en.Held {
				msg.resumeNoProgress++
			}
		}
		agent, err = newCronExecutor(e, job, agent, sessionKey)
		if err != nil {
			return err
		}
		defer agent.Stop()
		defer agentStartLocks.Delete(agent)
		// The channel's pending model and permission overrides belong to the
		// original CLI. The isolated worker has already mapped its access.
		msg.cronPin, msg.ModeOverride, model = pin, "", modelOf(agent)
		scope := e.admissionQuotaScope(agent)
		if !e.quotaCoolingFor(scope).IsZero() || cronScopeExhausted(e, job, scope) {
			return ErrCronQuotaExhausted
		}
	}

	useNewSession := false
	if e.cronScheduler != nil {
		useNewSession = e.cronScheduler.UsesNewSession(job)
	} else {
		useNewSession = job.UsesNewSessionPerRun()
	}

	if useNewSession {
		msg.SessionKey = runSessionKey
		session := sessions.NewSideSession(runSessionKey, "cron-"+job.ID)
		if !session.TryLock() {
			return fmt.Errorf("session %q is busy", runSessionKey)
		}
		if scheduledWaitStopped(job.waitStop) {
			session.UnlockWithoutUpdate()
			return context.Canceled
		}
		// maomao fork: scheduled turns show on the team status board too; a side session gets its own
		// key so it does not replace the main session's entry.
		teamMsg := *msg
		teamMsg.SessionKey = runSessionKey + "#cron:" + session.ID
		e.teamNoteTurn(&teamMsg, session)
		iKey := fmt.Sprintf("%s#cron:%s", runSessionKey, session.ID)
		if workspaceDir != "" {
			iKey = workspaceDir + ":" + iKey
		}
		prevHistLen := session.HistoryLen()
		e.noteScheduledTurn(job.scheduledRunID(), iKey)
		e.setTurnModel(iKey, model)
		endProactive := e.startProactiveRun(proactiveIDs, sessionKey, runSessionKey, msg.SessionKey)
		e.processInteractiveMessageWith(effectivePlatform, msg, session, agent, sessions, iKey, workspaceDir, runSessionKey)
		endProactive()
		e.setTurnModel(iKey, "")
		e.forgetScheduledTurn(job.scheduledRunID(), iKey)
		e.cleanupSideRunState(iKey)
		if err := scheduledTurnResult(e, msg, iKey); err != nil {
			return err
		}
		if msg.restartHeld {
			slog.Info("cron: run held for the restart, the next process runs it", "id", job.ID, "session", runSessionKey)
			return nil
		}
		if msg.capacityHeld {
			// deferForCapacity already told the channel this run is skipped.
			slog.Warn("cron: model cooling down, run skipped", "id", job.ID, "session", runSessionKey)
			return nil
		}
		end := turnEndOf(msg, session)
		if !job.Mute && turnDelivered(end, prevHistLen) {
			e.proactiveDelivered(proactiveIDs, runSessionKey)
		}
		// Empty-response detection via session history delta: processInteractiveMessageWith
		// always adds a "user" entry (prevHistLen+1), then an "assistant" entry on success
		// (prevHistLen+2). This approach correctly detects empty responses across all
		// delivery modes (plain text, cards, rich cards, DingTalk AI streaming) because
		// AddHistory("assistant",...) is called before any platform-specific rendering path.
		// The turn-end snapshot, not the live session: a `session new --after-turn`
		// queued in this turn clears the history before this line runs.
		if (!job.Mute || msg.cronPin != nil) && !turnAnswered(end, prevHistLen) {
			return fmt.Errorf("cron job %q produced an empty response", job.ID)
		}
		return nil
	}

	session := sessions.GetOrCreateActive(sessionKey)
	iKey := sessionKey
	if workspaceDir != "" {
		iKey = workspaceDir + ":" + sessionKey
	}
	if !session.TryLock() {
		if e.next != nil {
			session, err = waitScheduledReservation(e, msg, effectivePlatform, agent, sessions, job.waitStop, nil)
			if err != nil {
				return err
			}
		} else {
			// maomao fork: a job that fires while the channel's turn is running waits in the same
			// queue as a user message and runs when that turn ends, instead of being dropped
			// (2026-10-19: 13 of 54 scheduled runs were dropped as "is busy"; user: "我这没看到").
			// Its reply goes to the channel through the queued turn; the job counts as run from here,
			// so the empty-response check below does not apply to it.
			switch e.queueScheduledTurn(effectivePlatform, targetPlatform, msg, session, sessions, iKey, agent, workspaceDir) {
			case queueAccepted:
				slog.Info("cron: session busy, job queued after current turn", "id", job.ID, "session", sessionKey)
				return nil
			case queueRejected:
				return fmt.Errorf("session %q is busy and its queue is full", sessionKey)
			}
			return fmt.Errorf("session %q is busy", sessionKey)
		}
	}
	if scheduledWaitStopped(job.waitStop) {
		session.UnlockWithoutUpdate()
		return cancelScheduledWait(e, msg, nil)
	}
	// maomao fork: scheduled turns show on the team status board too, and see the channel.
	msg.scheduledFrom = targetPlatform
	e.startScheduledTurn(msg, session)

	prevHistLen := session.HistoryLen()
	e.noteScheduledTurn(job.scheduledRunID(), iKey)
	endProactive := e.startProactiveRun(proactiveIDs, sessionKey, runSessionKey)
	e.processInteractiveMessageWith(effectivePlatform, msg, session, agent, sessions, iKey, workspaceDir, sessionKey)
	endProactive()
	e.forgetScheduledTurn(job.scheduledRunID(), iKey)
	if err := scheduledTurnResult(e, msg, iKey); err != nil {
		return err
	}
	if msg.restartHeld {
		// Journaled by the restart drain: the next process runs it, as a queued run counts as run.
		slog.Info("cron: run held for the restart, the next process runs it", "id", job.ID, "session", sessionKey)
		return nil
	}
	if msg.capacityHeld {
		// Held for re-delivery after the cooldown: the job counts as run from here, as a queued one does.
		slog.Warn("cron: model cooling down, run held for re-delivery", "id", job.ID, "session", sessionKey)
		return nil
	}
	end := turnEndOf(msg, session)
	if !job.Mute && turnDelivered(end, prevHistLen) {
		e.proactiveDelivered(proactiveIDs, sessionKey)
	}
	// Same empty-response detection as the useNewSession path above.
	if !job.Mute && !turnAnswered(end, prevHistLen) {
		return fmt.Errorf("cron job %q produced an empty response", job.ID)
	}
	return nil
}

// ExecuteTimerJob fires a one-shot timer job: resolves the platform, sends a
// notification (unless muted), and either runs a shell command or injects a
// synthetic message into the agent session.
// timerPlatformReadyTimeout bounds how long a due timer waits for an async platform
// (Discord) to connect. Source: local3 patch after 2026-10-23 00:31, when a timer due
// at startup fired before the Discord session existed and the nil session panicked the bridge.
var timerPlatformReadyTimeout = 2 * time.Minute

// errTimerPlatformNotReady marks a timer run skipped because its async platform never
// became ready within timerPlatformReadyTimeout. The scheduler re-queues the job
// instead of marking it fired, so it runs once the platform connects.
var errTimerPlatformNotReady = errors.New("timer platform not ready")

// errTimerSessionBusy: an acceptance wake found its chat session mid-turn and must switch its model
// first (#2371); the scheduler tries again shortly instead of marking it fired.
var errTimerSessionBusy = errors.New("timer session busy")

// errTimerQuotaCooling marks a prompt timer run skipped because the model is in a
// quota cooldown: the job did not run, so it must not be recorded as fired (#1492).
var errTimerQuotaCooling = errors.New("timer skipped: provider cooldown")

func (e *Engine) waitTimerPlatformReady(p Platform) error {
	if _, async := p.(AsyncRecoverablePlatform); !async {
		return nil
	}
	deadline := time.Now().Add(timerPlatformReadyTimeout)
	for e.lookupReadyPlatform(p.Name()) == nil {
		if e.ctx.Err() != nil {
			return fmt.Errorf("engine stopping before platform %q was ready", p.Name())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("platform %q not ready after %s: %w", p.Name(), timerPlatformReadyTimeout, errTimerPlatformNotReady)
		}
		time.Sleep(200 * time.Millisecond) // source: local3 patch poll interval
	}
	return nil
}

// WaitPlatformsReady is for a project loaded into a running service: Start returns before an async
// platform (Discord, cloud_web, …) has connected, so this waits until every async platform reports
// ready. It fails on the first connect error one of them reports (startup would keep retrying in
// the background; a role added from the panel should say why it is not online instead), or when
// one is still not ready after timeout.
func (e *Engine) WaitPlatformsReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var waiting Platform
		e.platformLifecycleMu.Lock()
		for _, p := range e.platforms {
			if _, async := p.(AsyncRecoverablePlatform); !async || e.platformReady[p] {
				continue
			}
			if err := e.platformConnectErr[p]; err != nil {
				e.platformLifecycleMu.Unlock()
				return fmt.Errorf("platform %s: %w", p.Name(), err)
			}
			waiting = p
			break
		}
		e.platformLifecycleMu.Unlock()
		if waiting == nil {
			return nil
		}
		if e.ctx.Err() != nil {
			return fmt.Errorf("engine stopping before platform %q was ready", waiting.Name())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("platform %q not connected after %s", waiting.Name(), timeout)
		}
		time.Sleep(200 * time.Millisecond) // source: the poll interval of waitTimerPlatformReady above
	}
}

// PlatformReadyTimeout is how long WaitPlatformsReady is given by hot loading: the same wait a
// timer job gives an async platform (timerPlatformReadyTimeout).
func PlatformReadyTimeout() time.Duration { return timerPlatformReadyTimeout }

// sessionKeyPlatform resolves the platform a stored session key runs on: nil when this
// engine has no such platform. In multi-workspace mode the key may be prefixed with the
// workspace path ("/home/user/project:slack:C123:U456"); the returned key drops it.
func (e *Engine) sessionKeyPlatform(sessionKey string) (Platform, string, string) {
	platformName := ""
	if idx := strings.Index(sessionKey, ":"); idx > 0 {
		platformName = sessionKey[:idx]
	}
	for _, p := range e.platforms {
		if p.Name() == platformName {
			return p, platformName, sessionKey
		}
	}
	// Multi-workspace fallback: strip workspace prefix from session key.
	for _, p := range e.platforms {
		needle := ":" + p.Name() + ":"
		if idx := strings.Index(sessionKey, needle); idx >= 0 {
			return p, p.Name(), sessionKey[idx+1:]
		}
	}
	return nil, platformName, sessionKey
}

func (e *Engine) ExecuteTimerJob(job *TimerJob) error {
	if scheduledWaitStopped(job.waitStop) {
		return context.Canceled
	}
	if followSuperseded(e, job, true) || staleGoalReview(e, job) {
		return nil
	}
	if job.OwnerOnly && job.ReportID != "" && peerBusyOn(e, job.SessionKey) {
		return errTimerSessionBusy
	}
	if job.TaskReview != nil {
		prepared, err := e.prepareTaskReview(job, time.Now())
		if err != nil {
			return err
		}
		if prepared == nil {
			return nil
		}
		job = e.taskReviewSessionAtRun(prepared)
	}
	job = e.withGuardLiveStatus(job, time.Now()) // #1067: backstop prompt carries team watch's live state
	// A shell job never calls the model, so a model cooldown is no reason to skip it
	// (the scheduler already exempts it, timer.go executeJob). A prompt job is not
	// done when it was skipped: report it, so the scheduler runs it after the
	// cooldown instead of recording it as fired (#1492).
	if !job.IsShellJob() {
		if until := e.quotaCoolingFor(e.admissionQuotaScope(e.agent, job.SessionKey)); !until.IsZero() {
			slog.Info("quota cooldown: timer skipped", "project", e.name, "job", job.ID, "cooling_until", until)
			return errTimerQuotaCooling
		}
	}
	if e.IsPaused() {
		return fmt.Errorf("engine %q is paused", e.name)
	}
	if !job.Mute && !job.Handoff && job.resume == nil && isTestJob(job.Description, job.Prompt) {
		// test work never posts in a chat (core/test_noise.go)
		j := *job
		j.Mute = true
		job = &j
		slog.Info("timer: test job runs muted", "job", job.ID, "desc", job.Description)
	}
	check := !job.Mute && !job.Handoff && job.resume == nil && isCheckJob(job.Description, job.Prompt)
	e.emitEvent(HookEvent{
		Event:      HookEventTimerTriggered,
		SessionKey: job.SessionKey,
		Content:    job.Prompt,
		Extra:      map[string]any{"job_id": job.ID, "job_description": job.Description},
	})

	targetPlatform, platformName, sessionKey := e.sessionKeyPlatform(job.SessionKey)
	if targetPlatform == nil {
		return fmt.Errorf("platform %q not found for session %q", platformName, sessionKey)
	}
	if err := e.waitTimerPlatformReady(targetPlatform); err != nil {
		return err
	}

	rc, ok := targetPlatform.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q does not support proactive messaging (timer)", platformName)
	}

	runSessionKey := sessionKey
	var replyCtx any
	var err error
	if !job.Mute {
		if resolver, ok := targetPlatform.(CronReplyTargetResolver); ok {
			resolvedSessionKey, resolvedReplyCtx, err := resolver.ResolveCronReplyTarget(sessionKey, timerRunTitle(job))
			if err != nil {
				if !errors.Is(err, ErrNotSupported) {
					return fmt.Errorf("resolve timer reply target: %w", err)
				}
			} else {
				if resolvedSessionKey != "" {
					runSessionKey = resolvedSessionKey
				}
				if resolvedReplyCtx != nil {
					replyCtx = resolvedReplyCtx
				}
			}
		}
	}
	if replyCtx == nil {
		replyCtx, err = rc.ReconstructReplyCtx(runSessionKey)
		if err != nil {
			return fmt.Errorf("reconstruct reply context: %w", err)
		}
	}
	replyCtx = e.recordReplyTask(targetPlatform, replyCtx, job.ReplyBoard)

	effectivePlatform := targetPlatform
	if job.Mute {
		effectivePlatform = &mutePlatform{targetPlatform}
	}

	// #1705: the newest channel post before this handoff's start notice; a workspace session that
	// starts a task fresh reads back from there, not the previous task's last 3 hours.
	handoffSeenMark := ""
	if job.Handoff && job.resume == nil {
		handoffSeenMark = newestChannelMsgID(targetPlatform, extractChannelID(sessionKey))
	}

	var notify func()
	if !job.Mute && job.resume == nil && !check && job.followUpBoard() == "" && (e.timerScheduler == nil || !e.timerScheduler.IsSilent(job)) {
		notify = scheduledStartNotice(e, targetPlatform, replyCtx, job.Description, job.Prompt, job.Exec)
	}

	if scheduledWaitStopped(job.waitStop) {
		return context.Canceled
	}
	if job.IsShellJob() {
		return nextShell(e, platformName, job.occurrenceKey(), func() error {
			if notify != nil {
				notify()
			}
			if check {
				return e.runQuietOKShell(effectivePlatform, replyCtx, job.ID, job.Description, job.SessionKey, job.WorkDir, func(p Platform) error {
					return e.executeTimerShell(p, replyCtx, job)
				})
			}
			return e.executeTimerShell(effectivePlatform, replyCtx, job)
		})
	}

	content := job.Prompt
	if check {
		content += e.i18n.TPrompt(MsgPromptCheckJob)
	}
	if strings.HasPrefix(content, "/") {
		parts := strings.Fields(content)
		if len(parts) > 0 {
			cmd := strings.ToLower(strings.TrimPrefix(parts[0], "/"))
			if skill := e.skills.Resolve(cmd); skill != nil {
				content = BuildSkillInvocationPrompt(skill, parts[1:])
			}
		}
	}

	content = timerUserContext(targetPlatform, sessionKey, job) + content
	if !job.Handoff && job.resume == nil {
		content += timerSourceNote // #1188
	}

	msg := &Message{
		nextStarted:     notify,
		turnTrigger:     timerTurnTrigger(job),
		nextEvent:       job.occurrenceKey(),
		SessionKey:      sessionKey,
		Platform:        platformName,
		UserID:          timerTurnUser(job),
		UserName:        timerTurnUser(job),
		Content:         content,
		ReplyCtx:        replyCtx,
		ModeOverride:    job.Mode,
		boardLabel:      "⏰ " + boardJobDesc(job.Description, job.Prompt, job.Exec), // maomao fork: channel task board
		timerJobID:      job.ID,
		handoffSeenMark: handoffSeenMark,
	}
	if job.SupplementBoard != 0 {
		msg.supplement = &supplementBinding{Board: job.SupplementBoard, Handoff: job.TaskHandoff}
	}
	// A handoff wake-up (th give, again, no) starts or resumes a whole task in a workspace
	// session. A reminder tied to a board only needs the board reference.
	if job.Handoff {
		msg.TurnCtx, msg.TurnCtxQuery = true, content
	} else if job.ReplyBoard > 0 && job.resume == nil {
		msg.TurnCtxQuery = fmt.Sprintf("#%d", job.ReplyBoard)
	}
	// #624 K4: a resume delivered through a timer job is the interrupted turn
	// carried on, not a scheduled run.
	if r := job.resume; r != nil {
		msg.turnTrigger = r.trigger
		msg.resumedFrom = r.resumedFrom
		msg.timerJobID = r.timerJobID
		msg.resumeNoProgress = r.noProgress
		msg.resumeFallback = r.fallback
		msg.authorization = r.authorization
		msg.boardLabel = "♻️ " + boardJobDesc(job.Description, job.Prompt, job.Exec)
		if r.authorization != nil && strings.HasPrefix(r.resumedFrom, "admission-") {
			return e.resumeProactiveAdmission(targetPlatform, msg)
		}
	}

	// Priority: job.WorkDir (explicit) > channel folder > workspace binding > the role's own.
	route := sessionRoute(e, targetPlatform, sessionKey)
	agent, sessions, workspaceDir := route.agent, route.sessions, route.workspace

	if job.WorkDir != "" {
		wsAgent, wsSessions, err := e.getOrCreateWorkspaceAgent(job.WorkDir)
		if err == nil {
			agent = wsAgent
			sessions = wsSessions
			workspaceDir = job.WorkDir
		} else {
			slog.Warn("timer: workspace agent creation failed, using global",
				"work_dir", job.WorkDir, "session_key", sessionKey, "error", err)
		}
	}

	useNewSession := false
	if e.timerScheduler != nil {
		useNewSession = e.timerScheduler.UsesNewSession(job)
	} else {
		useNewSession = job.UsesNewSessionPerRun()
	}

	if useNewSession {
		msg.SessionKey = runSessionKey
		session := sessions.NewSideSession(runSessionKey, "timer-"+job.ID)
		if !session.TryLock() {
			return fmt.Errorf("session %q is busy", runSessionKey)
		}
		if scheduledWaitStopped(job.waitStop) {
			session.UnlockWithoutUpdate()
			return context.Canceled
		}
		// maomao fork: scheduled turns show on the team status board too; a side session gets its own
		// key so it does not replace the main session's entry.
		teamMsg := *msg
		teamMsg.SessionKey = runSessionKey + "#timer:" + session.ID
		e.teamNoteTurn(&teamMsg, session)
		iKey := fmt.Sprintf("%s#timer:%s", runSessionKey, session.ID)
		if workspaceDir != "" {
			iKey = workspaceDir + ":" + iKey
		}
		e.noteScheduledTurn(job.ID, iKey)
		e.setTurnModel(iKey, job.Model)
		noteTurnModelIgnored(job, agent, e.name)
		e.processInteractiveMessageWith(effectivePlatform, msg, session, agent, sessions, iKey, workspaceDir, runSessionKey)
		e.setTurnModel(iKey, "")
		e.forgetScheduledTurn(job.ID, iKey)
		e.cleanupSideRunState(iKey)
		return scheduledTurnResult(e, msg, iKey)
	}

	session := sessions.GetOrCreateActive(sessionKey)
	iKey := sessionKey
	if workspaceDir != "" {
		iKey = workspaceDir + ":" + sessionKey
	}
	if !session.TryLock() {
		// #2371: an acceptance wake waits for the turn to end instead of queuing behind it: queued, it
		// would run in the light model's process; idle, the session is switched first.
		// A bound supplement must retry through the scheduler. The interactive
		// queue only stores messages and would lose its handoff check.
		if job.SupplementBoard != 0 || acceptNeedsSwitch(e, job, sessionKey, agent) || goalReviewJob(e, job) {
			return errTimerSessionBusy
		}
		// inject_if_busy: fold the prompt into the running turn, the same way a gate mid-turn
		// message is (same checks: canInjectInto); otherwise, or on failure, fall through to queuing.
		// It carries the scheduled-turn mark and sender header a new timer turn would, so it is
		// not taken for something the user just said. A handoff wake-up (#597 G25) never folds in:
		// that path skips the turn setup that opens its own progress card, so it queues instead.
		if job.InjectIfBusy && !job.Handoff && e.canInjectInto(agent, iKey) {
			// A send into a running conversation is a dispatch too. When it
			// declines the insert, keep this grant for the timer's own turn.
			if e.next != nil {
				msg.nextRunning, err = openNativeRun(e, nextTurnRequest(e, msg, effectivePlatform, agent))
				if err != nil {
					return err
				}
			}
			prompt := e.buildSenderPrompt(withScheduledMark(msg.Content), msg.UserID, msg.UserName, msg.Platform, msg.SessionKey, msg.ChannelKey)
			if scheduledWaitStopped(job.waitStop) {
				return cancelScheduledWait(e, msg, job.handover)
			}
			injected := injectFailed
			if session.Busy() {
				injected, err = injectWithReceipt(e, nil, iKey, preTurnInput{content: prompt, replyCtx: msg.ReplyCtx})
				if run := msg.nextRunning; run != nil && errors.Is(err, ErrMidTurnUnconfirmed) {
					// The peer may already be acting on this reminder. Never defer it.
					run.Status, run.Reason = "failed", "delivery_unconfirmed"
					return errors.Join(ErrMidTurnUnconfirmed, finishNativeRun(e, run))
				}
			}
			if injected == injectSent {
				if notify != nil {
					notify()
				}
				slog.Info("timer: session busy, job injected into current turn", "id", job.ID, "session", sessionKey)
				if run := msg.nextRunning; run != nil {
					run.Status = "done"
					return finishNativeRun(e, run)
				}
				return nil
			}
			// The agent did not take the insert. A persisted timer must be
			// queued again before it waits, or handover treats it as executed.
			if run := msg.nextRunning; run != nil && strings.HasPrefix(msg.nextEvent, "timer:") {
				req := *run
				req.Op, req.Reason = "defer", "persistent_timer"
				ticket, err := openNativeRun(e, req)
				if err != nil {
					return err
				}
				if ticket.ID != run.ID || ticket.Revision != run.Revision+1 {
					return errNextUnavailable
				}
				msg.nextTicket, msg.nextRunning = ticket, nil
			}
		}
		if e.next != nil {
			session, err = waitScheduledReservation(e, msg, effectivePlatform, agent, sessions, job.waitStop, job.handover)
			if err != nil {
				return err
			}
		} else {
			// maomao fork: queued behind the running turn like a cron job (see ExecuteCronJob).
			switch e.queueScheduledTurn(effectivePlatform, targetPlatform, msg, session, sessions, iKey, agent, workspaceDir) {
			case queueAccepted:
				slog.Info("timer: session busy, job queued after current turn", "id", job.ID, "session", sessionKey)
				return nil
			case queueRejected:
				return fmt.Errorf("session %q is busy and its queue is full", sessionKey)
			}
			return fmt.Errorf("session %q is busy", sessionKey)
		}
	}
	if scheduledWaitStopped(job.waitStop) {
		session.UnlockWithoutUpdate()
		return cancelScheduledWait(e, msg, job.handover)
	}
	if job.SupplementBoard != 0 && !currentSupplement(e, job) {
		session.UnlockWithoutUpdate()
		if job.resume != nil {
			// Reassignment while replay waited is final, not a retryable delivery error.
			retireStaleSupplement(e, job.resume.resumedFrom)
			return nil
		}
		return fmt.Errorf("task #%d handoff changed before delivery", job.SupplementBoard)
	}
	if restore := applyAcceptModel(e, job, sessionKey, iKey, agent, sessions); restore != nil {
		msg.postTurnRestore = sync.OnceFunc(restore)
		defer msg.postTurnRestore()
	}
	// #1562: a forward into a workspace whose last turn ended with an API error starts fresh.
	if job.Forward {
		if note := e.freshForwardAfterFailure(sessionKey, session, sessions, agent); note != "" {
			msg.Content = note + "\n\n" + msg.Content
		}
	}
	// maomao fork: scheduled turns show on the team status board too, and see the channel.
	if job.resume == nil {
		msg.scheduledFrom = targetPlatform
		e.startScheduledTurn(msg, session)
	} else {
		// A turn resumed after a bridge restart is busy work too: without this note the team
		// status file shows the session idle (sessions:null), and outing-tick keeps queueing
		// into it until the queue is full (2026-10-26). No backfill: the resume prompt has it.
		e.teamNoteTurn(msg, session)
	}

	e.noteScheduledTurn(job.ID, iKey)
	e.processInteractiveMessageWith(effectivePlatform, msg, session, agent, sessions, iKey, workspaceDir, sessionKey)
	e.forgetScheduledTurn(job.ID, iKey)
	return scheduledTurnResult(e, msg, iKey)
}

var errScheduledDuplicate = errors.New("scheduled task already accepted")

func scheduledTurnResult(e *Engine, msg *Message, key string) error {
	// A failed session start never took the reservation. A cooldown, on the
	// other hand, handed it off to the deferred turn.
	if (msg.nextTicket != nil || msg.nextRunning != nil) && !msg.capacityHeld {
		cancelNextReservation(e, msg.nextTicket)
		cancelNextReservation(e, msg.nextRunning)
		if msg.nextErr == nil {
			return errors.New("scheduled turn did not start")
		}
	}
	if msg.nextErr != nil {
		return msg.nextErr
	}
	return takeTurnSpendStop(e, key)
}

// Next owns the pending run. Keep the scheduler waiting for the actual turn
// instead of reporting success when the old interactive queue accepts it.
func waitScheduledReservation(e *Engine, msg *Message, p Platform, agent Agent, sessions *SessionManager, stop, handover <-chan struct{}) (*Session, error) {
	if msg.nextRunning == nil && msg.nextTicket == nil {
		ok, err := reserveNextTurn(e, msg, p, agent)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errScheduledDuplicate
		}
	}
	for {
		// Re-read the active session after a /new or a reset.
		session := sessions.GetOrCreateActive(msg.SessionKey)
		idle := session.lockOrWait()
		if idle == nil {
			select {
			case <-stop:
			default:
				if e.ctx.Err() == nil && !restartHolding(e) {
					return session, nil
				}
			}
			session.UnlockWithoutUpdate()
			break
		}
		select {
		case <-idle:
			continue
		case <-stop:
		case <-e.ctx.Done():
		}
		break
	}
	return nil, cancelScheduledWait(e, msg, handover)
}

func cancelScheduledWait(e *Engine, msg *Message, handover <-chan struct{}) error {
	// Only an unstarted, persisted timer survives a scheduler handover. A
	// timeout, explicit cancellation or ordinary cron must not reopen the ticket.
	select {
	case <-handover:
		if msg.nextTicket != nil && strings.HasPrefix(msg.nextEvent, "timer:") {
			releaseNextReservation(e, msg.nextTicket)
			return context.Canceled
		}
	default:
	}
	cancelNextReservation(e, msg.nextTicket)
	cancelNextReservation(e, msg.nextRunning)
	return context.Canceled
}

// queueScheduledTurn queues a cron/timer (or heartbeat/webhook) turn whose session is busy behind the running turn,
// through the same queue a user message uses. The new_per_run paths never get here: each run
// takes a fresh side session (NewSideSession), which no one else holds, so its TryLock succeeds.
// p is where replies go (muted for a muted job); target is the real platform, for the backfill
// (nil for heartbeat/webhook, which run without one).
func (e *Engine) queueScheduledTurn(p, target Platform, msg *Message, session *Session, sessions *SessionManager, iKey string, agent Agent, workspaceDir string) queueOutcome {
	// Same as the user-message path: a turn that is still starting has no state to queue into yet.
	e.ensureInteractiveStateForQueueing(iKey, p, msg.ReplyCtx)
	return e.queueForBusySession(p, msg, session, sessions, iKey, agent, workspaceDir, target)
}

// startScheduledQueuedTurn gives a queued cron/timer turn, as it starts, what ExecuteCronJob /
// ExecuteTimerJob give one they run directly: the team status note, and the channel posts it
// has not seen with the "（定时任务，回这条）" marker (cronChannelBackfill; 2026-10-17: bots are
// to keep seeing the recent channel messages). A no-op for a user message.
func (e *Engine) startScheduledQueuedTurn(q *queuedMessage, session *Session) {
	if q.scheduledFrom == nil {
		return
	}
	m := queuedToMessage(*q)
	e.startScheduledTurn(&m, session)
	q.content, q.images, q.scheduledBackfilled = m.Content, m.Images, m.scheduledBackfilled
	q.background = m.background
}

// startScheduledTurn is startScheduledQueuedTurn for a Message (a cron/timer turn re-delivered
// after a capacity cooldown). The backfill runs once per job run: after it the posts are marked
// seen and live in msg.Content, which every re-delivery carries, as gate.go does for user messages.
func (e *Engine) startScheduledTurn(msg *Message, session *Session) {
	if msg.scheduledFrom == nil {
		return
	}
	e.teamNoteTurn(msg, session)
	if msg.handoffSeenMark != "" && session.GetLastSeenMsgID() == "" { // #1705
		markSeen(msg.scheduledFrom, session, &Message{MessageID: msg.handoffSeenMark})
	}
	if !msg.scheduledBackfilled {
		e.cronChannelBackfill(msg.scheduledFrom, msg.SessionKey, session, msg)
		msg.scheduledBackfilled = true
	}
}

// setTurnMode ends the previous turn's mode override, if any, and applies mode for the turn
// about to start (maomao fork: a cron/timer job's mode must not carry over to the queued
// messages chained after it).
func (e *Engine) setTurnMode(state *interactiveState, as AgentSession, mode string) {
	e.restoreTurnMode(state)
	state.mu.Lock()
	agent := state.agent
	state.mu.Unlock()
	if restore := e.applyLiveModeOverride(agent, as, mode); restore != nil {
		state.mu.Lock()
		state.modeRestore = restore
		state.turnMode = mode
		state.mu.Unlock()
	}
}

// turnAutoApproves reports whether the permission mode in effect for state's
// current turn already grants every tool call, so permission requests that
// reach the engine without a user to ask (cron/timer turns, background events
// after a turn ends) follow it instead of being denied unconditionally. The
// turn's own override (a cron job's Mode, applied by setTurnMode) wins;
// otherwise the mode of the agent the session actually runs on (a workspace
// agent changed by /mode, not necessarily e.agent).
func (e *Engine) turnAutoApproves(state *interactiveState) bool {
	state.mu.Lock()
	turnMode, agent := state.turnMode, state.agent
	state.mu.Unlock()
	if turnMode != "" {
		return isYoloModeStr(turnMode)
	}
	if agent == nil {
		agent = e.agent
	}
	if m := state.modelSettings.Mode; m != "" {
		return isYoloModeStr(m) // the level the channel picked for this session
	}
	ma, ok := agent.(interface{ GetMode() string })
	if !ok {
		return false
	}
	return isYoloModeStr(ma.GetMode())
}

// restoreTurnMode switches back to the default mode if a turn's override is still on.
func (e *Engine) restoreTurnMode(state *interactiveState) {
	state.mu.Lock()
	restore := state.modeRestore
	state.modeRestore = nil
	state.turnMode = ""
	state.mu.Unlock()
	if restore != nil {
		restore()
	}
}

// applyLiveModeOverride switches the live agent session to mode and returns the function that
// switches it back to the default mode of agent, the agent the session runs on (a workspace
// agent may differ from e.agent; nil falls back to e.agent); nil when mode is empty or the
// switch did not happen.
func (e *Engine) applyLiveModeOverride(agent Agent, as AgentSession, mode string) (restore func()) {
	if mode == "" || as == nil {
		return nil
	}
	switcher, ok := as.(LiveModeSwitcher)
	if !ok || !switcher.SetLiveMode(mode) {
		return nil
	}
	return func() {
		defaultMode := "default"
		if agent == nil {
			agent = e.agent
		}
		if ma, ok := agent.(interface{ GetMode() string }); ok {
			if m := ma.GetMode(); m != "" {
				defaultMode = m
			}
		}
		switcher.SetLiveMode(defaultMode)
	}
}

func timerRunTitle(job *TimerJob) string {
	if job == nil {
		return "timer"
	}
	if job.Description != "" {
		return job.Description
	}
	if job.IsShellJob() {
		return truncateStr(job.Exec, 40)
	}
	return truncateStr(job.Prompt, 40)
}

// scheduledShellContext returns the context for a cron/timer exec job.
// timeout comes from CronJob/TimerJob.ExecutionTimeout(): 0 means no limit.
func scheduledShellContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(parent)
	}
	if testHookScheduledShellTimeout != nil {
		timeout = testHookScheduledShellTimeout(timeout)
	}
	return context.WithTimeout(parent, timeout)
}

// testHookScheduledShellTimeout, when set by a test, shortens a scheduled shell job's
// own timeout so the ⏰ ⚠️ timeout branches can be exercised in milliseconds: a
// CronJob/TimerJob ExecutionTimeout is whole minutes (core/cron.go, core/timer.go).
// Production leaves it nil and uses the job's configured timeout unchanged.
var testHookScheduledShellTimeout func(time.Duration) time.Duration

var followUpTitle = regexp.MustCompile(`^到点回来看 #([0-9]+)( |$)`)

func (job *TimerJob) followUpBoard() string {
	if strings.Contains(job.Exec, "/later-fire") {
		if match := followUpTitle.FindStringSubmatch(job.Description); match != nil {
			return match[1]
		}
	}
	return ""
}

// scheduledWork owns the running turns and commands of this engine's schedulers.
type scheduledWork struct {
	scheduledTurns map[string]string // run ID -> interactive key, guarded by scheduledTurnsMu
	nextShells     atomic.Int32      // admitted or opening, through receipt delivery
	autoShellPIDs  sync.Map          // automatic shell PIDs between Start and Wait
}

// Only Next can deduplicate a scheduled shell across workers. Track the
// process itself, not the later delivery of its output or receipt.
func trackScheduledShell(e *Engine, cmd *exec.Cmd, automatic bool) func() {
	if !automatic || e.next == nil {
		return func() {}
	}
	pid := cmd.Process.Pid
	e.autoShellPIDs.Store(pid, struct{}{})
	return func() { e.autoShellPIDs.Delete(pid) }
}

func waitScheduledShell(e *Engine, cmd *exec.Cmd, pipes *sync.WaitGroup, automatic bool) <-chan struct{} {
	untrack := trackScheduledShell(e, cmd, automatic)
	done := make(chan struct{})
	go func() {
		// Drain both readers before Wait closes the pipes, or output can be truncated.
		pipes.Wait()
		_ = cmd.Wait()
		untrack()
		close(done)
	}()
	return done
}

// executeTimerShell runs a shell command for a timer job and sends the output.
func (e *Engine) executeTimerShell(p Platform, replyCtx any, job *TimerJob) error {
	workDir := job.WorkDir
	if workDir == "" {
		if wd, ok := e.agent.(interface{ GetWorkDir() string }); ok {
			workDir = wd.GetWorkDir()
		}
	}
	if workDir == "" {
		workDir, _ = os.Getwd()
	}

	cmdLabel := truncateStr(job.Exec, 60)

	ctx, cancel := scheduledShellContext(e.ctx, job.ExecutionTimeout())
	defer cancel()

	var shellCmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shellCmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", job.Exec)
	} else {
		shellCmd = exec.CommandContext(ctx, "sh", "-c", job.Exec)
	}
	shellCmd.Dir = workDir
	if e.dataDir != "" {
		// Shell jobs need the same authoritative storage root as interactive role sessions.
		shellCmd.Env = MergeEnv(shellCmd.Environ(), []string{
			"BOTHOUSE_DATA_DIR=" + e.dataDir,
			"CC_DATA_DIR=" + e.dataDir,
		})
	}
	ownScheduledShell(shellCmd)
	scheduledShellDeadline(shellCmd, ctx)
	if boardID := job.followUpBoard(); boardID != "" {
		var combined bytes.Buffer
		shellCmd.Stdout, shellCmd.Stderr = &combined, &combined
		err := shellCmd.Start()
		if err == nil {
			untrack := trackScheduledShell(e, shellCmd, true)
			err = shellCmd.Wait()
			untrack()
		}
		output := combined.Bytes()
		if err == nil && len(bytes.TrimSpace(output)) == 0 {
			return nil
		}
		if err == nil {
			err = errors.New("unexpected follow-up scheduler output")
		}
		notice := MsgFollowUpFailed
		var exitErr *exec.ExitError
		if (errors.As(err, &exitErr) && exitErr.ExitCode() == 75) || bytes.Contains(output, []byte("anti-spin guard:")) {
			notice = MsgFollowUpTooFrequent
		}
		detail := truncateStr(strings.TrimSpace(string(output)), 500)
		slog.Error("timer: follow-up not confirmed", "job", job.ID, "board", boardID, "error", err, "reason", notice, "output", detail)
		e.sendSystemNotice(p, replyCtx, fmt.Sprintf(e.i18n.TPrompt(notice), boardID))
		return fmt.Errorf("follow-up #%s: %w", boardID, err)
	}

	stdout, err := shellCmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("shell: stdout pipe: %w", err)
	}
	stderr, err := shellCmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("shell: stderr pipe: %w", err)
	}

	if err := shellCmd.Start(); err != nil {
		e.sendSystemNotice(p, replyCtx, fmt.Sprintf("⏰ ❌ `%s`\nerror: failed to start: %v", cmdLabel, err))
		return fmt.Errorf("shell: start: %w", err)
	}

	var mu sync.Mutex
	var buf bytes.Buffer

	readPipe := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 64*1024)
		for scanner.Scan() {
			mu.Lock()
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(scanner.Text())
			mu.Unlock()
		}
	}
	var pipeWg sync.WaitGroup
	pipeWg.Add(2)
	go func() { defer pipeWg.Done(); readPipe(stdout) }()
	go func() { defer pipeWg.Done(); readPipe(stderr) }()

	doneCh := waitScheduledShell(e, shellCmd, &pipeWg, true)

	select {
	case <-doneCh:
		return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir)
	case <-ctx.Done():
		killAndWait(shellCmd, doneCh)
		mu.Lock()
		output := buf.String()
		mu.Unlock()
		msg := fmt.Sprintf("⏰ ⚠️ timeout: `%s`", cmdLabel)
		if output != "" {
			msg = fmt.Sprintf("⏰ ⚠️ timeout: `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
		}
		e.sendSystemNotice(p, replyCtx, msg)
		return fmt.Errorf("shell command timed out")
	case <-time.After(quickFinishTimeout):
	}

	// Long-running command — try in-place updates. A job marked silent (no start
	// notice) announces no ⏳ progress either: a quiet success then posts nothing
	// at all, while failure, timeout and real output still post their result at
	// the end (#1031 review: the silent daily wiki check lit up ⏳→✅ anyway).
	silent := e.timerScheduler != nil && e.timerScheduler.IsSilent(job)

	var previewHandle any
	var useUpdate bool
	if !silent {
		if _, ok := p.(MessageUpdater); ok {
			if starter, ok := p.(PreviewStarter); ok {
				mu.Lock()
				output := buf.String()
				mu.Unlock()
				progressMsg := fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel)
				if output != "" {
					progressMsg = fmt.Sprintf("⏰ ⏳ `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
				}
				handle, err := starter.SendPreviewStart(e.ctx, replyCtx, progressMsg)
				if err == nil && handle != nil {
					previewHandle = handle
					useUpdate = true
				}
			}
		}
		if !useUpdate {
			e.sendSystemNotice(p, replyCtx, fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel))
		}
	}

	updateDone := make(chan struct{})
	if useUpdate {
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					mu.Lock()
					output := buf.String()
					mu.Unlock()
					msg := fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel)
					if output != "" {
						msg = fmt.Sprintf("⏰ ⏳ `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
					}
					_ = updaterFor(p).UpdateMessage(e.ctx, previewHandle, msg)
				case <-updateDone:
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	select {
	case <-doneCh:
		close(updateDone)
		if silent {
			// Nothing was announced: the no-opts finish only posts a result, so a
			// quiet success stays quiet end to end.
			return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir)
		}
		return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir, useUpdate, previewHandle)
	case <-ctx.Done():
		close(updateDone)
		killAndWait(shellCmd, doneCh)
		mu.Lock()
		output := buf.String()
		mu.Unlock()
		msg := fmt.Sprintf("⏰ ⚠️ timeout: `%s`", cmdLabel)
		if output != "" {
			msg = fmt.Sprintf("⏰ ⚠️ timeout: `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
		}
		if useUpdate {
			_ = updaterFor(p).UpdateMessage(e.ctx, previewHandle, msg)
		} else {
			e.sendSystemNotice(p, replyCtx, msg)
		}
		return fmt.Errorf("shell command timed out")
	}
}

func cronRunTitle(job *CronJob) string {
	if job == nil {
		return "cron"
	}
	if desc := strings.TrimSpace(job.Description); desc != "" {
		return truncateStr(desc, 60)
	}
	if job.IsShellJob() {
		if cmd := strings.TrimSpace(job.Exec); cmd != "" {
			return truncateStr(cmd, 60)
		}
		return "cron"
	}
	if prompt := strings.TrimSpace(job.Prompt); prompt != "" {
		return truncateStr(prompt, 60)
	}
	return "cron"
}

// executeCronShell runs a shell command for a cron job and sends the output.
func (e *Engine) executeCronShell(p Platform, replyCtx any, job *CronJob) error {
	workDir := job.WorkDir
	if workDir == "" {
		if wd, ok := e.agent.(interface{ GetWorkDir() string }); ok {
			workDir = wd.GetWorkDir()
		}
	}
	if workDir == "" {
		workDir, _ = os.Getwd()
	}

	cmdLabel := truncateStr(job.Exec, 60)

	ctx, cancel := scheduledShellContext(e.ctx, job.ExecutionTimeout())
	defer cancel()

	shellCmd := shellExecCommand(ctx, e.shell, e.shellFlag, e.shellProfile, job.Exec)
	shellCmd.Dir = workDir
	ownScheduledShell(shellCmd)
	scheduledShellDeadline(shellCmd, ctx)
	if e.dataDir != "" {
		// Shell jobs need the same authoritative storage root as interactive role sessions.
		shellCmd.Env = append(shellCmd.Environ(), "BOTHOUSE_DATA_DIR="+e.dataDir)
	}
	if len(job.eventEnv) > 0 {
		shellCmd.Env = append(shellCmd.Environ(), job.eventEnv...)
	}

	stdout, err := shellCmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("shell: stdout pipe: %w", err)
	}
	stderr, err := shellCmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("shell: stderr pipe: %w", err)
	}

	if err := shellCmd.Start(); err != nil {
		e.sendSystemNotice(p, replyCtx, fmt.Sprintf("⏰ ❌ `%s`\nerror: failed to start: %v", cmdLabel, err))
		return fmt.Errorf("shell: start: %w", err)
	}

	var mu sync.Mutex
	var buf bytes.Buffer

	readPipe := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 64*1024)
		for scanner.Scan() {
			mu.Lock()
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(scanner.Text())
			mu.Unlock()
		}
	}
	var pipeWg sync.WaitGroup
	pipeWg.Add(2)
	go func() { defer pipeWg.Done(); readPipe(stdout) }()
	go func() { defer pipeWg.Done(); readPipe(stderr) }()

	doneCh := waitScheduledShell(e, shellCmd, &pipeWg, !job.scheduledAt.IsZero())

	// Wait briefly to see if the command finishes quickly
	select {
	case <-doneCh:
		return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir)
	case <-ctx.Done():
		killAndWait(shellCmd, doneCh)
		mu.Lock()
		output := buf.String()
		mu.Unlock()
		msg := fmt.Sprintf("⏰ ⚠️ timeout: `%s`", cmdLabel)
		if output != "" {
			msg = fmt.Sprintf("⏰ ⚠️ timeout: `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
		}
		e.sendSystemNotice(p, replyCtx, msg)
		return fmt.Errorf("shell command timed out")
	case <-time.After(quickFinishTimeout):
		// Still running — fall through to progress mode
	}

	// Long-running command. Try in-place updates — a job marked silent (no start
	// notice) announces no ⏳ progress either: a quiet success then posts nothing
	// at all, while failure, timeout and real output still post their result at
	// the end (#1031 review: the silent daily wiki check lit up ⏳→✅ anyway).
	silent := e.cronScheduler != nil && e.cronScheduler.IsSilent(job)

	var previewHandle any
	var useUpdate bool
	if !silent {
		if _, ok := p.(MessageUpdater); ok {
			if starter, ok := p.(PreviewStarter); ok {
				mu.Lock()
				output := buf.String()
				mu.Unlock()
				progressMsg := fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel)
				if output != "" {
					progressMsg = fmt.Sprintf("⏰ ⏳ `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
				}
				handle, err := starter.SendPreviewStart(e.ctx, replyCtx, progressMsg)
				if err == nil && handle != nil {
					previewHandle = handle
					useUpdate = true
				}
			}
		}
		if !useUpdate {
			e.sendSystemNotice(p, replyCtx, fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel))
		}
	}

	updateDone := make(chan struct{})
	if useUpdate {
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					mu.Lock()
					output := buf.String()
					mu.Unlock()
					msg := fmt.Sprintf("⏰ ⏳ `%s`", cmdLabel)
					if output != "" {
						msg = fmt.Sprintf("⏰ ⏳ `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
					}
					_ = updaterFor(p).UpdateMessage(e.ctx, previewHandle, msg)
				case <-updateDone:
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	select {
	case <-doneCh:
		close(updateDone)
		if silent {
			// Nothing was announced: the no-opts finish only posts a result, so a
			// quiet success stays quiet end to end.
			return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir)
		}
		return e.finishCronShell(p, replyCtx, shellCmd, &mu, &buf, cmdLabel, job.SessionKey, job.WorkDir, useUpdate, previewHandle)
	case <-ctx.Done():
		close(updateDone)
		killAndWait(shellCmd, doneCh)
		mu.Lock()
		output := buf.String()
		mu.Unlock()
		msg := fmt.Sprintf("⏰ ⚠️ timeout: `%s`", cmdLabel)
		if output != "" {
			msg = fmt.Sprintf("⏰ ⚠️ timeout: `%s`\n\n%s", cmdLabel, truncateStr(output, 3000))
		}
		if useUpdate {
			_ = updaterFor(p).UpdateMessage(e.ctx, previewHandle, msg)
		} else {
			e.sendSystemNotice(p, replyCtx, msg)
		}
		return fmt.Errorf("shell command timed out")
	}
}

func (e *Engine) finishCronShell(p Platform, replyCtx any, cmd *exec.Cmd, mu *sync.Mutex, buf *bytes.Buffer, cmdLabel, sessionKey, workDir string, opts ...any) error {
	mu.Lock()
	output := buf.String()
	mu.Unlock()

	exitOK := cmd.ProcessState.ExitCode() == 0

	if exitOK && strings.TrimSpace(output) == "" {
		// A silent success posts no result (user 2026-11-23: every healthy 定时
		// 检查 still dropped a "(no output)" line into the chat, #2104). A run
		// long enough to have announced ⏳ (callers pass opts only then) still
		// closes that line with a bare ✅ — it must not keep looking like it is
		// running. A run that finished inside quickFinishTimeout posts nothing.
		if len(opts) < 2 {
			return nil
		}
		doneMsg := fmt.Sprintf("⏰ ✅ `%s`", cmdLabel)
		if useUpdate, ok := opts[0].(bool); ok && useUpdate {
			if handle := opts[1]; handle != nil {
				if err := updaterFor(p).UpdateMessage(e.ctx, handle, doneMsg); err != nil {
					return err
				}
				e.recordExternalSend(p, sessionKey, workDir, doneMsg, "定时脚本")
				return nil
			}
		}
		e.sendSystemNotice(p, replyCtx, doneMsg)
		return nil
	}

	var finalMsg string
	if exitOK {
		finalMsg = fmt.Sprintf("⏰ ✅ `%s`\n\n%s", cmdLabel, truncateStr(strings.TrimSpace(output), 3000))
	} else {
		errMsg := output
		if errMsg != "" {
			finalMsg = fmt.Sprintf("⏰ ❌ `%s`\n\n%s\n\nerror: exit code %d", cmdLabel, truncateStr(errMsg, 3000), cmd.ProcessState.ExitCode())
		} else {
			finalMsg = fmt.Sprintf("⏰ ❌ `%s`\n\nerror: exit code %d", cmdLabel, cmd.ProcessState.ExitCode())
		}
	}

	if len(opts) >= 2 {
		if useUpdate, ok := opts[0].(bool); ok && useUpdate {
			if handle := opts[1]; handle != nil {
				if err := updaterFor(p).UpdateMessage(e.ctx, handle, finalMsg); err != nil {
					return err
				}
				e.recordExternalSend(p, sessionKey, workDir, finalMsg, "定时脚本")
				if !exitOK {
					return shellExitError(cmd.ProcessState.ExitCode(), output)
				}
				return nil
			}
		}
	}

	if !e.noticeKeptOut(p, replyCtx, finalMsg) {
		if err := e.sendWithError(p, markSystemNotice(p, replyCtx), finalMsg); err != nil {
			return err
		}
		e.recordExternalSend(p, sessionKey, workDir, finalMsg, "定时脚本")
	}
	if !exitOK {
		return shellExitError(cmd.ProcessState.ExitCode(), output)
	}
	return nil
}

// shellExitError is the error a failed scheduled shell command returns. It carries the last lines of the
// command's output: a muted job (the wiki and memory-forum jobs) posts nothing but the failure notice
// built from this error, and "shell: exit code 1" alone told neither the user nor us why (#2184).
func shellExitError(code int, output string) error {
	tail := outputTail(output, 5, 400)
	if tail == "" {
		return fmt.Errorf("shell: exit code %d", code)
	}
	return fmt.Errorf("shell: exit code %d\n%s", code, tail)
}

// outputTail: the last n non-empty lines of output, at most max runes (cut from the front, where a
// traceback's least useful part is).
func outputTail(output string, n, max int) string {
	var lines []string
	for _, ln := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(ln) != "" {
			lines = append(lines, strings.TrimRight(ln, " \t\r"))
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	r := []rune(strings.Join(lines, "\n"))
	if len(r) > max {
		return "…" + string(r[len(r)-max:])
	}
	return string(r)
}

// ExecuteHeartbeat runs a heartbeat check by injecting a synthetic message
// into the main session, similar to cron but designed for periodic awareness.
func (e *Engine) ExecuteHeartbeat(sessionKey, prompt string, silent bool) error {
	return e.executeHeartbeatTurn(sessionKey, prompt, silent, "", heartbeatRunID(sessionKey), nil)
}

// executeWake is a silent heartbeat turn that carries a wake ID (#2024, wake_return.go).
func (e *Engine) executeWake(sessionKey, prompt, wakeID string) error {
	return e.executeHeartbeatTurn(sessionKey, prompt, true, wakeID, heartbeatRunID(sessionKey), nil)
}

func (e *Engine) executeHeartbeatTurn(sessionKey, prompt string, silent bool, wakeID, runID string, stop <-chan struct{}) error {
	if e.IsPaused() {
		return fmt.Errorf("engine %q is paused", e.name)
	}
	targetPlatform, platformName, sessionKey := e.sessionKeyPlatform(sessionKey)
	if targetPlatform == nil {
		return fmt.Errorf("platform %q not found for session %q", platformName, sessionKey)
	}

	rc, ok := targetPlatform.(ReplyContextReconstructor)
	if !ok {
		return fmt.Errorf("platform %q does not support proactive messaging (heartbeat)", platformName)
	}

	replyCtx, err := rc.ReconstructReplyCtx(sessionKey)
	if err != nil {
		return fmt.Errorf("reconstruct reply context: %w", err)
	}

	msg := &Message{
		SessionKey: sessionKey,
		Platform:   platformName,
		UserID:     "heartbeat",
		UserName:   "heartbeat",
		Content:    prompt,
		ReplyCtx:   replyCtx,
		wakeID:     wakeID,
	}
	if !silent {
		notify := func() { e.send(targetPlatform, replyCtx, "💓 heartbeat") }
		if e.next == nil {
			notify()
		} else {
			msg.nextStarted = notify
		}
	}

	route := folderOrOwnRoute(e, sessionKey)
	session := route.sessions.GetOrCreateActive(sessionKey)
	if !session.TryLock() {
		if e.next != nil {
			session, err = waitScheduledReservation(e, msg, targetPlatform, route.agent, route.sessions, stop, nil)
			if err != nil {
				return err
			}
		} else {
			// A direct heartbeat has no backfill, including when queued on the legacy engine.
			switch e.queueScheduledTurn(targetPlatform, nil, msg, session, route.sessions, route.interactiveKey, route.agent, route.workspace) {
			case queueAccepted:
				slog.Info("heartbeat: session busy, queued after current turn", "session", sessionKey)
				return nil
			case queueRejected:
				return fmt.Errorf("session %q is busy and its queue is full", sessionKey)
			}
			return fmt.Errorf("session %q is busy", sessionKey)
		}
	}

	e.noteScheduledTurn(runID, route.interactiveKey)
	e.processInteractiveMessageWith(targetPlatform, msg, session, route.agent, route.sessions, route.interactiveKey, route.workspace, sessionKey)
	e.forgetScheduledTurn(runID, route.interactiveKey)
	if e.next != nil {
		return scheduledTurnResult(e, msg, route.interactiveKey)
	}
	return nil
}
