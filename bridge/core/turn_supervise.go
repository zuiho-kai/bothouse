package core

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Break supervisor (#2885 step 2). A turn that broke off on its own (an error, a
// rate limit, a dropped stream, a dead or silent agent process, a spent quota, a
// lost login) used to leave nothing behind: its journal entry was deleted and the
// work waited until someone asked. journalTurnEnd now keeps such an entry with
// its outcome (TurnJournalEntry.Outcome) and hands it here. The supervisor decides
// once at the break and again on every scan (each minute) and when a planned
// time comes; the start of a process routes the broken entries it inherits here
// too. decideBrokenTurn is the whole decision table, a pure function.
//
// What it does with an entry:
//   - resume the turn on its own session, after a wait (the time the other side
//     gave, else 15s / 1m / 5m by the break count; never inside a cooldown);
//   - hand it to whoever started it when waiting does not help (login, plan,
//     a quota that comes back much later) or two resumes made no progress: a
//     role is woken, a person is told in the channel (and the primary role woken
//     when the broken role is not it), a cron job is left to cron_fail_wake;
//   - drop it (stopped, a person wrote since, the watched work was stopped,
//     the timer will re-run it), or leave it to the idle watch that already took
//     the failed workspace turn (team_idle_watch.go), so nobody is woken twice.

// Limits and waits; package variables so tests can shorten them.
var (
	// source: #2885 design (notes/tasks/stall-rootcause-1211-design.md): 15s, 1m, 5m by break count.
	turnBreakBackoff = []time.Duration{15 * time.Second, time.Minute, 5 * time.Minute}
	// source: #2885 design: a stated retry time further out than the longest backoff is handed off.
	turnBreakWaitMax = 5 * time.Minute
	// source: #2885 design: the supervisor scans its entries every minute.
	turnSuperviseScan = time.Minute
	// source: turnResumeStagger (reviewed plan M4 item 3): resumes start 10 seconds apart.
	turnSuperviseStagger = 10 * time.Second
	// source: #2885 CI: Engine.Stop waits this long for running supervisor work, which
	// sees the cancelled context at its next step; past it Stop goes on with a warning.
	turnSuperviseStopWait = 5 * time.Second
)

type brokenAction int

const (
	brokenDrop    brokenAction = iota
	brokenLeave                // the idle watch took it, or cron_fail_wake does
	brokenResume               // resume on its session at decision.at
	brokenHandoff              // tell / wake the initiator; resume at autoAt when set
)

func (a brokenAction) String() string {
	switch a {
	case brokenLeave:
		return "leave"
	case brokenResume:
		return "resume"
	case brokenHandoff:
		return "handoff"
	}
	return "drop"
}

type brokenDecision struct {
	action brokenAction
	at     time.Time // brokenResume: when
	autoAt time.Time // brokenHandoff: resume then as well (zero: not)
	reason string    // for the log
	why    string    // brokenHandoff: why it is not resumed, for the initiator
}

// brokenEnv is what decideBrokenTurn asks the engine.
type brokenEnv struct {
	now time.Time
	// coolingUntil: the engine's capacity / quota cooldown ends then (zero: none).
	coolingUntil time.Time
	// watchStopped: the watched assignment of the turn was stopped; its title, or "".
	watchStopped func(en TurnJournalEntry) string
	// humanAfter: a person started a new turn on the entry's session after it broke.
	humanAfter func(en TurnJournalEntry) bool
	// watchedByIdle: the idle watch took this failed turn (it wakes or reassigns).
	watchedByIdle func(en TurnJournalEntry) bool
	// timerWillRerun: the timer job will fire again by itself.
	timerWillRerun func(jobID string) bool
}

// turnBreakCause says in a few words why the turn broke, for notices and prompts.
func turnBreakCause(o *turnOutcome) string {
	if o == nil {
		return "出错"
	}
	if o.Reason == outcomeReasonQuotaExhausted {
		return "额度用完"
	}
	if o.ErrClass == errClassPermanent.String() {
		// before the reason: a process that exited over a lost login is a login problem
		return "登录、密钥或配置有问题"
	}
	switch o.Reason {
	case outcomeReasonProcessExit:
		return "进程退出"
	case outcomeReasonIdleTimeout:
		return "长时间没有动静（卡死）"
	case outcomeReasonMaxTurnTime:
		return "超过单轮时限"
	case outcomeReasonNoResult:
		return "没给结果就结束"
	case outcomeReasonScheduledLimit:
		return "超过定时任务时限"
	case outcomeReasonSendFailed, outcomeReasonStartFailed:
		return "消息没送到代理"
	}
	switch o.ErrClass {
	case "rate_limit":
		return "限流"
	case "capacity":
		return "服务过载"
	case "transient", "retry_once":
		return "连接中断"
	}
	return "出错"
}

// brokenWaitHelps: the break is of a kind that waiting cures (the same session
// resumed later is expected to go on). False: login, plan, permanent errors.
func brokenWaitHelps(o *turnOutcome) bool {
	if o == nil {
		return false
	}
	return o.ErrClass != errClassPermanent.String()
}

func brokenIsQuota(o *turnOutcome) bool {
	return o != nil && o.Reason == outcomeReasonQuotaExhausted
}

// turnBreakBackoffFor: the wait before resume number n of a chain (n >= 1).
func turnBreakBackoffFor(breaks int) time.Duration {
	if len(turnBreakBackoff) == 0 {
		return 0
	}
	i := breaks - 1
	if i < 0 {
		i = 0
	}
	if i >= len(turnBreakBackoff) {
		i = len(turnBreakBackoff) - 1
	}
	return turnBreakBackoff[i]
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// decideBrokenTurn is the decision table for one broken entry. Pure: rows in
// order, the first that matches decides.
func decideBrokenTurn(en TurnJournalEntry, env brokenEnv) brokenDecision {
	o := en.Outcome
	switch {
	case o == nil || o.Kind != turnOutcomeBroken || o.Reason == outcomeReasonBridgeStopping:
		// stopped on purpose (/stop, gate, spend cap ...), done, or the restart path's
		return brokenDecision{action: brokenDrop, reason: "not a break"}
	case en.Abandoned:
		return brokenDecision{action: brokenDrop, reason: "abandoned"}
	case env.watchStopped != nil && env.watchStopped(en) != "":
		return brokenDecision{action: brokenDrop, reason: "watch stopped"}
	case env.humanAfter != nil && env.humanAfter(en):
		// The session's interrupted mark stays: that turn asks whether to go on.
		return brokenDecision{action: brokenDrop, reason: "a person wrote since"}
	case env.watchedByIdle != nil && env.watchedByIdle(en):
		return brokenDecision{action: brokenLeave, reason: "idle watch took it"}
	case en.Trigger == TurnTriggerHeartbeat:
		return brokenDecision{action: brokenDrop, reason: "heartbeat"}
	case en.Trigger == TurnTriggerCron:
		return brokenDecision{action: brokenLeave, reason: "cron_fail_wake"}
	case en.TimerJobID != "" && en.Trigger != TurnTriggerWorkspace && env.timerWillRerun != nil && env.timerWillRerun(en.TimerJobID):
		return brokenDecision{action: brokenDrop, reason: "timer will re-run"}
	}
	if !en.HandedOffAt.IsZero() {
		// Told already, with a time it comes back: resume then.
		if !o.RetryAt.IsZero() {
			return brokenDecision{action: brokenResume, at: laterOf(o.RetryAt, env.coolingUntil), reason: "handed off, auto resume"}
		}
		return brokenDecision{action: brokenDrop, reason: "handed off"}
	}
	if en.NoProgressCount >= turnResumeMaxNoProgress {
		return brokenDecision{action: brokenHandoff, reason: "no progress", why: fmt.Sprintf("自动接了 %d 次都没接上", en.NoProgressCount)}
	}
	last := en.ProgressAt
	if last.IsZero() {
		last = en.StartedAt
	}
	if !last.IsZero() && env.now.Sub(last) > turnResumeMaxAge {
		return brokenDecision{action: brokenHandoff, reason: "too old", why: "离上次有进展已经超过两小时"}
	}
	if !brokenWaitHelps(o) && !brokenIsQuota(o) { // a spent quota (classed permanent) has its own rows below
		return brokenDecision{action: brokenHandoff, reason: "permanent", why: "这类问题等也不会自己好"}
	}
	base := en.InterruptedAt
	if base.IsZero() {
		base = env.now
	}
	at := base.Add(turnBreakBackoffFor(en.BreakCount))
	if brokenIsQuota(o) && o.RetryAt.IsZero() {
		return brokenDecision{action: brokenHandoff, reason: "quota, no reset time", why: "不知道什么时候恢复"}
	}
	if !o.RetryAt.IsZero() {
		at = o.RetryAt
		if o.RetryAt.Sub(env.now) > turnBreakWaitMax {
			d := brokenDecision{action: brokenHandoff, reason: "retry time far", why: "要到 " + o.RetryAt.Local().Format("15:04") + " 才能恢复"}
			if o.RetryAt.Sub(env.now) <= turnResumeMaxAge {
				d.autoAt = laterOf(o.RetryAt, env.coolingUntil)
			}
			return d
		}
	}
	return brokenDecision{action: brokenResume, at: laterOf(at, env.coolingUntil), reason: "wait helps: " + turnBreakCause(o)}
}

// turnSups: each engine's break supervisor. It lives outside Engine so the feature does not
// widen Engine (engine_shape_test.go).
var turnSups sync.Map // *Engine -> *turnSupervisor

func turnSupOf(e *Engine) *turnSupervisor {
	if v, ok := turnSups.Load(e); ok {
		return v.(*turnSupervisor)
	}
	v, _ := turnSups.LoadOrStore(e, &turnSupervisor{})
	return v.(*turnSupervisor)
}

// turnSupervisor is the engine's break supervisor state (zero value ready).
type turnSupervisor struct {
	mu      sync.Mutex
	timers  map[string]*time.Timer // turn id -> planned re-decision
	busy    map[string]bool        // turn id -> being decided or delivered
	human   map[string]time.Time   // interactive key -> last turn a person started
	watched map[string]time.Time   // chat key -> the idle watch took a failed turn then
	loop    sync.Once
	sem     chan struct{}
	next    time.Time // earliest start of the next resume (stagger)
	wg      sync.WaitGroup
	stopped bool // stopTurnSupervisor ran: start no new work
	// silent: running turn id -> the last event time it was logged as stalled at (turn_liveness.go)
	silent map[string]time.Time
	// hooks for tests
	onDecide func(en TurnJournalEntry, d brokenDecision)
	onStall  func(r livenessReport)
}

// noteTurnBegun records a turn a person started on key (a resume is not one).
func noteTurnBegun(e *Engine, key, initiatorKind, resumedFrom string) {
	if key == "" || initiatorKind != TurnInitiatorPerson || resumedFrom != "" {
		return
	}
	s := turnSupOf(e)
	s.mu.Lock()
	if s.human == nil {
		s.human = map[string]time.Time{}
	}
	s.human[key] = time.Now()
	s.mu.Unlock()
}

// noteWatchedBreak: the idle watch took a failed turn on chat key (team_idle_watch.go).
func noteWatchedBreak(e *Engine, key string) {
	s := turnSupOf(e)
	s.mu.Lock()
	if s.watched == nil {
		s.watched = map[string]time.Time{}
	}
	s.watched[teamChatKey(key)] = time.Now()
	s.mu.Unlock()
}

// brokenForSupervisor: the outcome is a break the supervisor owns (journalTurnEnd).
func brokenForSupervisor(en TurnJournalEntry, o turnOutcome) bool {
	if !turnOutcomeSupervised(o) {
		return false
	}
	if en.Kind != "" && en.Kind != TurnKindTurn || en.Held || en.BackgroundWork != "" {
		return false
	}
	return true
}

func brokenEnvNow(e *Engine) brokenEnv {
	j := e.turnJournalStore()
	cooling := time.Time{}
	if w := e.capacityWait(); w > 0 {
		cooling = time.Now().Add(w)
	}
	return brokenEnv{
		now:          time.Now(),
		coolingUntil: cooling,
		watchStopped: e.watchStoppedFor,
		humanAfter: func(en TurnJournalEntry) bool {
			since := en.InterruptedAt
			turnSupOf(e).mu.Lock()
			t, ok := turnSupOf(e).human[en.InteractiveKey]
			turnSupOf(e).mu.Unlock()
			if ok && t.After(since) {
				return true
			}
			if j == nil {
				return false
			}
			for _, x := range j.List() {
				if x.TurnID != en.TurnID && x.InteractiveKey == en.InteractiveKey && x.ResumedFrom == "" &&
					x.InitiatorKind == TurnInitiatorPerson && x.StartedAt.After(since) {
					return true
				}
			}
			return false
		},
		watchedByIdle: func(en TurnJournalEntry) bool {
			turnSupOf(e).mu.Lock()
			t, ok := turnSupOf(e).watched[teamChatKey(en.SessionKey)]
			turnSupOf(e).mu.Unlock()
			// the watch notes it in the same turn end, just before the journal does
			return ok && !en.InterruptedAt.IsZero() && !t.Before(en.InterruptedAt.Add(-time.Minute))
		},
		timerWillRerun: e.timerWillRerun,
	}
}

// superviseBroken hands the broken entry turnID to the supervisor.
func superviseBroken(e *Engine, turnID string) {
	startTurnSupervisor(e)
	superviseGo(e, turnID)
}

// superviseGo runs superviseOne in a goroutine that stopTurnSupervisor waits for.
func superviseGo(e *Engine, turnID string) {
	s := turnSupOf(e)
	s.mu.Lock()
	if s.stopped || e.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		superviseOne(e, turnID)
	}()
}

// stopTurnSupervisor stops the planned re-decisions and waits (bounded) for running
// ones, so no supervisor write lands after the engine stopped. Call after e.cancel().
func stopTurnSupervisor(e *Engine) {
	v, ok := turnSups.Load(e)
	if !ok {
		return
	}
	s := v.(*turnSupervisor)
	s.mu.Lock()
	s.stopped = true
	for id, t := range s.timers {
		if t.Stop() {
			s.wg.Done() // the callback will not run
		}
		delete(s.timers, id)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(turnSuperviseStopWait):
		slog.Warn("turn supervisor: stop wait timed out", "engine", e.name)
	}
	turnSups.Delete(e)
	stopBrokenCards(e)
}

func startTurnSupervisor(e *Engine) {
	scan := turnSuperviseScan
	s := turnSupOf(e)
	s.loop.Do(func() {
		s.mu.Lock()
		if s.stopped || e.ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			for {
				if !e.sleepCtx(scan) {
					return
				}
				superviseScan(e)
			}
		}()
	})
}

