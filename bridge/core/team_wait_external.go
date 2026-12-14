package core

import (
	"errors"
	"log/slog"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// Waiting on something outside (user 11-09「没卡导致不断重复跑，符合预期么」, then「修」to: 外部卡住时检查放行、
// 贴回频道、标「等外部」，进度检查和兜底提醒不再叫醒，只按约好时间回来看). agentm #26: eight GPUs were all
// taken; the workspace said so in its [report], the intent check bounced it as 「没测用户点名的东西」, and the
// bounces, the 30-minute guard timer and the 10-minute watch kept waking it — one turn ran 16 minutes on 390k
// input tokens, to say the same thing again.
//
// A [report] with a line 「等外部：<卡在什么>」 (optionally 「再看：2h」) is a report that the task is blocked
// outside. It skips the intent check (it cannot test what it cannot get), is held for the lead and posted like
// any report, and then, instead of 「已交回待验收」, the board item is paused as 「等外部：…」 with wait_until
// (board.py wait): the workspace is freed, the guard timer is dropped, and nothing watches it. When
// wait_until comes, the watch loop hands it to a free workspace again (th again), which first checks
// whether the condition is met.

const (
	// waitExternalRetryGap: a failed resume (no free workspace script, bridge busy) is tried again after this.
	waitExternalRetryGap = 10 * time.Minute
	// waitExternalQuickGap, waitExternalQuickTries: the first failures of one wait are tried again this
	// soon (#2486: 12-07 18:19 #2502, woken by the restart it waited for, failed once and slept on).
	waitExternalQuickGap   = time.Minute
	waitExternalQuickTries = 3
	// thExitConfig: th's exit code for a failure retrying cannot fix (contrib/lead/th EXIT_CONFIG).
	thExitConfig = 3
)

// waitExternalConfigWhy: what is misconfigured, for the board. A failed th ends its output with
// 「th: <why>」 (contrib/lead/th); earlier lines of that form are notes.
func waitExternalConfigWhy(out string) string {
	why := "配置错，再试也一样"
	for _, l := range strings.Split(out, "\n") {
		if w, ok := strings.CutPrefix(strings.TrimSpace(l), "th: "); ok {
			why = shortLabel(w, 150)
		}
	}
	return why
}

// waitingExternal: the board item is paused waiting on something outside (board.py wait).
func (it teamTaskBoardItem) waitingExternal() bool {
	return it.Paused != "" && it.waitsOn(teamWaitExternal)
}

var waitsBridgeRestart = regexp.MustCompile(`(?:桥|bothouse|safe-restart|bh-deploy)[^，,；;。]{0,12}重启|重启[^，,；;。]{0,4}桥`)

// restartCame: the item waits on the bridge restarting, and this process started after the item was
// last handed out (#2486: 12-07 #2475 wrote 「等桥重启」 twelve seconds after that restart and would
// have slept an hour). Carrying on binds it anew, so one restart wakes it once.
func (it teamTaskBoardItem) restartCame(started time.Time) bool {
	bound, err := time.Parse(time.RFC3339Nano, it.Bound)
	return err == nil && started.After(bound) && waitsBridgeRestart.MatchString(it.PauseWhy)
}

// parkWaitingExternal runs board.py wait for item hid: pause as 「等外部：why」, wait_until now+after,
// free the workspace. Off the turn's goroutine: freeing the workspace resets this very session.
// prs are the pull requests the report links: board.py records them, and they are watched while the
// item waits (team_pr_events.go).
func (e *Engine) parkWaitingExternal(chat string, hid int, why string, after time.Duration, prs []string) {
	mins := strconv.Itoa(int(after / time.Minute))
	go func() {
		out, err := e.runLeadScript(chat, "board", append([]string{"wait", strconv.Itoa(hid), why, mins}, prs...)...)
		if err != nil {
			slog.Warn("team workspace: park as waiting on external failed", "board_item", hid, "error", err, "output", strings.TrimSpace(string(out)))
			return
		}
		slog.Info("team workspace: task waits on something outside; workspace freed, retry scheduled", "board_item", hid, "after", after, "why", truncateStr(why, 80))
	}()
}

var waitExternalTried = struct {
	sync.Mutex
	at    map[string]time.Time
	fails map[string]int
}{at: map[string]time.Time{}, fails: map[string]int{}}

// waitExternalKey: one pause is one series of tries: an item parked again inside the gap of its last
// hand-back and woken by its pull request (team_pr_events.go) is not held back by that older try.
func waitExternalKey(e *Engine, it teamTaskBoardItem) string {
	return e.team.dir + "#" + strconv.Itoa(it.ID) + "#" + it.PausedAt
}

// waitExternalFailed lets a failed hand-back of it be tried again soon.
func waitExternalFailed(e *Engine, it teamTaskBoardItem, now time.Time) {
	if e.team == nil {
		return
	}
	key := waitExternalKey(e, it)
	waitExternalTried.Lock()
	defer waitExternalTried.Unlock()
	if waitExternalTried.fails[key]++; waitExternalTried.fails[key] <= waitExternalQuickTries {
		waitExternalTried.at[key] = now.Add(waitExternalQuickGap - waitExternalRetryGap)
	}
}

// chatConnecting: e's platform of chat has not connected yet (a bridge that just started), so no
// workspace can be claimed.
func chatConnecting(e *Engine, chat string) bool {
	plat, _, _ := strings.Cut(chat, ":")
	e.platformLifecycleMu.Lock()
	defer e.platformLifecycleMu.Unlock()
	for _, p := range e.platforms {
		if _, async := p.(AsyncRecoverablePlatform); async && strings.EqualFold(p.Name(), plat) && !e.platformReady[p] {
			return true
		}
	}
	return false
}

// retryWaitingExternal hands every 「等外部」 item whose wait_until has come back to a free workspace
// (th again, the same path an answered [ask] takes). One lead engine per board directory does it.
func (w *handoffWatch) retryWaitingExternal(now time.Time) {
	if w.engines == nil {
		return
	}
	seen := map[string]bool{}
	engines := w.engines()
	for _, e := range engines {
		if e == nil || e.team == nil || e.team.dir == "" || !e.isTeamLead() || seen[e.team.dir] {
			continue
		}
		seen[e.team.dir] = true
		items := readTeamTaskBoard(e.team.dir)
		blocked := followBlocked(items)
		for _, it := range items {
			if blocked[it.ID] {
				continue
			}
			if !it.waitingExternal() || it.WS != "" || it.Chat == "" || (!it.restartCame(StartTime) && (it.WaitUntil <= 0 || now.Unix() < it.WaitUntil)) {
				continue
			}
			// The workspace is claimed by the project that dispatched the item; the lead reports it.
			if chatConnecting(e, it.Chat) || slices.ContainsFunc(engines, func(x *Engine) bool {
				return x != nil && x.name == it.Dispatcher && chatConnecting(x, it.Chat)
			}) {
				continue
			}
			// #1786: the project is cooling down after quota exhaustion — every workspace claim would fail the
			// same way, and the hand-back used to create a new workspace each time (11-18: 工作区12–37, one per
			// ten minutes). Skip this round; the item stays due and is tried once the cooldown is over.
			if until := e.quotaCoolingFor(e.admissionQuotaScope(e.agent, it.Chat)); !until.IsZero() {
				coolingSkipLog(e.team.dir, it.ID, until)
				continue
			}
			key := waitExternalKey(e, it)
			waitExternalTried.Lock()
			last := waitExternalTried.at[key]
			if now.Sub(last) < waitExternalRetryGap {
				waitExternalTried.Unlock()
				continue
			}
			waitExternalTried.at[key] = now
			waitExternalTried.Unlock()
			resumeWaitingExternalFn(e, it)
		}
	}
}

var waitExternalCoolLogged = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// coolingSkipLog logs a skipped retry once per cooldown, not every watch tick.
func coolingSkipLog(dir string, id int, until time.Time) {
	key := dir + "#" + strconv.Itoa(id)
	waitExternalCoolLogged.Lock()
	defer waitExternalCoolLogged.Unlock()
	if waitExternalCoolLogged.at[key].Equal(until) {
		return
	}
	waitExternalCoolLogged.at[key] = until
	slog.Info("team workspace: project cooling, retry of a task waiting on external skipped", "board_item", id, "until", until)
}

// resumeWaitingExternalFn is swapped in tests.
var resumeWaitingExternalFn = (*Engine).resumeWaitingExternal

func (e *Engine) resumeWaitingExternal(it teamTaskBoardItem) {
	why := strings.TrimPrefix(it.PauseWhy, team.WaitExternalWhy)
	note := "到点重试：上次卡在「" + why + "」。先查这个条件满足没有：满足就接着做没做完的；还不满足，不要重做已做的，" +
		"照旧交 [report]，写一行「等外部：卡在什么」和一行" + team.WaitAgainHint + "。"
	if len(it.PRNews) > 0 {
		note = prNewsNote(it.PRNews)
	}
	if len(it.WaitNews) > 0 {
		note = "等的活有结果了，没等到约好的时间就交回了：" + strings.Join(it.WaitNews, "；") + "。先看那件交回了什么（任务板、它的合并请求），" +
			"接着做没做完的；还要等别的，照旧交 [report]，写一行「等外部：卡在什么」（等另一件活就写它的 #编号）。"
		if len(it.PRNews) > 0 {
			note += "\n" + prNewsNote(it.PRNews)
		}
	}
	out, err := e.runLeadScript(it.Chat, "th", "again", strconv.Itoa(it.ID), note)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == thExitConfig {
			// #1972: a config failure (the recorded model is not in the list, or will not switch) fails the
			// same way every ten minutes (11-24: 210 failed retries, all 「模型 保持现状 没切成」). Stop the
			// retries once; the item stays paused and the chat hears ② once (team_chat_state.go).
			why := waitExternalConfigWhy(string(out))
			if sout, serr := e.runLeadScript(it.Chat, "board", "wait-stop", strconv.Itoa(it.ID), why); serr != nil {
				slog.Warn("team workspace: stopping retries of a misconfigured task failed", "board_item", it.ID, "error", serr, "output", strings.TrimSpace(string(sout)))
			}
			slog.Warn("team workspace: retry of a task waiting on external stopped: config error", "board_item", it.ID, "why", why)
			return
		}
		waitExternalFailed(e, it, time.Now())
		slog.Warn("team workspace: retry of a task waiting on external failed", "board_item", it.ID, "error", err, "output", strings.TrimSpace(string(out)))
		return
	}
	slog.Info("team workspace: waiting-on-external task handed to a workspace again", "board_item", it.ID, "chat", it.Chat)
}
