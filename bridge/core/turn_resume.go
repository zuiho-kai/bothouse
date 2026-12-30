package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Resume after restart (#618 K4). A bridge stopped or killed mid-turn leaves the
// turn in the journal (turn_journal.go). When the first platform of the next
// process is ready, ResumeInterruptedTurns reads what the earlier process left
// and, per entry, either resumes the turn on its agent session (after the
// process the old bridge left running is gone), or drops it (answered meanwhile,
// left to the timer, superseded), or stops and tells the channel (no progress
// over several resumes, or too old).

// Limits; package variables so tests can shorten them.
var (
	// source: reviewed plan M4 (notes/restart-k4-resume.md item 3): give up after 2 resumes without progress.
	turnResumeMaxNoProgress = 2
	// source: notes/restart-k4-resume.md first-handoff design + item 19: older than two hours is not resumed.
	turnResumeMaxAge = 2 * time.Hour
	// source: reviewed plan M4 (item 3): at most 6 resumes at once.
	turnResumeConcurrency = 6
	// source: reviewed plan M4 (item 3): resume starts 10 seconds apart.
	turnResumeStagger = 10 * time.Second
)

const (
	turnResumeStopNoProgress = "重启后续做两次无进展，已停，需要人看"     // item 19
	turnResumeStopTooOld     = "这件活中断超过两小时，没有自动续做，需要人看" // item 19
	turnResumeNotice         = "🔁 桥重启打断了上一轮，接着做"
)

// source: ExecuteTimerJob's description cut (truncateStr(job.Prompt, 40)).
const turnResumeSummaryRunes = 40

// turnResumeDelivery rides on the TimerJob a resume is delivered through
// (ExecuteTimerJob): it turns the job's message into the resumed turn.
type turnResumeDelivery struct {
	authorization *AuthorizationTurn
	resumedFrom   string // TurnID of the entry this continues (removed when the new one is written)
	trigger       string // the interrupted turn's trigger, kept
	timerJobID    string
	noProgress    int    // the chain's no-progress count, this resume included
	fallback      string // prompt for a fresh session if the resumed one errors at once (S1)
}

// turnResumeHooks lets tests replace delivery, channel notices and reaping.
type turnResumeHooks struct {
	deliver func(en TurnJournalEntry, job *TimerJob) error
	notify  func(en TurnJournalEntry, text string) error
	reap    func(en TurnJournalEntry) error
	ready   func(en TurnJournalEntry) error // platform wait; nil: waitTurnResumePlatform
	// retryDelay / retryFor override turnResumeRetryDelay / turnResumeRetryFor (tests).
	retryDelay, retryFor time.Duration
}

// turnResumeRetryDelay / turnResumeRetryFor: a resume whose platform is not
// ready or whose channel queue is full is retried in this process (K4 must-fix 3).
var (
	turnResumeRetryDelay = 2 * time.Minute
	turnResumeRetryFor   = turnResumeMaxAge
)

const turnResumeNotDelivered = "重启后这件活没能自动续上（%s），需要人看"

type turnResumeAction int

const (
	turnResumeDrop turnResumeAction = iota
	turnResumeDeliver
	turnResumeStop
	turnResumeLeave // not this block's (bg, relay): left on disk
)

type turnResumePlan struct {
	entry    TurnJournalEntry
	action   turnResumeAction
	stopText string
	reason   string
}

// turnResumeEnv is what planTurnResumes asks the engine.
type turnResumeEnv struct {
	now       time.Time
	startTime time.Time
	// timerWillRerun: the timer job will fire again by itself (not fired, in grace).
	timerWillRerun func(jobID string) bool
	// repliedBetween: the entry's session got an assistant reply in [from, to).
	repliedBetween func(en TurnJournalEntry, from, to time.Time) bool
	// answered: a finished turn answered this platform message (answered_messages.go).
	answered func(messageID string) bool
	// watchStopped: the assignment this turn worked on was stopped (closed, or given up
	// after repeated failures); returns the watch title, or "".
	watchStopped func(en TurnJournalEntry) string
}

// planTurnResumes decides, for the entries an earlier process left, what to do
// with each. Pure: entries are copies; the caller applies the plan.
func planTurnResumes(entries []TurnJournalEntry, env turnResumeEnv) []turnResumePlan {
	var plans []turnResumePlan
	superseded := map[string]bool{}
	for _, en := range entries {
		if en.ResumedFrom != "" {
			superseded[en.ResumedFrom] = true
		}
	}
	var candidates []TurnJournalEntry
	for _, en := range entries {
		switch {
		case en.Kind != "" && en.Kind != TurnKindTurn:
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeLeave, reason: "kind " + en.Kind})
		case en.Trigger == "relay" || en.Trigger == "relay_task":
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeLeave, reason: "relay (K6)"})
		case en.Abandoned:
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "abandoned earlier"})
		case en.Trigger == TurnTriggerHeartbeat:
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "heartbeat"})
		case superseded[en.TurnID]:
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "superseded by its resume"})
		case env.watchStopped != nil && env.watchStopped(en) != "":
			// A stop applies to every resume path, the restart resume included (user 2026-11-01:
			// a stopped assignment came back after a bridge restart).
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "assignment stopped: " + env.watchStopped(en)})
		default:
			if en.Held {
				// Its messages never had a turn of their own, so a reply on the chat says nothing
				// about them: each is judged by its own id (#2534).
				if en.dropAnswered(env.answered); len(en.HeldMessages) == 0 {
					plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "its messages were answered"})
					continue
				}
			}
			candidates = append(candidates, en)
		}
	}
	// Only the newest entry per chat is resumed; older ones fold into it.
	sort.SliceStable(candidates, func(a, b int) bool { return candidates[a].StartedAt.Before(candidates[b].StartedAt) })
	newest := map[string]int{} // interactive key -> index in candidates
	for i, en := range candidates {
		newest[turnAuthorizationGroup(en)] = i
	}
	folded, foldedIDs := map[int][]string{}, map[int][]string{} // messages, and the id of each
	fold := func(n int, msgs, ids []string) {
		folded[n] = append(folded[n], msgs...)
		foldedIDs[n] = append(foldedIDs[n], pairIDs(msgs, ids)...)
	}
	for i, en := range candidates {
		if n := newest[turnAuthorizationGroup(en)]; n != i {
			if en.BackgroundWork != "" {
				fold(n, []string{"（桥重启停掉了这个会话派出去、还没交回的后台活：" + en.BackgroundWork + "。先核对它已写出的产物，没做完的接着做或重新派出）"}, nil)
			} else if en.LastUserMessage != "" && !en.Held {
				fold(n, []string{en.LastUserMessage}, []string{en.MessageID})
			}
			if en.Held {
				fold(n, en.HeldMessages, en.QueuedMessageIDs)
			} else {
				fold(n, en.QueuedMessages, en.QueuedMessageIDs)
			}
			plans = append(plans, turnResumePlan{entry: en, action: turnResumeDrop, reason: "older entry on the same chat, folded into the newest"})
		}
	}
	for i, en := range candidates {
		if newest[turnAuthorizationGroup(en)] != i {
			continue
		}
		if f := folded[i]; len(f) > 0 {
			if en.Held {
				en.HeldMessages = append(append([]string{}, f...), en.HeldMessages...)
				en.QueuedMessageIDs = append(append([]string{}, foldedIDs[i]...), en.QueuedMessageIDs...)
				en.dropAnswered(env.answered) // the same message held twice goes out once
			} else {
				ids := pairIDs(en.QueuedMessages, en.QueuedMessageIDs)
				en.QueuedMessages = append(append([]string{}, f...), en.QueuedMessages...)
				en.QueuedMessageIDs = append(append([]string{}, foldedIDs[i]...), ids...)
			}
		}
		p := turnResumePlan{entry: en, action: turnResumeDeliver}
		from := en.InterruptedAt
		if from.IsZero() {
			from = en.StartedAt
		}
		latest := en.StartedAt
		if en.ProgressAt.After(latest) {
			latest = en.ProgressAt
		}
		switch {
		case (en.Trigger == TurnTriggerTimer || en.Trigger == TurnTriggerWorkspace) && en.TimerJobID != "" &&
			env.timerWillRerun != nil && env.timerWillRerun(en.TimerJobID):
			p.action, p.reason = turnResumeDrop, "the timer re-runs the job itself"
		case !en.Held && env.repliedBetween != nil && env.repliedBetween(en, from, env.startTime):
			p.action, p.reason = turnResumeDrop, "a reply came after the interruption"
		default:
			// An entry handed to a resume that never started (ResumedAt set, still here) ran
			// nothing, so it is not a resume without progress (#2534).
			if p.entry.NoProgressCount >= turnResumeMaxNoProgress {
				p.action, p.stopText, p.reason = turnResumeStop, turnResumeStopNoProgress, "no progress"
			} else if env.now.Sub(latest) > turnResumeMaxAge {
				p.action, p.stopText, p.reason = turnResumeStop, turnResumeStopTooOld, "too old"
			}
		}
		plans = append(plans, p)
	}
	return plans
}