// superviseScan re-decides each broken entry nobody is waiting on, and checks the running
// turns' liveness (turn_liveness.go).
func superviseScan(e *Engine) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	superviseLiveness(e)
	for _, en := range j.List() {
		// inherited entries are routed once at start (resumeEntries) and keep their timers
		if en.Outcome == nil || !en.Interrupted || !en.ResumedAt.IsZero() || j.Active(en.InteractiveKey) == en.TurnID || j.isInherited(en.TurnID) {
			continue
		}
		s := turnSupOf(e)
		s.mu.Lock()
		pending := s.timers[en.TurnID] != nil || s.busy[en.TurnID]
		s.mu.Unlock()
		if !pending {
			superviseGo(e, en.TurnID)
		}
	}
}

func superviseLater(e *Engine, turnID string, d time.Duration) {
	s := turnSupOf(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || e.ctx.Err() != nil {
		return
	}
	if s.timers == nil {
		s.timers = map[string]*time.Timer{}
	}
	if t := s.timers[turnID]; t != nil && t.Stop() {
		s.wg.Done() // the replaced callback will not run
	}
	s.wg.Add(1)
	var t *time.Timer
	t = time.AfterFunc(d, func() {
		defer s.wg.Done()
		s.mu.Lock()
		if s.timers[turnID] == t {
			delete(s.timers, turnID)
		}
		s.mu.Unlock()
		if e.ctx.Err() == nil {
			superviseOne(e, turnID)
		}
	})
	s.timers[turnID] = t
}

// superviseOne decides the entry turnID now and acts on it.
func superviseOne(e *Engine, turnID string) {
	j := e.turnJournalStore()
	if j == nil || e.ctx.Err() != nil || e.isStoppingForJournal() {
		return
	}
	s := turnSupOf(e)
	s.mu.Lock()
	if s.busy == nil {
		s.busy = map[string]bool{}
	}
	if s.busy[turnID] {
		s.mu.Unlock()
		return
	}
	s.busy[turnID] = true
	if t := s.timers[turnID]; t != nil {
		if t.Stop() {
			s.wg.Done() // its callback will not run
		}
		delete(s.timers, turnID)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.busy, turnID)
		s.mu.Unlock()
	}()
	en, ok := j.Get(turnID)
	if !ok || en.Outcome == nil || !en.ResumedAt.IsZero() {
		return
	}
	env := brokenEnvNow(e)
	if w := e.capacityWait(e.admissionQuotaScope(e.agent, en.SessionKey)); w > 0 {
		env.coolingUntil = laterOf(env.coolingUntil, time.Now().Add(w)) // the entry's own quota scope too
	}
	d := decideBrokenTurn(en, env)
	if s.onDecide != nil {
		s.onDecide(en, d)
	}
	slog.Info("turn break: decided", "turn", en.TurnID, "key", en.InteractiveKey, "action", d.action.String(),
		"reason", d.reason, "cause", en.Outcome.Reason, "class", en.Outcome.ErrClass, "breaks", en.BreakCount,
		"no_progress", en.NoProgressCount, "at", d.at, "auto_at", d.autoAt)
	switch d.action {
	case brokenDrop, brokenLeave:
		takeBrokenCards(e, turnID) // not resumed here: the cards stay as they are
		if err := j.Delete(turnID); err != nil {
			slog.Warn("turn break: delete failed", "turn", turnID, "error", err)
		}
	case brokenResume:
		if wait := time.Until(d.at); wait > 0 {
			superviseLater(e, turnID, wait)
			return
		}
		deliverBrokenResume(e, en)
	case brokenHandoff:
		handBrokenTurn(e, en, d)
		if !d.autoAt.IsZero() {
			if _, err := j.Update(turnID, func(x *TurnJournalEntry) {
				x.HandedOffAt = time.Now()
				if x.Outcome != nil {
					o := *x.Outcome
					o.RetryAt = d.autoAt
					x.Outcome = &o
				}
			}); err != nil {
				slog.Warn("turn break: mark handed off failed", "turn", turnID, "error", err)
			}
			superviseLater(e, turnID, max(time.Until(d.autoAt), 0))
			return
		}
		takeBrokenCards(e, turnID)
		if err := j.Delete(turnID); err != nil {
			slog.Warn("turn break: delete failed", "turn", turnID, "error", err)
		}
	}
}

