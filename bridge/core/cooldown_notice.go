package core

import (
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Cooldown skip notices (maomao fork, #2644). A cron run skipped, or a timer
// delayed, because the project's provider is cooling down used to be one INFO
// log line. 12-09 the account ran out at 21:48 with reset 12-11 14:00; the 22:00
// and 23:00 runs (the 23:00 one places the paper-trade orders) were skipped
// silently and nobody saw it until a bot checked the log by hand at 23:44
// (user 2026-12-10 「为什么崩盘了没发现」). Now the job's chat gets one line per
// job per cooldown: which job, and until when.

// cooldownNoticeSame: two cooling-until times closer than this are the same
// cooldown (capacityWait is read a few ms apart; a cooldown that is extended or
// a new one after the old one ended moves the end further than this).
const cooldownNoticeSame = 5 * time.Minute

var (
	cooldownNoticeMu sync.Mutex
	// project + "\x00" + job ID → the cooling-until the last notice named.
	// In memory only: after a restart the next skip is posted once again.
	cooldownNoticed = map[string]time.Time{}
)

// firstCooldownNotice reports whether no notice was posted yet for this job in
// the cooldown ending at until, and records it.
func firstCooldownNotice(project, jobID string, until time.Time) bool {
	key := project + "\x00" + jobID
	cooldownNoticeMu.Lock()
	defer cooldownNoticeMu.Unlock()
	if prev, ok := cooldownNoticed[key]; ok {
		d := until.Sub(prev)
		if d < 0 {
			d = -d
		}
		if d < cooldownNoticeSame {
			return false
		}
	}
	cooldownNoticed[key] = until
	return true
}

// cooldownSkipText is the notice: cron jobs are skipped (the run is lost),
// timers wait and run when the cooldown ends.
func cooldownSkipText(cron bool, name string, until time.Time) string {
	at := until.Local().Format("01-02 15:04")
	if cron {
		return fmt.Sprintf("⏸ 模型额度用完，定时「%s」这次没跑；冷却到 %s，这之前它每次到点都会跳过，不会补跑。", name, at)
	}
	return fmt.Sprintf("⏸ 模型额度用完，定时提醒「%s」推迟到 %s 冷却结束后再跑。", name, at)
}

// relaySkipText: the skip notice while the relay refuses for its balance (#3052).
func relaySkipText(cron bool, name string) string {
	if cron {
		return fmt.Sprintf("⏸ %s，正在自动重试；定时「%s」这次没跑，不补跑，恢复后照常。", relayLowWhy, name)
	}
	return fmt.Sprintf("⏸ %s，正在自动重试；定时提醒「%s」恢复后再跑。", relayLowWhy, name)
}

func cooldownJobName(desc, prompt string) string {
	if desc != "" {
		return desc
	}
	return truncateStr(prompt, 30)
}

// notifyCooldownSkip posts the cooldown notice for a job to its chat, once per
// job per cooldown. It never blocks the scheduler. A package function, not an
// Engine method: engine_shape_test.go caps the Engine method count.
func notifyCooldownSkip(e *Engine, cron bool, jobID, sessionKey, name string, wait time.Duration) {
	if e == nil || sessionKey == "" || wait <= 0 {
		return
	}
	until := time.Now().Add(wait)
	var text string
	if since := relayLowSince(e); !since.IsZero() {
		// #3052: one notice per refusal streak; the hold's end moves every minute.
		if !firstCooldownNotice(e.name, jobID+"\x00relay", since) {
			return
		}
		text = relaySkipText(cron, name)
	} else {
		if !firstCooldownNotice(e.name, jobID, until) {
			return
		}
		text = cooldownSkipText(cron, name, until)
	}
	go func() {
		if err := e.sendNoticeOrOwnerDM(sessionKey, text); err != nil {
			slog.Warn("cooldown: could not post skip notice", "project", e.name, "job", jobID, "session", sessionKey, "error", err)
			return
		}
		slog.Info("cooldown: skip notice posted", "project", e.name, "job", jobID, "session", sessionKey, "until", until.Format(time.RFC3339))
	}()
}