// buildTurnResumePrompt is the message the resumed turn sends (#7): what was
// being done, how far it got, check before redoing, and the messages that were
// waiting behind it. withOriginal adds the original message in full (an agent
// that will not see the old context: no session id, or the S1 fresh re-run).
func buildTurnResumePrompt(en TurnJournalEntry, withOriginal bool) string {
	var b strings.Builder
	if en.BackgroundWork != "" {
		// #1894: the turn had ended; only its background work was still running.
		b.WriteString("（桥重启停掉了后台活）重启前派出去、还没交回的后台活被停了：")
		b.WriteString(en.BackgroundWork)
		b.WriteString("\n派出那一轮在做：")
		b.WriteString(turnResumeMessageSummary(en.LastUserMessage))
		b.WriteString("\n它不会再交回了。先核对它已写出的产物，没做完的接着做或重新派出，不要重复已完成的外部动作（push、合 PR、发消息）。")
		if withOriginal && en.LastUserMessage != "" {
			b.WriteString("\n\n原消息全文：\n")
			b.WriteString(en.LastUserMessage)
		}
		return b.String()
	}
	b.WriteString("（桥重启打断了这一轮）重启前在做：")
	b.WriteString(turnResumeMessageSummary(en.LastUserMessage))
	b.WriteString("\n做到：")
	switch {
	case en.LastStep != "" && en.LastText != "":
		b.WriteString("最后一步 " + turnResumeOneLine(en.LastStep, 0) + "；最后输出 " + turnResumeOneLine(en.LastText, 0))
	case en.LastStep != "":
		b.WriteString("最后一步 " + turnResumeOneLine(en.LastStep, 0))
	case en.LastText != "":
		b.WriteString("最后输出 " + turnResumeOneLine(en.LastText, 0))
	default:
		b.WriteString("还没有记录到工具步或输出")
	}
	b.WriteString("\n先核对已有产物再接着做，不要重复已完成的外部动作（push、合 PR、发消息）。")
	if withOriginal && en.LastUserMessage != "" {
		b.WriteString("\n\n原消息全文：\n")
		b.WriteString(en.LastUserMessage)
	}
	if len(en.QueuedMessages) > 0 {
		b.WriteString("\n\n重启时还排着队、没处理的消息（按顺序，一并处理）：")
		for i, m := range en.QueuedMessages {
			fmt.Fprintf(&b, "\n%d. %s", i+1, m)
		}
	}
	return b.String()
}

// Only display summaries omit standalone source marks. The original message
// and queued parts retain them for the agent after recovery.
func turnResumeMessageSummary(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line == voiceNoteMark {
			lines[i] = ""
		} else if rest, ok := strings.CutPrefix(line, latestMark); ok {
			lines[i] = strings.TrimSpace(rest) // #2897: the hand-off showed 「在做：（最新，回这条） …」
		}
	}
	// #1327 follow-up: the entry prepends the message IDs and the native quoted
	// replies instructions to the text; the summary is what the resumed turn
	// reads first, so it must start with the person's own words. Only when a
	// prefix-only message would leave nothing does the folded original stay.
	if body := stripEntryPrefix(lines); len(body) > 0 {
		lines = body
	}
	return turnResumeOneLine(strings.Join(lines, "\n"), turnResumeSummaryRunes)
}