// deliverBrokenResume resumes en through deliverTurnResume: at most
// turnResumeConcurrency at once, starts turnSuperviseStagger apart.
func deliverBrokenResume(e *Engine, en TurnJournalEntry) {
	s := turnSupOf(e)
	s.mu.Lock()
	if s.sem == nil {
		s.sem = make(chan struct{}, max(1, turnResumeConcurrency))
	}
	sem := s.sem
	now := time.Now()
	start := laterOf(now, s.next)
	s.next = start.Add(turnSuperviseStagger)
	s.mu.Unlock()
	if wait := start.Sub(now); wait > 0 && !e.sleepCtx(wait) {
		return
	}
	select {
	case sem <- struct{}{}:
	case <-e.ctx.Done():
		return
	}
	defer func() { <-sem }()
	e.deliverTurnResume(en)
}

// brokenTurnIsBreak: the entry is a break of this process or of an earlier one
// (deliverTurnResume words it as such and leaves the live process alone).
func brokenTurnIsBreak(en TurnJournalEntry) bool {
	return en.Outcome != nil && en.Outcome.Kind == turnOutcomeBroken && en.Outcome.Reason != outcomeReasonBridgeStopping
}

// buildBrokenResumePrompt words the resume of a broken turn: why it broke and
// how far it got, never the original message again unless the session is new.
func buildBrokenResumePrompt(en TurnJournalEntry, withOriginal bool) string {
	var b strings.Builder
	b.WriteString("（上一轮因" + turnBreakCause(en.Outcome) + "断了）在做：")
	b.WriteString(turnResumeMessageSummary(en.LastUserMessage))
	b.WriteString("\n做到：")
	b.WriteString(brokenProgressText(en))
	b.WriteString("\n先核对做到哪，最后一步可能没执行完；不要重复已完成的对外动作（push、合 PR、发消息），接着做。")
	if withOriginal && en.LastUserMessage != "" {
		b.WriteString("\n\n原消息全文：\n")
		b.WriteString(en.LastUserMessage)
	}
	if len(en.QueuedMessages) > 0 {
		b.WriteString("\n\n断的时候还排着队、没处理的消息（按顺序，一并处理）：")
		for i, m := range en.QueuedMessages {
			fmt.Fprintf(&b, "\n%d. %s", i+1, m)
		}
	}
	return b.String()
}

