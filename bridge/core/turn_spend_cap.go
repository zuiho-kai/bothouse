package core

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Per-turn spend cap (#1701), off unless [turn_spend_cap] sets it (#2786, user 12-11
// 「不要搞费用上限」). When set, a cron turn, a timer turn and any turn in a workspace channel
// may cost at most a fixed amount; a turn that goes over is stopped mid-way, the way /stop
// stops it, and its chat is told which task, how much it spent and what the cap is.
//
// The spend of a running turn is read from the CLI's own session log (UsageLogSource, the
// logs the usage page imports): the lines written since the turn started, priced with the
// usage price table. A backend without such a log cannot be measured mid-turn and keeps
// only its time limit.

// TurnSpendCaps is the most one turn may cost, in USD, by kind of turn. Zero means no cap.
type TurnSpendCaps struct {
	Cron      float64 `toml:"cron"`
	Timer     float64 `toml:"timer"`
	Workspace float64 `toml:"workspace"` // any turn in a workspace channel, whoever started it
}

// turnWarnAt is the share of a turn's spend cap, and of a scheduled turn's time limit, at which
// the turn is told to hand in what it has (#1744). Before, a turn over its limit was only
// stopped: 11-16 23:02 a cron turn at 1.016 USD of 1 was cut and left nothing.
// 数据：上限原是一轮正常花费（p75）的 5 倍，八成处提醒，留下的两成正好是一轮正常花费，够写完答复。
const turnWarnAt = 0.8

// turnSpendCheckEvery is how often a capped turn's spend is read from the logs.
// 沿用已有配置：和 boardAutostartEvery 一样的 15 秒轮询。
const turnSpendCheckEvery = boardAutostartEvery

// turnSpendToolGrace is how long a turn over its cap may keep running so that the tool call
// open at that moment finishes (#2271). 12-02 18:23 a timer turn was stopped 6 seconds into
// the one command that placed its orders and posted its signal: the book kept a half-done
// order and the signal went out 14 minutes late. Only the call open when the cap was crossed
// is waited for; the next one is not let start.
// 数据：本机守则「超过 2 分钟的命令用 bgrun 后台起」，前台命令按规矩 2 分钟内跑完，等满 2 分钟还没完就照常停。
const turnSpendToolGrace = 2 * time.Minute

// turnSpendHoldCheckEvery is how often the spend cap looks again while it waits for that call,
// so the turn stops within a second of the call returning rather than up to a whole check later.
const turnSpendHoldCheckEvery = time.Second

const (
	turnSpendCron      = "cron"
	turnSpendTimer     = "timer"
	turnSpendWorkspace = "workspace"
)

type turnSpendSetup struct {
	sources []UsageLogSource
	prices  map[string]TokenPrice
	caps    TurnSpendCaps
}

var turnSpendCfg atomic.Pointer[turnSpendSetup]

// SetTurnSpendCap sets the per-turn spend cap: sources are the CLI logs spend is read
// from, prices the usage price table (UsagePricesWithDefaults), caps the configured limits.
func SetTurnSpendCap(sources []UsageLogSource, prices map[string]TokenPrice, caps TurnSpendCaps) {
	turnSpendCfg.Store(&turnSpendSetup{sources: sources, prices: prices, caps: caps})
}

// turnSpendMeter adds up what one turn has cost so far.
type turnSpendMeter struct {
	sources  []UsageLogSource
	prices   map[string]TokenPrice
	since    time.Time                  // the turn's start: older log lines belong to earlier turns
	files    map[string]*UsageFileState // log file -> how far it was read
	fileSIDs map[string]string          // log file -> resolved session id
	srcFiles []map[string]struct{}      // per-source tracked log files (kept even if ids shrinks)
	costs    map[string]float64         // record key -> USD; one response is logged on several lines
	total    float64
	warned   map[string]bool // models without a price; each is warned about once
	// unpriced: models whose usage was left out of total because neither the table nor
	// their family has a rate (#2838). #1754 charged them at the table's highest rate so
	// that they could reach the cap; a new model's turns were then stopped on a made-up
	// price (gpt-6.2: 16 stops on 12-09 and 12-11 at 30/180 USD per Mtok, real 2/10). A
	// cap only stops a turn on a price that is known; the bridge names models in use
	// without one when it starts (ReportUnpricedModels).
	unpriced map[string]bool
}

func newTurnSpendMeter(cfg *turnSpendSetup, since time.Time) *turnSpendMeter {
	return &turnSpendMeter{
		sources:  cfg.sources,
		prices:   cfg.prices,
		since:    since,
		files:    map[string]*UsageFileState{},
		fileSIDs: map[string]string{},
		srcFiles: make([]map[string]struct{}, len(cfg.sources)),
		costs:    map[string]float64{},
		warned:   map[string]bool{},
		unpriced: map[string]bool{},
	}
}

// read adds the usage logged since the last call by the agent sessions ids and returns the
// turn's total. skipExisting (the call at turn start) only notes how long each log already
// is, so a long session's history is not parsed again every turn; a log first seen later
// (a subagent, a new session) is read from its start, and since drops its older lines.
func (m *turnSpendMeter) read(ids map[string]bool, skipExisting bool) float64 {
	for i, src := range m.sources {
		tracked := m.srcFiles[i]
		if len(ids) == 0 && len(tracked) == 0 {
			continue
		}
		var files []string
		var err error
		if loc, ok := src.(UsageSessionFileLocator); ok {
			if len(ids) > 0 {
				files, err = loc.FilesForSessions(ids)
				if err != nil {
					continue
				}
			}
			for f := range tracked {
				if !containsString(files, f) {
					files = append(files, f)
				}
			}
		} else {
			files, err = src.Files()
			if err != nil {
				continue
			}
		}
		for _, f := range files {
			st := m.files[f]
			sid := m.fileSIDs[f]
			if st == nil {
				sid = src.SessionID(f)
				if sid == "" || !ids[sid] {
					continue
				}
				st = &UsageFileState{}
				m.files[f] = st
				m.fileSIDs[f] = sid
				if m.srcFiles[i] == nil {
					m.srcFiles[i] = map[string]struct{}{}
				}
				m.srcFiles[i][f] = struct{}{}
				if skipExisting {
					if fi, err := os.Stat(f); err == nil {
						st.observe(fi)
						st.Offset = fi.Size()
					}
					continue
				}
			} else if sid == "" {
				sid = src.SessionID(f)
				m.fileSIDs[f] = sid
			}
			var recs []UsageRecord
			if r, ok := src.(UsageFileReader); ok {
				recs, _ = r.ReadUsage(f, sid, st)
			} else {
				recs, _ = readUsageLines(f, src, sid, st)
			}
			for _, r := range recs {
				m.add(r)
			}
		}
	}
	return m.total
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func (m *turnSpendMeter) add(r UsageRecord) {
	if r.Time.Before(m.since) || r.Model == syntheticModel {
		return
	}
	price, ok := lookupPrice(m.prices, r.Model)
	if !ok {
		if fp, from, found := familyPrice(m.prices, r.Model); found {
			if !m.warned[r.Model] {
				m.warned[r.Model] = true
				slog.Warn("turn spend cap: model has no price, charging it at its family's previous version", "model", r.Model, "priced_as", from)
			}
			price, ok = fp, true
		}
	}
	if !ok {
		// No price and no earlier version to borrow one from: not counted, so the turn is
		// never stopped on a guess.
		if !m.unpriced[r.Model] {
			m.unpriced[r.Model] = true
			slog.Warn("turn spend cap: model has no price, its usage is not counted towards the cap; add it to [usage_prices]", "model", r.Model)
		}
		return
	}
	cost := (float64(r.Input)*price.Input + float64(r.Output)*price.Output + float64(r.CacheRead)*price.CacheRead + float64(r.CacheWrite)*price.CacheWrite) / 1e6 // SPEC: TokenPrice is per million tokens
	if r.Key == "" {
		m.total += cost
		return
	}
	m.total += cost - m.costs[r.Key]
	m.costs[r.Key] = cost
}

// turnSpendWatch is the cap armed for one turn.
type turnSpendWatch struct {
	state   *interactiveState
	session *Session
	iKey    string
	tok     uint64
	kind    string
	limit   float64
	name    string // the job's description, or the workspace turn's task line
	id      string // the job id, or the workspace channel
	meter   *turnSpendMeter
	warned  bool    // the hand-in reminder went out, or could not be delivered; it is tried once
	stopAt  float64 // the spend the turn is stopped over: limit, or more for a late reminder
	// holdSince: when the turn went over while a tool call was open (zero: not holding);
	// holdSeq: state.toolSeq then, so only that call is waited for.
	holdSince time.Time
	holdSeq   uint64
}

// turnSpendKind is the cap a turn runs under: the workspace one for any turn in a workspace
// channel and for a workspace wake-up, else its cron or timer one; "" for every other turn.
func (e *Engine) turnSpendKind(trigger, chatKey string) string {
	switch {
	case trigger == TurnTriggerWorkspace || e.isTeamWorkspaceChat(chatKey):
		return turnSpendWorkspace
	case trigger == TurnTriggerCron:
		return turnSpendCron
	case trigger == TurnTriggerTimer:
		return turnSpendTimer
	}
	return ""
}

// armTurnSpendCap runs as every turn starts, next to armScheduledTurnTimeout, and watches a
// capped turn's spend until the turn ends (disarmTurnSpendCap) or goes over.
func (e *Engine) armTurnSpendCap(state *interactiveState, session *Session, iKey, trigger, timerJobID, cronJobID, chatKey string) {
	if w := e.newTurnSpendWatch(state, session, iKey, trigger, timerJobID, cronJobID, chatKey); w != nil {
		go e.watchTurnSpend(w, turnSpendCheckEvery)
	}
}

// newTurnSpendWatch arms the cap of the turn starting on state; nil for a turn without one.
func (e *Engine) newTurnSpendWatch(state *interactiveState, session *Session, iKey, trigger, timerJobID, cronJobID, chatKey string) *turnSpendWatch {
	cfg := turnSpendCfg.Load()
	if cfg == nil || state == nil {
		return nil
	}
	w := &turnSpendWatch{state: state, session: session, iKey: iKey, kind: e.turnSpendKind(trigger, chatKey)}
	switch w.kind {
	case turnSpendCron:
		w.limit, w.id = cfg.caps.Cron, cronJobID
		if e.cronScheduler != nil && e.cronScheduler.store != nil {
			if job := e.cronScheduler.store.Get(cronJobID); job != nil {
				w.name = turnSpendJobName(job.Description, job.Prompt)
			}
		}
	case turnSpendTimer:
		w.limit, w.id = cfg.caps.Timer, timerJobID
		if e.timerScheduler != nil && e.timerScheduler.store != nil {
			if job := e.timerScheduler.store.Get(timerJobID); job != nil {
				w.name = turnSpendJobName(job.Description, job.Prompt)
			}
		}
	case turnSpendWorkspace:
		w.limit, w.id = cfg.caps.Workspace, chatKey
	default:
		return nil
	}
	if w.limit <= 0 {
		return nil // no cap for this kind of turn
	}
	w.stopAt = w.limit
	w.tok = scheduledWatchSeq.Add(1)
	w.meter = newTurnSpendMeter(cfg, time.Now())
	state.mu.Lock()
	state.spendWatch = w.tok
	if w.kind == turnSpendWorkspace {
		w.name = state.turnDesc
	} else if w.kind == turnSpendTimer && w.name == "" {
		// Fired queued timers strip Prompt on MarkFired; fall back to the queued turn's boardDesc.
		w.name = strings.TrimPrefix(strings.TrimPrefix(state.turnDesc, "⏰ "), "♻️ ")
	}
	state.mu.Unlock()
	return w
}

// turnSpendJobName names a job the way noticeMissed does: its description, else the start
// of its prompt.
func turnSpendJobName(desc, prompt string) string {
	if desc == "" {
		desc = truncateStr(prompt, 40) // 沿用已有配置：noticeMissed 的 40 字
	}
	return desc
}

// disarmTurnSpendCap ends the watch of the turn that just finished on state.
func (e *Engine) disarmTurnSpendCap(state *interactiveState) {
	state.mu.Lock()
	state.spendWatch = 0
	state.mu.Unlock()
}

// sessionIDs lists the agent session ids the turn runs under right now (a new session gets
// its id after the first event; a fork changes it).
func (w *turnSpendWatch) sessionIDs() map[string]bool {
	ids := map[string]bool{}
	if w.session != nil {
		ids[w.session.GetAgentSessionID()] = true
	}
	w.state.mu.Lock()
	as := w.state.agentSession
	w.state.mu.Unlock()
	if as != nil {
		ids[as.CurrentSessionID()] = true
	}
	delete(ids, "")
	return ids
}

func (e *Engine) watchTurnSpend(w *turnSpendWatch, every time.Duration) {
	w.meter.read(w.sessionIDs(), true)
	t := time.NewTimer(every)
	defer t.Stop()
	for range t.C {
		if !e.checkTurnSpend(w) {
			return
		}
		next := every
		if !w.holdSince.IsZero() && turnSpendHoldCheckEvery < next {
			next = turnSpendHoldCheckEvery
		}
		t.Reset(next)
	}
}

// checkTurnSpend reads the turn's spend once. At turnWarnAt of the cap the turn is told, once,
// to hand in what it has; over the cap it is stopped. Spend is read every turnSpendCheckEvery,
// so one reading can jump from under turnWarnAt to over the cap: that turn is told then, and
// stopped only after the room an on-time reminder leaves (the cap's last 1-turnWarnAt). A turn
// that cannot be told (the agent takes no mid-turn input) is stopped at the cap as before.
// It returns false when the watch is over (the turn ended, or was stopped here).
func (e *Engine) checkTurnSpend(w *turnSpendWatch) bool {
	w.state.mu.Lock()
	live := w.state.spendWatch == w.tok
	w.state.mu.Unlock()
	if !live || (e.ctx != nil && e.ctx.Err() != nil) {
		return false
	}
	spent := w.meter.read(w.sessionIDs(), false)
	if !w.warned && spent >= w.limit*turnWarnAt {
		w.warned = true
		told := e.tellTurnToHandIn(w.state, w.iKey, e.i18n.Tf(MsgTurnSpendWarn, spendUSD(spent), spendUSD(w.limit)))
		if told && spent > w.limit {
			w.stopAt = w.limit * (2 - turnWarnAt)
		}
		slog.Info("turn near its spend cap; told it to hand in", "project", e.name, "session", w.iKey, "kind", w.kind,
			"id", w.id, "spent_usd", spent, "cap_usd", w.limit, "told", told)
	}
	if spent <= w.stopAt {
		return true
	}
	if holdForOpenTool(e.name, w, spent) {
		return true
	}
	e.fireTurnSpendCap(w, spent)
	return false
}

// holdForOpenTool reports whether a turn over its cap is left running a while longer: a tool
// call was open when it went over, that call has not returned, no later call has started, and
// turnSpendToolGrace has not passed (#2271). A command cut half way can leave what it changed
// half done; the turn is stopped as soon as the call returns.
func holdForOpenTool(project string, w *turnSpendWatch, spent float64) bool {
	open, seq := w.state.toolsOpen.Load() > 0, w.state.toolSeq.Load()
	if w.holdSince.IsZero() {
		if !open {
			return false
		}
		w.holdSince, w.holdSeq = time.Now(), seq
		slog.Info("turn over its spend cap; letting the open tool call finish first", "project", project, "session", w.iKey,
			"kind", w.kind, "id", w.id, "spent_usd", spent, "cap_usd", w.limit, "grace", turnSpendToolGrace)
		return true
	}
	if open && seq == w.holdSeq && time.Since(w.holdSince) < turnSpendToolGrace {
		return true
	}
	slog.Info("turn over its spend cap; done waiting for the tool call", "project", project, "session", w.iKey,
		"kind", w.kind, "id", w.id, "returned", !open || seq != w.holdSeq, "waited", time.Since(w.holdSince).Round(time.Second))
	return false
}

// tellTurnToHandIn puts note into the turn running under iKey, the way a message sent during a
// turn joins it (injectIntoRunningTurn). state, when given, must still be the one under iKey:
// a reminder armed for a turn never reaches a later turn's agent. It returns false when the
// agent takes no mid-turn input or the turn is gone; the caller then keeps its hard stop only.
func (e *Engine) tellTurnToHandIn(state *interactiveState, iKey, note string) bool {
	if state != nil {
		e.interactiveMu.Lock()
		cur := e.interactiveStates[iKey]
		e.interactiveMu.Unlock()
		if cur != state {
			return false
		}
	}
	return e.canInjectInto(e.agent, iKey) && e.injectIntoRunningTurn(iKey, note, nil, nil, nil)
}

// fireTurnSpendCap stops the turn the cap was armed for, and only that turn, then tells its
// chat. The claim follows fireScheduledTurnTimeout: token check and claim are one step under
// state.mu, and the next turn on this state waits at its start until the stop is done.
func (e *Engine) fireTurnSpendCap(w *turnSpendWatch, spent float64) bool {
	state := w.state
	state.mu.Lock()
	if state.spendWatch != w.tok || state.scheduledCancel != nil {
		state.mu.Unlock()
		return false
	}
	done := make(chan struct{})
	state.scheduledCancel = done
	state.spendWatch = 0 // claimed: the cap fires once
	p, replyCtx := state.platform, state.replyCtx
	state.mu.Unlock()
	// A cron or timer run whose scheduler is waiting on this very turn (it ran directly, not
	// queued behind another) ends as a failed run (#2330): before, 12-04 a stopped timer was
	// logged "job completed" with no error, so nothing that watches the job could tell. A cron
	// failure is posted by the scheduler (notifyFailure) with this text; a timer failure is not,
	// so the timer still gets the notice here. Noted before the stop: once stopped, the run's
	// Execute*Job returns at once and takes it.
	direct := false
	if w.kind == turnSpendCron || w.kind == turnSpendTimer {
		scheduledTurnsMu.Lock()
		direct = w.id != "" && e.scheduledTurns[w.id] == w.iKey
		// Each Next cron invocation has its own deadline key (job ID + ":" +
		// nonce). Match both the job and the session, including concurrent runs.
		if !direct && e.next != nil && w.kind == turnSpendCron && w.id != "" {
			for runID, key := range e.scheduledTurns {
				if i := strings.LastIndexByte(runID, ':'); key == w.iKey && i > 0 && runID[:i] == w.id {
					direct = true
					break
				}
			}
		}
		scheduledTurnsMu.Unlock()
	}
	if direct {
		noteTurnSpendStop(e, w.iKey, fmt.Errorf("这一轮已花约 $%s，超过每轮上限 $%s，被停掉了", spendUSD(spent), spendUSD(w.limit)))
	}
	state.noteOutcome(outcomeStopped(outcomeReasonSpendCap))
	stopped := e.stopInteractiveStateWithQueue(w.iKey, state, true, false)
	state.mu.Lock()
	state.scheduledCancel = nil
	state.mu.Unlock()
	close(done)
	slog.Warn("turn over its spend cap; stopping it", "project", e.name, "session", w.iKey, "kind", w.kind,
		"id", w.id, "spent_usd", spent, "cap_usd", w.limit, "stopped", stopped)
	if !stopped {
		if direct {
			_ = takeTurnSpendStop(e, w.iKey)
		}
		return false
	}
	if direct && w.kind == turnSpendCron {
		return true
	}
	e.sendTurnSpendNotice(p, replyCtx, w, spent)
	return true
}

// turnSpendStops: interactive key -> the error of a scheduled run the spend cap stopped, until
// the Execute*Job call that started the run takes it (takeTurnSpendStop).
var (
	turnSpendStopsMu sync.Mutex
	turnSpendStops   = map[*Engine]map[string]error{}
)

func noteTurnSpendStop(e *Engine, iKey string, err error) {
	turnSpendStopsMu.Lock()
	defer turnSpendStopsMu.Unlock()
	if turnSpendStops[e] == nil {
		turnSpendStops[e] = map[string]error{}
	}
	turnSpendStops[e][iKey] = err
}

// takeTurnSpendStop returns, once, the error the spend cap left for the run under iKey; nil
// when the cap did not stop it.
func takeTurnSpendStop(e *Engine, iKey string) error {
	turnSpendStopsMu.Lock()
	defer turnSpendStopsMu.Unlock()
	err := turnSpendStops[e][iKey]
	delete(turnSpendStops[e], iKey)
	return err
}

// sendTurnSpendNotice posts the notice to the turn's chat. A chat that keeps bridge notices
// out gets nothing; the owner's private chat gets it instead (as sendCronFailureNotice).
func (e *Engine) sendTurnSpendNotice(p Platform, replyCtx any, w *turnSpendWatch, spent float64) {
	key := map[string]MsgKey{turnSpendCron: MsgTurnSpendCapCron, turnSpendTimer: MsgTurnSpendCapTimer,
		turnSpendWorkspace: MsgTurnSpendCapWorkspace}[w.kind]
	text := e.i18n.Tf(key, w.name, w.id, spendUSD(spent), spendUSD(w.limit))
	// A muted job's platform drops everything it sends (mutePlatform); this notice is about the
	// job failing, so it goes out like a cron failure notice does (#2330: 12-04 a muted timer
	// was stopped and its chat never heard of it).
	p = unmutedPlatform(p)
	if p == nil {
		slog.Error("turn spend cap: no chat to notify", "project", e.name, "session", w.iKey, "notice", text)
		return
	}
	if q, ok := p.(SystemNoticeQuieter); ok && q.QuietSystemNotices(replyCtx) {
		dmKey, err := e.OpenDMSession()
		if err == nil {
			err = e.SendToSession(dmKey, text)
		}
		if err != nil {
			slog.Error("turn spend cap: notice kept out of quiet chat and owner DM failed", "project", e.name, "session", w.iKey, "notice", text, "error", err)
		}
		return
	}
	e.send(p, replyCtx, text)
}

// spendUSD prints dollars with two decimals, or more when the amount is under a cent.
func spendUSD(v float64) string {
	if v < 0.01 {
		return fmt.Sprintf("%.4f", v)
	}
	return fmt.Sprintf("%.2f", v)
}