// stripEntryPrefix drops the blocks engine.go prepends before the user's text
// (#1327 follow-up): "[Message IDs: ...]" lines and the native quoted replies
// instructions, plus blank lines between them. It stops at the first other
// line, so the returned lines still begin with the user's own words; nil means
// the message held nothing but prefixes.
func stripEntryPrefix(lines []string) []string {
	for i := 0; i < len(lines); {
		switch line := strings.TrimSpace(lines[i]); {
		case line == "":
			i++
		case strings.HasPrefix(line, "[Message IDs:"):
			i++
		case strings.HasPrefix(strings.Join(lines[i:], "\n"), nativeQuotedReplyInstructions):
			i += strings.Count(nativeQuotedReplyInstructions, "\n") + 1
		default:
			return lines[i:]
		}
	}
	return nil
}

// turnResumeOneLine folds s onto one line, cut to n runes (n <= 0: no cut).
func turnResumeOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if n <= 0 {
		return s
	}
	return truncateRunes(s, n)
}

// agentResumesSessions: agents whose session id resumes the old context
// (Claude --resume, Codex resume). Others get the original message in full.
// Read from cliTraitTable (cli_traits.go).
func agentResumesSessions(agentType string) bool {
	return cliTraitTable[agentType].ResumesSession
}

// turnResumesSession: the turn's agent session can be picked up again by id, by
// the CLI's trait (Claude --resume, Codex resume) or because the running session
// said so (en.AgentCanResume: an ACP server such as DSH advertised session/resume).
// #2897: DSH only had the runtime capability, not a trait row, so every resume of
// it went to a fresh session with the original text re-sent.
func turnResumesSession(en TurnJournalEntry) bool {
	return agentResumesSessions(en.AgentType) || en.AgentCanResume
}

// ResumeInterruptedTurns resumes the turns an earlier process left in the
// journal. Run once per process (onPlatformReady, turnResumeOnce); each
// delivery waits for its own platform.
func (e *Engine) ResumeInterruptedTurns() {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	startTurnSupervisor(e) // the scan also checks running turns' liveness (turn_liveness.go)
	// M1: agent processes an earlier bridge left behind (parent gone) first,
	// journal or not: a failed write, a deleted entry or a turn that ended
	// during the downtime still leaves orphans. Once per dataDir.
	reapStrayAgentProcesses(e.dataDir, StartTime)
	entries := j.Inherited()
	// #2481: a chat a retiring process still runs a turn on is its own until it lets go.
	entries, deferred := splitPeerEntries(e, entries)
	deferToPeer(e, deferred)
	markInheritedTaken(e, entries)
	resumeEntries(e, entries)
	if len(handoverPeerStates(e.dataDir)) > 0 {
		startHandoverTakeover(e) // what they leave later is taken over, and their files go
	}
}

// resumeEntries plans and runs the resume of entries (inherited at start, or taken over from a
// retiring process later).
func resumeEntries(e *Engine, entries []TurnJournalEntry) {
	j := e.turnJournalStore()
	if j == nil || len(entries) == 0 {
		return
	}
	// #2885: a turn that broke off on its own (not the restart) is the break
	// supervisor's, at start as at the break.
	rest := entries[:0:0]
	for _, en := range entries {
		if brokenTurnIsBreak(en) && !en.Held && en.BackgroundWork == "" && en.ResumedAt.IsZero() {
			superviseBroken(e, en.TurnID)
			continue
		}
		rest = append(rest, en)
	}
	entries = rest
	answered := readAnswered(e.dataDir, e.name)
	plans := planTurnResumes(entries, turnResumeEnv{
		now:            time.Now(),
		startTime:      StartTime,
		timerWillRerun: e.timerWillRerun,
		repliedBetween: e.repliedBetween,
		watchStopped:   e.watchStoppedFor,
		answered:       func(id string) bool { return answered[id] },
	})
	var deliveries []TurnJournalEntry
	for _, p := range plans {
		en := p.entry
		switch p.action {
		case turnResumeLeave:
			slog.Info("turn resume: left for another part", "turn", en.TurnID, "reason", p.reason)
		case turnResumeDrop:
			slog.Info("turn resume: dropped", "turn", en.TurnID, "key", en.InteractiveKey, "reason", p.reason)
			if err := j.Delete(en.TurnID); err != nil {
				slog.Warn("turn resume: delete failed", "turn", en.TurnID, "error", err)
			}
		case turnResumeStop:
			slog.Warn("turn resume: giving up", "turn", en.TurnID, "key", en.InteractiveKey, "reason", p.reason, "no_progress", en.NoProgressCount)
			if _, err := j.Update(en.TurnID, func(x *TurnJournalEntry) {
				x.Abandoned = true
				x.NoProgressCount = en.NoProgressCount
			}); err != nil {
				slog.Warn("turn resume: mark abandoned failed", "turn", en.TurnID, "error", err)
			}
			go e.stopTurnResume(en, p.stopText)
		case turnResumeDeliver:
			if _, err := j.Update(en.TurnID, func(x *TurnJournalEntry) {
				x.NoProgressCount = en.NoProgressCount
				// older entries folded in (they are deleted above), answered held messages out
				x.QueuedMessages, x.HeldMessages, x.QueuedMessageIDs = en.QueuedMessages, en.HeldMessages, en.QueuedMessageIDs
			}); err != nil {
				slog.Warn("turn resume: update failed", "turn", en.TurnID, "error", err)
			}
			deliveries = append(deliveries, en)
		}
	}
	sem := make(chan struct{}, max(1, turnResumeConcurrency))
	for i, en := range deliveries {
		go func(i int, en TurnJournalEntry) {
			if i > 0 && !e.sleepCtx(time.Duration(i)*turnResumeStagger) {
				return
			}
			select {
			case sem <- struct{}{}:
			case <-e.ctx.Done():
				return
			}
			defer func() { <-sem }()
			e.deliverTurnResume(en)
		}(i, en)
	}
}

func (e *Engine) sleepCtx(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-e.ctx.Done():
		return false
	}
}

// turnResumePlatform is the platform an entry's chat is on.
func (e *Engine) turnResumePlatform(en TurnJournalEntry) Platform {
	name := en.Platform
	if name == "" {
		if i := strings.Index(en.SessionKey, ":"); i > 0 {
			name = en.SessionKey[:i]
		}
	}
	for _, p := range e.platforms {
		if p.Name() == name {
			return p
		}
	}
	return nil
}

