package core

import (
	"fmt"
	"log/slog"
	"time"
)

// Cooldown stand-in (maomao fork, #2650). While a project's provider cools down,
// its model cron runs and timers used to be skipped or delayed (#2644 only added a
// notice). 12-09 橘 ran out at 21:48 until 12-11 14:00 and every trading job
// stopped; user 2026-12-10 「为什么没替换」. Now a due model job runs once on a
// teammate bound to the same chat whose quota is available (its own account),
// the chat is told who runs it, and the job itself is not edited: the next run
// after the cooldown is the owner's again. With no free teammate the old
// skip/delay + notice stays.

// cooldownStandIn returns the teammate that runs e's scheduled job in sessionKey's
// chat during e's cooldown, or nil. Same choice as the chat-work takeover
// (quotaCandidate): bound to this chat, not paused, not busy here, quota
// available, platform ready.
func cooldownStandIn(e *Engine, sessionKey string) *Engine {
	if e == nil || sessionKey == "" {
		return nil
	}
	return e.quotaCandidate(sessionKey, nil)
}

func cooldownStandInText(cron bool, owner, standIn, name string, until time.Time) string {
	kind := "定时"
	if !cron {
		kind = "定时提醒"
	}
	return fmt.Sprintf("🔁 %s 的模型额度用完（冷却到 %s），%s「%s」由 %s 代跑；冷却结束后自动回到 %s。",
		owner, until.Local().Format("01-02 15:04"), kind, name, standIn, owner)
}

// notifyCooldownStandIn tells the job's chat who runs it, once per job, stand-in
// and cooldown. Posted by the owner (no model call). Never blocks the scheduler.
func notifyCooldownStandIn(e, standIn *Engine, cron bool, jobID, sessionKey, name string, wait time.Duration) {
	if e == nil || standIn == nil || sessionKey == "" || wait <= 0 {
		return
	}
	until := time.Now().Add(wait)
	if !firstCooldownNotice(e.name, jobID+"\x00standin:"+standIn.name, until) {
		return
	}
	text := cooldownStandInText(cron, e.DisplayName(), standIn.DisplayName(), name, until)
	go func() {
		if err := e.sendNoticeOrOwnerDM(sessionKey, text); err != nil {
			slog.Warn("cooldown: could not post stand-in notice", "project", e.name, "job", jobID, "stand_in", standIn.name, "error", err)
		}
	}()
}