func brokenProgressText(en TurnJournalEntry) string {
	switch {
	case en.LastStep != "" && en.LastText != "":
		return "最后一步 " + turnResumeOneLine(en.LastStep, 0) + "；最后输出 " + turnResumeOneLine(en.LastText, 0)
	case en.LastStep != "":
		return "最后一步 " + turnResumeOneLine(en.LastStep, 0)
	case en.LastText != "":
		return "最后输出 " + turnResumeOneLine(en.LastText, 0)
	}
	return "还没有记录到工具步或输出"
}

func brokenResumeNotice(en TurnJournalEntry) string {
	return brokenResumeNoticePrefix + turnBreakCause(en.Outcome) + "断了，接着做"
}

// brokenHandoffText words a hand-off for whoever reads it in the chat: why it stopped, what it
// was doing, how far it got (#2897: one line with 「在做：（上一轮因出错断了）在做：…」 nested in it
// read as noise). The caller adds the line saying who does what now.
func brokenHandoffText(en TurnJournalEntry, d brokenDecision) string {
	why := turnBreakCause(en.Outcome)
	if d.why != "" {
		why += "，" + d.why
	}
	return fmt.Sprintf(brokenHandoffHead+"，没有自动接着做。\n原因：%s。\n在做：%s\n做到：%s", why,
		turnResumeMessageSummary(en.LastUserMessage), brokenProgressText(en))
}