// waitTurnResumePlatform waits until the entry's own platform is ready (#17: a
// platform that connects first must not deliver another's resume early).
func (e *Engine) waitTurnResumePlatform(en TurnJournalEntry) error {
	p := e.turnResumePlatform(en)
	if p == nil {
		return fmt.Errorf("platform %q not found", en.Platform)
	}
	return e.waitTimerPlatformReady(p)
}

func (e *Engine) stopTurnResume(en TurnJournalEntry, text string) {
	if err := e.waitTurnResumePlatform(en); err != nil {
		slog.Warn("turn resume: stop notice not sent", "turn", en.TurnID, "error", err)
		return
	}
	if err := e.turnResumeNotify(en, text); err != nil {
		slog.Warn("turn resume: stop notice failed", "turn", en.TurnID, "error", err)
	}
}

func (e *Engine) turnResumeNotify(en TurnJournalEntry, text string) error {
	if en.CronPin != nil && en.CronPin.Mute {
		return nil
	}
	if e.turnResumeHooks.notify != nil {
		return e.turnResumeHooks.notify(en, text)
	}
	// The routine 「接着做」 line is a bridge notice (12-07 20:16–20:34 the quant channel got 8);
	// the stop lines that need a person (需要人看) stay in the chat itself.
	return e.SendToSessionWithOptions(en.SessionKey, text, nil, nil, SendOptions{Notice: turnResumeNoticeLine(text)})
}

// A queued message belongs to the chat, not to the supplement it waited behind.
// Replace the interrupted entry in one journal write before replaying that queue.
func retireStaleSupplement(e *Engine, id string) {
	if id == "" {
		return
	}
	j := e.turnJournalStore()
	en, ok := j.Get(id)
	if !ok || len(en.QueuedMessages) == 0 {
		e.journalTurnEnd(id, outcomeStopped(outcomeReasonWorkspaceRefused))
		return
	}
	held, err := j.begin(TurnJournalEntry{
		Supersedes: id, Project: en.Project, SessionKey: en.SessionKey, InteractiveKey: en.InteractiveKey,
		Platform: en.Platform, WorkspaceDir: en.WorkspaceDir, Trigger: TurnTriggerUser,
		Held: true, HeldMessages: en.QueuedMessages, QueuedMessageIDs: en.QueuedMessageIDs,
		LastUserMessage: en.QueuedMessages[len(en.QueuedMessages)-1],
	}, false)
	if err != nil {
		slog.Warn("turn resume: could not preserve queued messages", "turn", id, "error", err)
		return
	}
	resumeEntries(e, []TurnJournalEntry{held})
}

