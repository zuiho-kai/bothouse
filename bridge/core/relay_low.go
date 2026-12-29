package core

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Relay balance refusals (#3052). A prepaid relay (new-api) refuses a request whose
// pre-deduction the account cannot cover: 403 「预扣费额度失败, 用户剩余额度: ＄0.14, 需要预扣费额度:
// ＄0.37」 (code insufficient_user_quota). 12-14 17:04 the bridge read 「剩余额度」 as a spent model
// quota: the turn ended as quota_exhausted (permanent), the watch was stopped and the work handed
// on, and the CC Switch breaker that tripped behind it (503 「所有供应商已熔断」) became five-minute
// cooldowns that the team block called 「额度冷却到 17:54」. The relay is topped up or switched within
// minutes (12-14: about three), so this is a wait, not a spent quota: the role holds its work, a
// small request asks the upstream every minute, and the first answer ends the wait and re-sends
// what was held. Only a refusal lasting relayReportAfter is told to the chat, once.

// relayBalanceErrorRE: the relay's own words for a pre-deduction it cannot cover. Not 「余额不足」
// alone: a provider's own account (DeepSeek 402 Insufficient Balance) is a different case.
var relayBalanceErrorRE = regexp.MustCompile(`(?i)预扣费|insufficient_user_quota|用户剩余额度`)

func isRelayBalanceError(msg string) bool { return relayBalanceErrorRE.MatchString(msg) }

// UpstreamPinger is optional for agents that can send their upstream one small request
// outside a conversation (codex: POST <base>/v1/responses).
type UpstreamPinger interface {
	// PingUpstream sends {"input":"hi"} with model and max_output_tokens maxOutput; it returns
	// the HTTP status and the start of the body.
	PingUpstream(ctx context.Context, model string, maxOutput int) (status int, body string, err error)
}

var (
	// relayProbeInterval: the wait between probes. Source: 12-14 the relay came back about three
	// minutes after the 403 (主角色转述 17:5x); one minute finds it within that window.
	relayProbeInterval = time.Minute
	// relayReportAfter: probes failing this long are told to the chat, once. Source: #3052 task
	// file, 「探活连续失败超过 30 分钟才在聊天频道报一次」.
	relayReportAfter = 30 * time.Minute
	// relayProbeMaxOutput: the probe asks for this many output tokens so the relay pre-deducts an
	// amount of the order a real turn needs ($0.18–$1.04 on 12-14). With 16 the probe passed on a
	// $0.003 balance while every real turn was still refused (17:54).
	relayProbeMaxOutput = 32000
	// relayFlapWindow: a refusal this soon after a probe said "back" continues the same streak,
	// so a recovery that did not hold does not restart the 30 minutes.
	relayFlapWindow = 10 * time.Minute
)

const relayLowWhy = "上游渠道余额不足"

// relayHoldSlack keeps the hold over the probe's own request (its timeout), so new turns do not
// slip into the refusal between two probes.
const relayHoldSlack = 30 * time.Second

// relayLowState is one engine's refusal streak. Kept outside Engine (engine_shape_test.go).
type relayLowState struct {
	mu        sync.Mutex
	wg        sync.WaitGroup
	stopped   bool
	since     time.Time // first refusal of the streak; zero = not low
	lastSince time.Time // since of the streak that ended at clearedAt
	clearedAt time.Time
	chat      string // the chat the streak is told in
	lastErr   string
	reported  bool
	running   bool // a probe loop runs
}

var (
	relayLowsMu sync.Mutex
	relayLows   = map[*Engine]*relayLowState{}
)

func relayLowOf(e *Engine) *relayLowState {
	relayLowsMu.Lock()
	defer relayLowsMu.Unlock()
	if e.ctx.Err() != nil {
		return nil
	}
	st := relayLows[e]
	if st == nil {
		st = &relayLowState{}
		relayLows[e] = st
	}
	return st
}

func relayLowLookup(e *Engine) *relayLowState {
	relayLowsMu.Lock()
	defer relayLowsMu.Unlock()
	return relayLows[e]
}

// relayLowActive: e's upstream refused for its balance and has not answered since.
func relayLowActive(e *Engine) bool {
	st := relayLowLookup(e)
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return !st.since.IsZero()
}

// relayLowSince: the start of e's refusal streak, zero when none. Notices about the streak key on
// it: the hold is renewed one interval at a time, so its end is not a stable "same cooldown".
func relayLowSince(e *Engine) time.Time {
	st := relayLowLookup(e)
	if st == nil {
		return time.Time{}
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.since
}

// noteRelayLow records a balance refusal of a turn on sessionKey: e holds new turns for one probe
// interval at a time, and a probe loop runs until the upstream answers.
func noteRelayLow(e *Engine, sessionKey, errText string) {
	probeEvery, reportAfter, maxOut, flapWindow := relayProbeInterval, relayReportAfter, relayProbeMaxOutput, relayFlapWindow
	now := time.Now()
	st := relayLowOf(e)
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.since.IsZero() {
		st.since, st.reported = now, false
		if !st.clearedAt.IsZero() && now.Sub(st.clearedAt) < flapWindow {
			st.since = st.lastSince
		}
		st.chat = ""
	}
	if st.chat == "" && sessionKey != "" {
		chat := teamChatKey(sessionKey)
		if parent, ok := e.workspaceParent(chat); ok {
			chat = parent
		}
		st.chat = chat
	}
	st.lastErr = errText
	_, canPing := e.agent.(UpstreamPinger)
	start := canPing && !st.stopped && !st.running && e.ctx.Err() == nil
	if start {
		st.running = true
		st.wg.Add(1)
	}
	since := st.since
	st.mu.Unlock()
	e.capMu.Lock()
	if until := now.Add(probeEvery + relayHoldSlack); e.capUntil.Before(until) {
		e.capUntil = until
	}
	e.capWhy = relayLowWhy
	e.capMu.Unlock()
	slog.Warn("relay balance: upstream refused for its balance, probing until it answers", "project", e.name, "session_key", sessionKey, "since", since, "probe", canPing)
	if start {
		go relayProbeLoop(e, st, probeEvery, reportAfter, maxOut)
	}
}

// stopRelayProbe waits for any active upstream balance probe loop on e to exit. Call after e.cancel().
func stopRelayProbe(e *Engine) {
	relayLowsMu.Lock()
	st := relayLows[e]
	delete(relayLows, e)
	relayLowsMu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.stopped = true
	st.mu.Unlock()
	st.wg.Wait()
}

// relayLowClear ends the streak (the upstream answered). It does not release held messages;
// capacityRecover does, and calls this.
func relayLowClear(e *Engine, reason string) bool {
	st := relayLowLookup(e)
	if st == nil {
		return false
	}
	st.mu.Lock()
	was := !st.since.IsZero()
	if was {
		st.lastSince, st.clearedAt = st.since, time.Now()
		st.since = time.Time{}
	}
	st.mu.Unlock()
	if was {
		slog.Info("relay balance: upstream answers again", "project", e.name, "reason", reason)
	}
	return was
}

// relayProbeLoop asks the upstream every relayProbeInterval until it answers, then lifts the
// cooldown and re-sends what was held (capacityRecover). Each failed probe holds new turns for one
// more interval; a streak older than relayReportAfter is told to its chat once.
func relayProbeLoop(e *Engine, st *relayLowState, probeEvery, reportAfter time.Duration, maxOut int) {
	defer st.wg.Done()
	defer func() {
		st.mu.Lock()
		st.running = false
		st.mu.Unlock()
	}()
	pinger := e.agent.(UpstreamPinger)
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(probeEvery):
		}
		if !relayLowActive(e) {
			return
		}
		if ProcessRetiring() {
			continue
		}
		model := modelOf(e.agent)
		if model == "默认模型" {
			model = ""
		}
		ctx, cancel := context.WithTimeout(e.ctx, relayHoldSlack)
		status, body, err := pinger.PingUpstream(ctx, model, maxOut)
		cancel()
		if relayProbeAnswered(status, body, err) {
			slog.Info("relay balance: probe answered", "project", e.name, "status", status)
			e.capacityRecover("relay balance probe answered")
			return
		}
		now := time.Now()
		e.capMu.Lock()
		if until := now.Add(probeEvery + relayHoldSlack); e.capUntil.Before(until) {
			e.capUntil = until
		}
		e.capWhy = relayLowWhy
		e.capMu.Unlock()
		st.mu.Lock()
		if err == nil && isRelayBalanceError(body) {
			st.lastErr = body
		}
		report := !st.reported && !st.since.IsZero() && now.Sub(st.since) >= reportAfter && st.chat != ""
		if report {
			st.reported = true
		}
		chat, since, last := st.chat, st.since, st.lastErr
		st.mu.Unlock()
		slog.Warn("relay balance: probe still refused", "project", e.name, "status", status, "since", since, "error", err)
		if report {
			text := relayLowReportText(e.DisplayName(), now.Sub(since), last)
			if err := e.sendNoticeOrOwnerDM(chat, text); err != nil {
				slog.Warn("relay balance: report failed", "project", e.name, "chat", chat, "error", err)
			}
		}
	}
}

// relayProbeAnswered: a 2xx is an answer. A refusal for the balance, a 5xx (CC Switch's breaker
// answers 503 while it is open), 429 and a failed connection are not. Any other 4xx says nothing
// about the balance; it counts as an answer so a real turn decides instead of a wait that never ends.
func relayProbeAnswered(status int, body string, err error) bool {
	if err != nil || status == 0 {
		return false
	}
	if status < 300 {
		return true
	}
	if isRelayBalanceError(body) || status >= 500 || status == 429 {
		return false
	}
	return true
}

func relayLowReportText(name string, d time.Duration, lastErr string) string {
	detail := ""
	if m := regexp.MustCompile(`用户剩余额度[:：]\s*\S+`).FindString(lastErr); m != "" {
		detail = "（" + strings.TrimRight(m, ",，") + "）"
	}
	return fmt.Sprintf("⚠️ %s 的上游渠道余额不足%s，自动重试了 %d 分钟还没恢复；要充值或换线路。桥会继续自动重试，恢复后自动接着做。",
		name, detail, int(d/time.Minute))
}