// brokenPersonTodo: what the person who started it does now.
func brokenPersonTodo(en TurnJournalEntry, d brokenDecision) string {
	switch {
	case !d.autoAt.IsZero():
		return "不用管，到 " + d.autoAt.Local().Format("15:04") + " 会自动接着做；急的话交给别的成员。"
	case brokenIsQuota(en.Outcome):
		return "额度恢复后回一句「继续」，它会从停下的地方接着做；急的话交给别的成员。"
	case !brokenWaitHelps(en.Outcome):
		return "把登录、密钥或配置弄好后回一句「继续」，它会从停下的地方接着做；不做了就不用管。"
	}
	return "看一下上面的报错，处理好后回一句「继续」，它会接着做；不做了就不用管。"
}

// handBrokenTurn tells whoever started en that it broke and is not resumed
// (now; at d.autoAt when set).
func handBrokenTurn(e *Engine, en TurnJournalEntry, d brokenDecision) {
	summary := turnResumeMessageSummary(en.LastUserMessage)
	body := brokenHandoffText(en, d)
	key := teamChatKey(en.SessionKey)
	chat := key
	if parent, ok := e.WorkspaceParent(key); ok {
		chat = parent
	}
	slog.Warn("turn break: handed to initiator", "turn", en.TurnID, "key", en.InteractiveKey, "initiator", en.InitiatorKind, "initiator_id", en.InitiatorID, "reason", d.reason)
	switch en.InitiatorKind {
	case TurnInitiatorRole:
		if reassignBrokenWork(e, key) {
			return
		}
		if en.Outcome != nil && en.Outcome.CallerTold {
			// quotaDiedOnCall already mentioned the caller in the error reply (#2868).
			return
		}
		target := engineForInitiator(e, chatPlatform(key), en.InitiatorID)
		if target == nil {
			target = teamLeadEngine(e)
		}
		todo := "决定改派、等它恢复还是自己接。"
		if !d.autoAt.IsZero() {
			todo = "到 " + d.autoAt.Local().Format("15:04") + " 会自动接着做；要更快就改派或自己接。"
		}
		text := fmt.Sprintf("（系统）%s %s\n要你做：%s", e.DisplayName(), body, todo)
		if target != nil && target != e {
			target.wakeWatchRole(chat, text, "断了："+summary)
		} else {
			notifyBroken(e, en, "⚠️ "+body+"\n要你做："+brokenPersonTodo(en, d))
		}
	default: // a person, a one-off timer, unknown: say it in the channel
		notifyBroken(e, en, "⚠️ "+body+"\n要你做："+brokenPersonTodo(en, d))
		if !e.isTeamLead() {
			if lead := teamLeadEngine(e); lead != nil && lead != e {
				lead.wakeWatchRole(chat, fmt.Sprintf("（系统）%s %s\n要你做：看要不要改派或接手；不用就回复 NO_REPLY。", e.DisplayName(), body), "断了："+summary)
			}
		}
	}
}