// deliverTurnResume resumes one entry: its platform ready, the old agent
// process gone, then the resumed turn sent through ExecuteTimerJob.
func (e *Engine) deliverTurnResume(en TurnJournalEntry) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	ready := e.turnResumeHooks.ready
	if ready == nil {
		ready = e.waitTurnResumePlatform
	}
	delay, retryFor := turnResumeRetryDelay, turnResumeRetryFor
	if e.turnResumeHooks.retryDelay > 0 {
		delay = e.turnResumeHooks.retryDelay
	}
	if e.turnResumeHooks.retryFor > 0 {
		retryFor = e.turnResumeHooks.retryFor
	}
	giveUp := time.Now().Add(retryFor)
	// retry waits and reports whether to try again; on the last failure it says
	// in the channel why the turn was not resumed.
	retry := func(what string, err error) bool {
		if time.Now().Add(delay).Before(giveUp) && e.sleepCtx(delay) {
			slog.Warn("turn resume: "+what+", retrying", "turn", en.TurnID, "error", err)
			return true
		}
		slog.Warn("turn resume: "+what+", giving up", "turn", en.TurnID, "error", err)
		if e.ctx.Err() == nil {
			if nerr := e.turnResumeNotify(en, fmt.Sprintf(turnResumeNotDelivered, what)); nerr != nil {
				slog.Warn("turn resume: not-delivered notice failed", "turn", en.TurnID, "error", nerr)
			}
		}
		return false
	}
	for {
		err := ready(en)
		if err == nil {
			break
		}
		if !retry("平台未就绪", err) {
			return
		}
	}
	if ProcessRetiring() {
		slog.Info("turn resume: left to the newer process", "turn", en.TurnID, "key", en.InteractiveKey)
		return
	}
	reap := e.turnResumeHooks.reap
	if reap == nil {
		reap = e.reapTurnOrphan
	}
	// #2885: a break of this process left its agent to the live session (it
	// stopped or reuses it); only an earlier process's leftovers are reaped.
	liveBreak := brokenTurnIsBreak(en) && !j.isInherited(en.TurnID)
	if liveBreak {
		reap = func(TurnJournalEntry) error { return nil }
	}
	if err := reap(en); err != nil {
		// Two processes on one agent session would corrupt it: do not resume.
		// The entry stays (not abandoned): once the process is gone the next
		// start can still resume it. Say so in the channel (K4 #13).
		slog.Error("turn resume: old agent process still alive, not resuming", "turn", en.TurnID, "pgid", en.AgentPGID, "error", err)
		if nerr := e.turnResumeNotify(en, "重启前的进程还没退出，这件活没有自动续做，需要人看"); nerr != nil {
			slog.Warn("turn resume: stuck notice failed", "turn", en.TurnID, "error", nerr)
		}
		return
	}
	if err := e.checkTurnAuthorization(en.Authorization, "task.resume"); err != nil {
		e.failAuthorizedTurn(en.Authorization)
		slog.Warn("turn resume: authorization denied after orphan cleanup", "turn", en.TurnID, "error", err)
		return
	}
	if en.CronPin != nil {
		// Never attach an isolated CLI session to the role's main chat.
		for {
			err := resumePinnedCron(e, en)
			if errors.Is(err, errCronPinObsolete) {
				if err := j.Delete(en.TurnID); err != nil {
					slog.Warn("cron executor: could not retire obsolete run", "error", err)
				}
				return
			}
			if err == nil || !retry("定时任务尚未启动", err) {
				return
			}
		}
	}
	// Reject a stale claim before attaching its session to a reused workspace.
	// ExecuteTimerJob checks again under the session lock, including on retries.
	if s := en.Supplement; s != nil && !s.current(e, en.SessionKey) {
		slog.Info("turn resume: dropping stale supplement", "turn", en.TurnID, "board", s.Board)
		retireStaleSupplement(e, en.TurnID)
		return
	}
	resumable := turnResumesSession(en) && e.restoreResumeSession(en)
	prompt := buildTurnResumePrompt(en, !resumable)
	fallback := ""
	if resumable {
		fallback = buildTurnResumePrompt(en, true)
	}
	notice := turnResumeNotice
	if brokenTurnIsBreak(en) && !en.Held {
		// #2885: it broke off on its own; say why, never the original message
		// again on a resumed session, and keep the next turn from asking
		// whether to go on (the session's interrupted mark).
		prompt = buildBrokenResumePrompt(en, !resumable)
		fallback = ""
		if resumable {
			fallback = buildBrokenResumePrompt(en, true)
		}
		notice = brokenResumeNotice(en)
		clearSessionInterrupted(e, en)
	}
	if en.Held { // #2481: it never ran; send the held messages themselves
		prompt, fallback = buildHeldTurnPrompt(en), ""
		if resumable {
			fallback = prompt
		}
	}
	noProgress := en.NoProgressCount + 1 // #16: carried on the chain; only progress clears it
	if en.Held {
		noProgress = en.NoProgressCount // its first run is not a resume
	}
	silent := true
	job := &TimerJob{
		ID:          "resume-" + en.TurnID,
		Project:     e.name,
		SessionKey:  en.SessionKey,
		Prompt:      prompt,
		Description: "续做：" + turnResumeMessageSummary(en.LastUserMessage),
		Silent:      &silent,
		SessionMode: "reuse",
		Handoff:     en.Trigger == TurnTriggerWorkspace,
		CreatedAt:   time.Now(),
		resume: &turnResumeDelivery{
			authorization: en.Authorization,
			resumedFrom:   en.TurnID,
			trigger:       en.Trigger,
			timerJobID:    en.TimerJobID,
			noProgress:    noProgress,
			fallback:      fallback,
		},
	}
	if s := en.Supplement; s != nil {
		job.SupplementBoard, job.TaskHandoff = s.Board, s.Handoff
	}
	if !e.multiWorkspace && en.WorkspaceDir != "" {
		job.WorkDir = en.WorkspaceDir
	}
	slog.Info("turn resume: resuming", "turn", en.TurnID, "key", en.InteractiveKey, "trigger", en.Trigger, "no_progress", job.resume.noProgress, "resumable", resumable)
	deliver := e.turnResumeHooks.deliver
	if deliver == nil {
		deliver = func(_ TurnJournalEntry, job *TimerJob) error { return e.ExecuteTimerJob(job) }
	}
	noticed := false
	for {
		if err := e.checkTurnAuthorization(en.Authorization, "task.resume"); err != nil {
			e.failAuthorizedTurn(en.Authorization)
			slog.Warn("turn resume: authorization changed before delivery", "turn", en.TurnID, "error", err)
			return
		}
		if !noticed && !en.Held && e.turnResumeHooks.deliver == nil {
			if err := e.turnResumeNotify(en, notice); err != nil {
				slog.Debug("turn resume: notice failed", "turn", en.TurnID, "error", err)
			} else {
				noticed = true
				notifyResumeOwnerChat(e, en)
			}
		}
		// ResumedAt marks the hand-off (a held entry being delivered takes no more
		// messages); a delivery that failed is rolled back.
		e.markTurnResumed(en.TurnID, time.Now())
		err := e.runTurnResumeTimed(en, job, deliver)
		if err == nil || errors.Is(err, errTurnResumeTimedOut) {
			return
		}
		e.markTurnResumed(en.TurnID, time.Time{})
		if !retry("投递失败："+turnResumeOneLine(err.Error(), turnResumeSummaryRunes), err) {
			return
		}
	}
}

func (e *Engine) markTurnResumed(turnID string, at time.Time) {
	j := e.turnJournalStore()
	if j == nil {
		return
	}
	if _, err := j.Update(turnID, func(x *TurnJournalEntry) { x.ResumedAt = at }); err != nil {
		slog.Warn("turn resume: mark failed", "turn", turnID, "error", err)
	}
}

// restoreResumeSession makes the entry's chat session resume the agent session
// the turn ran on. The session's own id wins; the entry's is written back only
// when the session has none (a fresh session cut off in its first turn, whose
// id the session store had not saved). False when there is no id to resume.
func (e *Engine) restoreResumeSession(en TurnJournalEntry) bool {
	sessions := e.sessionsForEntry(en)
	if sessions == nil {
		return en.AgentSessionID != ""
	}
	s := sessions.GetOrCreateActive(en.SessionKey)
	if cur := s.GetAgentSessionID(); cur != "" {
		// Delivery reuses the channel's main session. When the turn ran on a
		// different agent session (e.g. a new_per_run timer side session),
		// resuming the main id would continue the wrong conversation: fall back
		// to re-sending the original text instead.
		if en.AgentSessionID != "" && en.AgentSessionID != cur {
			slog.Info("turn resume: not resumable, agent session differs from main session",
				"turn", en.TurnID, "journal_session", en.AgentSessionID, "main_session", cur)
			return false
		}
		return true
	}
	if en.AgentSessionID == "" {
		return false
	}
	s.SetAgentSessionID(en.AgentSessionID, en.AgentType)
	sessions.Save()
	return true
}

func (e *Engine) sessionsForEntry(en TurnJournalEntry) *SessionManager {
	if en.WorkspaceDir != "" {
		if _, sessions, err := e.getOrCreateWorkspaceAgent(en.WorkspaceDir); err == nil {
			return sessions
		}
		return nil
	}
	return e.sessions
}

// timerWillRerun: the timer scheduler fires a job that is not marked fired and
// is within the missed-job grace by itself at start (timer.go Start), so a
// resume would run it twice (#14).
func (e *Engine) timerWillRerun(jobID string) bool {
	if e.timerScheduler == nil || e.timerScheduler.store == nil {
		return false
	}
	job := e.timerScheduler.store.Get(jobID)
	if job == nil {
		return false
	}
	if job.OwnerOnly && job.ReportID != "" {
		return true
	}
	return !job.Fired && !job.ScheduledAt.Before(StartTime.Add(-missedJobGracePeriod))
}