func notifyBroken(e *Engine, en TurnJournalEntry, text string) {
	go func() {
		if err := e.waitTurnResumePlatform(en); err != nil && e.turnResumeHooks.notify == nil {
			slog.Warn("turn break: notice not sent", "turn", en.TurnID, "error", err)
			return
		}
		if err := e.turnResumeNotify(en, text); err != nil {
			slog.Warn("turn break: notice failed", "turn", en.TurnID, "error", err)
		}
	}()
}

func chatPlatform(key string) string {
	plat, _, _ := strings.Cut(key, ":")
	return plat
}

// engineForInitiator: the engine of this bridge that is the role id names (turnInitiator
// records the bot's user name, else its user id): by project name, display name, or the
// bot's id on platform plat.
func engineForInitiator(e *Engine, plat, id string) *Engine {
	if id == "" {
		return nil
	}
	for _, x := range e.watchEngines() {
		if x == nil {
			continue
		}
		if x.name == id || x.DisplayName() == id {
			return x
		}
		if m, ok := x.lookupReadyPlatform(plat).(SelfMentioner); ok && watchOwnerID(m.SelfMention()) == watchOwnerID(id) {
			return x
		}
	}
	return nil
}

func teamLeadEngine(e *Engine) *Engine {
	for _, x := range e.watchEngines() {
		if x != nil && x.isTeamLead() {
			return x
		}
	}
	return nil
}