// repliedBetween: the entry's own session got an assistant reply in [from, to)
// (#13, #18): it was answered after the interruption; do not resume it. A
// scheduled run on a side session (interactive key "<key>#cron:<id>" or
// "#timer:<id>") is checked on that side session, not on the channel's main
// session: a main-session reply does not answer the run (#2069).
func (e *Engine) repliedBetween(en TurnJournalEntry, from, to time.Time) bool {
	sessions := e.sessionsForEntry(en)
	if sessions == nil {
		return false
	}
	var s *Session
	if id := sideSessionIDOf(en.InteractiveKey); id != "" {
		if s = sessions.FindByID(id); s == nil {
			return false
		}
	} else {
		s = sessions.GetOrCreateActive(en.SessionKey)
	}
	for _, h := range s.GetHistory(0) {
		if h.Role == "assistant" && !h.Timestamp.Before(from) && h.Timestamp.Before(to) {
			return true
		}
	}
	return false
}

// sideSessionIDOf returns the side session id in a scheduled run's interactive
// key (engine_sched.go: "<key>#cron:<id>", "<key>#timer:<id>"), or "".
func sideSessionIDOf(iKey string) string {
	for _, sep := range []string{"#cron:", "#timer:"} {
		if i := strings.LastIndex(iKey, sep); i >= 0 {
			return iKey[i+len(sep):]
		}
	}
	return ""
}

// ---- S1: a resumed session that fails at once ----

// armResumeRetry marks the turn starting on state as a resume to watch (S1):
// only when it has a fallback and resumes an existing agent session. A plain
// message clears the mark.
func (e *Engine) armResumeRetry(state *interactiveState, session *Session, fallback string) {
	armed := fallback != "" && session != nil && session.GetAgentSessionID() != ""
	state.mu.Lock()
	state.resumeArmed = armed
	state.resumeFailed, state.resumeFailedQueued = "", nil
	state.mu.Unlock()
}

func recordResumeFailedLocked(state *interactiveState, errMsg string, chained *queuedMessage) {
	if strings.TrimSpace(errMsg) == "" {
		errMsg = "resumed session returned an error"
	}
	state.resumeFailed, state.resumeFailedQueued = errMsg, nil
	if chained != nil {
		q := *chained
		state.resumeFailedQueued = &q
	}
}

// takeResumeFirstResultError reports (and records for the caller) a resumed
// turn whose first result is an error result. It disarms the mark either way.
func (e *Engine) takeResumeFirstResultError(state *interactiveState, input *inputTurn, event Event, chained *queuedMessage) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	armed := state.resumeArmed
	state.resumeArmed = false
	if !armed || input != nil {
		return false
	}
	if isErr, _ := event.Metadata[MetaResultIsError].(bool); !isErr {
		return false
	}
	// Stop / cancel / capacity / prompt-too-long keep their own paths.
	if state.turnCancelled || e.resumeErrorExcluded(event.Content) {
		return false
	}
	recordResumeFailedLocked(state, event.Content, chained)
	return true
}

// takeResumeFirstError is takeResumeFirstResultError for an EventError.
func (e *Engine) takeResumeFirstError(state *interactiveState, errMsg string, chained *queuedMessage) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	armed := state.resumeArmed
	state.resumeArmed = false
	if !armed || state.turnCancelled || e.resumeErrorExcluded(errMsg) {
		return false
	}
	recordResumeFailedLocked(state, errMsg, chained)
	return true
}

// resumeErrorExcluded: errors S1 must not treat as a failed resume. A stopping
// bridge keeps the turn for the next start; capacity and prompt-too-long have
// their own retries (runTurnWithCapacityRetry / retryFreshOnPromptTooLong).
func (e *Engine) resumeErrorExcluded(errMsg string) bool {
	return e.isStoppingForJournal() || isModelCapacityError(errMsg) || isPromptTooLongError(errMsg) || isIncompleteUpstreamStream(errMsg) || isNoPublicAnswerError(errMsg)
}

func (s *interactiveState) takeResumeFailed() (string, *queuedMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	errMsg, q := s.resumeFailed, s.resumeFailedQueued
	s.resumeFailed, s.resumeFailedQueued = "", nil
	return errMsg, q
}

// missingSessionRe matches CLI/agent errors reporting that the resumed
// conversation, session, or thread ID no longer exists on the backend.
var missingSessionRe = regexp.MustCompile(`(?i)\b(?:no conversation found|(?:no such|unknown)\s+(?:conversation|session|thread)\b|(?:conversation|session|thread)\b[^\n]{0,80}\bnot found\b)`)

func isMissingSessionError(errMsg string) bool {
	return missingSessionRe.MatchString(errMsg)
}