// reassignBrokenWork: the workspace key holds board work this role owns and the
// idle watch did not take the break (a spent quota, a silent process): give it
// to a free teammate as the watch would after repeated failures.
func reassignBrokenWork(e *Engine, key string) bool {
	if e.dataDir == "" {
		return false
	}
	if _, ok := e.WorkspaceParent(key); !ok {
		return false
	}
	p := e.lookupReadyPlatform(chatPlatform(key))
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return false
	}
	for _, h := range st.Handoffs[key] {
		if teamHandoffOpen(h) && !h.Idle.Returned && e.watchOwns(p, h.Owner) {
			if e.reassignFailedWork(idleAssignment{key, h, false}, h) {
				return true
			}
		}
	}
	return false
}

// brokenHandoffHead starts the hand-off of a broken turn (after 「⚠️ 」 in the chat).
const brokenHandoffHead = "这件活停了"

// brokenResumeNoticePrefix starts the notice of a resumed broken turn.
const brokenResumeNoticePrefix = "🔁 上一轮因"

// turnResumeNoticeLine: text is the bridge's own routine resume line (sent as a
// notice, not words of the role).
func turnResumeNoticeLine(text string) bool {
	return strings.HasPrefix(text, turnResumeNotice) || strings.HasPrefix(text, brokenResumeNoticePrefix)
}

// clearSessionInterrupted drops the session's interrupted mark of en: the
// resume carries on the work, so the next turn must not ask whether to.
func clearSessionInterrupted(e *Engine, en TurnJournalEntry) {
	sessions := e.sessionsForEntry(en)
	if sessions == nil {
		return
	}
	s := sessions.GetOrCreateActive(en.SessionKey)
	s.mu.Lock()
	s.Interrupted = nil
	s.mu.Unlock()
	sessions.Save()
}