// takeMissingSessionError records a missing-session error for a single
// automatic retry on a fresh session, across all agents.
func takeMissingSessionError(e *Engine, state *interactiveState, errMsg string, chained *queuedMessage) bool {
	if !isMissingSessionError(errMsg) {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.turnCancelled || e.resumeErrorExcluded(errMsg) {
		return false
	}
	recordResumeFailedLocked(state, errMsg, chained)
	return true
}

// retryFreshOnResumeError re-runs a resumed turn whose resumed session failed
// at once (S1) or whose agent session ID no longer exists on a fresh session,
// once: the agent session id is cleared, the old one handed over (HandoffFrom)
// when the agent can read it (unless the old session is gone), and the prompt
// carries the original message in full. Must be called with the session
// locked; true when the re-run took over the lock. Otherwise the error is
// reported.
func (e *Engine) retryFreshOnResumeError(p Platform, msg Message, errMsg string, old *interactiveState, session *Session, sessions *SessionManager, agent Agent, interactiveKey, workspaceDir, ccSessionKey string) bool {
	if e.isStoppingForJournal() {
		// Stopping: keep the agent session id so the next start can --resume it.
		slog.Info("resumed turn error during shutdown; not re-running", "session", interactiveKey, "error", errMsg)
		return false
	}
	missingSession := isMissingSessionError(errMsg)
	if (msg.resumeFallback == "" && !missingSession) || msg.freshRetried {
		e.send(p, msg.ReplyCtx, fmt.Sprintf(e.i18n.T(MsgError), errMsg))
		return false
	}
	id := session.GetAgentSessionID()
	session.SetAgentSessionID("", agent.Name())
	if id != "" && !missingSession {
		if _, ok := agent.(SessionHandoffReader); ok {
			session.SetHandoffFrom(id, "桥重启后续做旧会话出错")
		}
	}
	sessions.Save()
	if missingSession {
		slog.Warn("agent session not found, re-running on a fresh session", "old_agent_session", id, "session", interactiveKey, "error", errMsg)
		if e.next == nil {
			e.sendSystemNotice(p, msg.ReplyCtx, "♻️ 原会话已失效或找不到，已自动开新会话重来一次")
		}
	} else {
		slog.Info("turn resume: resumed session failed, re-running on a fresh session", "old_agent_session", id, "error", errMsg)
		if e.next == nil {
			e.sendSystemNotice(p, msg.ReplyCtx, "♻️ 续做时旧会话报错，开新会话带上原消息重来一次")
		}
	}
	if msg.resumeFallback != "" {
		msg.Content = msg.resumeFallback
		msg.resumeFallback = ""
	}
	return e.rerunOnFreshSession(p, msg, old, session, sessions, agent, interactiveKey, workspaceDir, ccSessionKey)
}

// ---- relay sessions (#8: sessions a relay starts are closed on stop too) ----

// errRelayWorkspaceReset reports that a relay run was stopped because its
// workspace session was reset (park, archive, handback, or stale release).
var errRelayWorkspaceReset = errors.New("relay stopped: workspace session reset")

type trackedRelay struct {
	workspaceKey string
	relayKey     string
	session      *Session
	cancel       context.CancelFunc
	stopCh       chan struct{}
	stopOnce     sync.Once

	mu           sync.Mutex
	stopped      bool
	agentSession AgentSession
}

func (r *trackedRelay) isStopped() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	stopped := r.stopped
	r.mu.Unlock()
	return stopped
}

// attach binds a started AgentSession to the tracked relay. If a workspace reset
// already stopped this relay while StartSession was in flight, attach closes as
// immediately and returns false so the caller aborts without sending.
func (r *trackedRelay) attach(as AgentSession) bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		if as != nil {
			as.Close()
		}
		return false
	}
	r.agentSession = as
	r.mu.Unlock()
	return true
}

// closeSession detaches and closes the current AgentSession once.
func (r *trackedRelay) closeSession() {
	if r == nil {
		return
	}
	r.mu.Lock()
	as := r.agentSession
	r.agentSession = nil
	r.mu.Unlock()
	if as != nil {
		as.Close()
	}
}

func (r *trackedRelay) stopAndTakeSession() AgentSession {
	r.mu.Lock()
	r.stopped = true
	as := r.agentSession
	r.agentSession = nil
	r.mu.Unlock()
	r.stopOnce.Do(func() { close(r.stopCh) })
	if r.cancel != nil {
		r.cancel()
	}
	return as
}

// saveSessionID persists an agent session ID only while this relay has not been
// stopped by a workspace reset. Checking stopped and updating Session under r.mu
// prevents a late startup from mutating the old Session after ResetTeamWorkspaceSessions
// marks it stopped.
func (r *trackedRelay) saveSessionID(sessions *SessionManager, agentName, id string, force bool) bool {
	if id == "" || r == nil || r.session == nil {
		return false
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return false
	}
	var changed bool
	if force {
		r.session.SetAgentSessionID(id, agentName)
		changed = true
	} else {
		changed = r.session.CompareAndSetAgentSessionID(id, agentName)
	}
	r.mu.Unlock()
	if !changed {
		return false
	}
	if sessions != nil {
		pendingName := r.session.GetName()
		if pendingName != "" && pendingName != "session" && pendingName != "default" {
			sessions.SetSessionName(id, pendingName)
		}
		sessions.Save()
	}
	return true
}

func (r *trackedRelay) clearSessionID(sessions *SessionManager, agentName string) bool {
	if r == nil || r.session == nil {
		return false
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return false
	}
	r.session.SetAgentSessionID("", agentName)
	r.mu.Unlock()
	if sessions != nil {
		sessions.Save()
	}
	return true
}

func relayWorkspaceKey(relaySessionKey, ccSessionKey string) string {
	ws := normIsoChat(relaySessionKey)
	if !strings.Contains(ws, ":") && ccSessionKey != "" {
		ws = normIsoChat(ccSessionKey)
	}
	return ws
}

type relaySessionSet struct {
	orders   nativeOrders
	mu       sync.Mutex
	list     []AgentSession
	runs     map[*trackedRelay]struct{}
	nextWork uint64
	work     map[string]activityRelay
}

func (e *Engine) beginTrackedRelay(workspaceKey, relayKey string, session *Session, cancel context.CancelFunc) *trackedRelay {
	run := &trackedRelay{
		workspaceKey: workspaceKey,
		relayKey:     relayKey,
		session:      session,
		cancel:       cancel,
		stopCh:       make(chan struct{}),
	}
	e.relaySessions.mu.Lock()
	if e.relaySessions.runs == nil {
		e.relaySessions.runs = make(map[*trackedRelay]struct{})
	}
	e.relaySessions.runs[run] = struct{}{}
	e.relaySessions.mu.Unlock()
	return run
}

func (e *Engine) endTrackedRelay(run *trackedRelay) {
	if e == nil || run == nil {
		return
	}
	e.relaySessions.mu.Lock()
	delete(e.relaySessions.runs, run)
	e.relaySessions.mu.Unlock()
	run.closeSession()
	if run.cancel != nil {
		run.cancel()
	}
}

// markWorkspaceRelaysStopped stops every starting, running, or draining relay
// belonging to workspaceKey ("<platform>:<id>") and returns any live AgentSessions
// grouped by relayKey so the caller can close them outside locks.
func (e *Engine) markWorkspaceRelaysStopped(workspaceKey string) map[string][]AgentSession {
	if e == nil || workspaceKey == "" {
		return nil
	}
	var matched []*trackedRelay
	e.relaySessions.mu.Lock()
	for run := range e.relaySessions.runs {
		if run.workspaceKey == workspaceKey {
			matched = append(matched, run)
			delete(e.relaySessions.runs, run)
		}
	}
	e.relaySessions.mu.Unlock()

	var live map[string][]AgentSession
	for _, run := range matched {
		if as := run.stopAndTakeSession(); as != nil {
			if live == nil {
				live = make(map[string][]AgentSession)
			}
			live[run.relayKey] = append(live[run.relayKey], as)
		}
	}
	return live
}

// trackRelaySession registers an agent session a relay started itself (it is
// not in interactiveStates), so Stop closes it under the same budget and hard
// kill. Dead ones are dropped as new ones come.
func (e *Engine) trackRelaySession(as AgentSession) {
	if as == nil {
		return
	}
	e.relaySessions.mu.Lock()
	defer e.relaySessions.mu.Unlock()
	live := e.relaySessions.list[:0]
	for _, s := range e.relaySessions.list {
		if s != as && s.Alive() {
			live = append(live, s)
		}
	}
	e.relaySessions.list = append(live, as)
}

// takeLiveRelaySessions returns the registered relay sessions still alive and
// clears the registry.
func (e *Engine) takeLiveRelaySessions() []AgentSession {
	e.relaySessions.mu.Lock()
	runs := make([]*trackedRelay, 0, len(e.relaySessions.runs))
	for run := range e.relaySessions.runs {
		runs = append(runs, run)
	}
	e.relaySessions.runs = nil
	list := e.relaySessions.list
	e.relaySessions.list = nil
	e.relaySessions.mu.Unlock()

	var out []AgentSession
	for _, run := range runs {
		if as := run.stopAndTakeSession(); as != nil && as.Alive() {
			out = append(out, as)
		}
	}
	for _, s := range list {
		if s.Alive() {
			out = append(out, s)
		}
	}
	return out
}

// watchStoppedFor returns the title of a stopped watch this interrupted turn belongs to, or "".
// A watch is stopped when it was closed (the user or the primary role stopped it) or when it
// gave up after repeated failures. The turn belongs to it when the turn's message is the
// watch's wake (it carries the title), or when the watch is this role's and stopped after the
// turn began. A newer open watch with the same title means the work was handed out again.
func (e *Engine) watchStoppedFor(en TurnJournalEntry) string {
	if e.dataDir == "" || en.InteractiveKey == "" {
		return ""
	}
	key := teamChatKey(en.InteractiveKey)
	plat, _, _ := strings.Cut(key, ":")
	p := e.lookupReadyPlatform(plat)
	mine := func(owner string) bool {
		if owner == e.name || owner == e.DisplayName() {
			return true
		}
		return p != nil && owner != "" && e.watchOwns(p, owner)
	}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		slog.Error("turn resume: workspace state unreadable; not resumed", "workspace", key, "error", err)
		return "workspace state unreadable"
	}
	var list []TeamHandoff
	list = append(list, st.ScriptWatches[key]...)
	for _, h := range st.Handoffs[key] {
		if h.Idle.Reported && !h.Idle.Returned {
			list = append(list, h) // a workspace handoff that gave up; normal closes are returns
		}
	}
	reopened := map[string]bool{}
	for _, h := range st.ScriptWatches[key] {
		if teamHandoffOpen(h) && !h.Idle.Reported {
			reopened[h.Title] = true
		}
	}
	teamWorkspaceStore.mu.Unlock()
	for _, h := range list {
		stop := h.Closed
		if stop.IsZero() && h.Idle.Reported {
			stop = h.Idle.Ended
		}
		if stop.IsZero() || h.Title == "" || reopened[h.Title] {
			continue
		}
		// Long titles are cut with "…" in the wake text; match on the part before it.
		title := strings.TrimSpace(strings.TrimSuffix(h.Title, "…"))
		if len([]rune(title)) >= 6 && strings.Contains(en.LastUserMessage, title) || mine(h.Owner) && stop.After(en.StartedAt) {
			return h.Title
		}
	}
	return ""
}

// ---- a resumed scheduled turn keeps its schedule's time limit ----

var errTurnResumeTimedOut = errors.New("resumed scheduled turn timed out")

// turnResumeTimeout is the time limit a resumed turn carries on: a cron/timer
// turn keeps its job's limit (nil timeout = the 30m default, 0 = none), as when it
// ran from the scheduler; a workspace wake-up keeps its job's limit only when the
// job still says so; anything else (a user's own turn) has none. Before, a timer
// turn resumed after a restart went through ExecuteTimerJob directly, outside the
// scheduler's wait, so no limit applied: 11-03 caihongmao's outing turn resumed at
// 20:12 and held her session until 23:52.
func (e *Engine) turnResumeTimeout(en TurnJournalEntry) time.Duration {
	switch en.Trigger {
	case TurnTriggerTimer, TurnTriggerWorkspace:
		if en.TimerJobID != "" && e.timerScheduler != nil && e.timerScheduler.store != nil {
			if job := e.timerScheduler.store.Get(en.TimerJobID); job != nil {
				return job.ExecutionTimeout()
			}
		}
		if en.Trigger == TurnTriggerTimer {
			return defaultTimerJobTimeout
		}
	case TurnTriggerCron:
		// The journal does not name the cron job; its default limit applies.
		return (&CronJob{}).ExecutionTimeout()
	}
	return 0
}

// runTurnResumeTimed delivers the resume and, when the interrupted turn had a
// time limit, stops it once that runs out (counted from the resume), the same way
// the scheduler stops a timed-out run (StopScheduledTurn).
func (e *Engine) runTurnResumeTimed(en TurnJournalEntry, job *TimerJob, deliver func(TurnJournalEntry, *TimerJob) error) error {
	limit := e.turnResumeTimeout(en)
	if limit <= 0 {
		return deliver(en, job)
	}
	done := make(chan error, 1)
	go func() { done <- deliver(en, job) }()
	t := time.NewTimer(limit)
	defer t.Stop()
	defer e.armScheduledTurnWarning(job.ID, limit).Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
		stopped := e.StopScheduledTurn(job.ID)
		slog.Warn("turn resume: resumed scheduled turn timed out; stopping it", "turn", en.TurnID, "trigger", en.Trigger, "limit", limit, "stopped", stopped)
		return errTurnResumeTimedOut
	}
}
