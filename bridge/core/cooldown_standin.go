package core

import (
	"fmt"
	"log/slog"
	"regexp"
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

// standInRoleDir is the roles/<project> segment of a prompt. Only that segment is
// rewritten, so ~/, $HOME/, /Users/<user>/ and Windows C:\Users\<user>\ forms all
// keep their prefix and just point at the stand-in's role directory; a bare
// relative roles/<project> is rewritten too.
var standInRoleDir = regexp.MustCompile(`(^|[^A-Za-z0-9._-])roles([/\\])([A-Za-z0-9._-]+)`)

// standInPrompt points a job's baked-in role directory at the stand-in: it must
// read its own diary and say with its own say, not the cooling owner's. Other
// roles' paths (a deliberate cross-role read) are left alone.
func standInPrompt(prompt, owner, standIn string) string {
	if owner == "" || standIn == "" || owner == standIn {
		return prompt
	}
	return standInRoleDir.ReplaceAllStringFunc(prompt, func(m string) string {
		parts := standInRoleDir.FindStringSubmatch(m)
		if parts[3] != owner {
			return m
		}
		return parts[1] + "roles" + parts[2] + standIn
	})
}

func cooldownStandInText(cron bool, owner, standIn, name string, until time.Time) string {
	kind := "定时"
	if !cron {
		kind = "定时提醒"
	}
	return fmt.Sprintf("🔁 %s 的模型额度用完（冷却到 %s），%s「%s」由 %s 代跑；冷却结束后自动回到 %s。",
		owner, until.Local().Format("01-02 15:04"), kind, name, standIn, owner)
}

// relayStandInText: the stand-in notice while the owner's relay refuses for its balance (#3052).
func relayStandInText(cron bool, owner, standIn, name string) string {
	kind := "定时"
	if !cron {
		kind = "定时提醒"
	}
	return fmt.Sprintf("🔁 %s 的%s，正在自动重试；%s「%s」这次由 %s 代跑，恢复后自动回到 %s。", owner, relayLowWhy, kind, name, standIn, owner)
}

// notifyCooldownStandIn tells the job's chat who runs it, once per job, stand-in
// and cooldown. Posted by the owner (no model call). Never blocks the scheduler.
func notifyCooldownStandIn(e, standIn *Engine, cron bool, jobID, sessionKey, name string, wait time.Duration) {
	if e == nil || standIn == nil || sessionKey == "" || wait <= 0 {
		return
	}
	until := time.Now().Add(wait)
	var text string
	if since := relayLowSince(e); !since.IsZero() {
		// #3052: the hold is renewed a minute at a time; one notice per refusal streak.
		if !firstCooldownNotice(e.name, jobID+"\x00standin:"+standIn.name+"\x00relay", since) {
			return
		}
		text = relayStandInText(cron, e.DisplayName(), standIn.DisplayName(), name)
	} else {
		if !firstCooldownNotice(e.name, jobID+"\x00standin:"+standIn.name, until) {
			return
		}
		text = cooldownStandInText(cron, e.DisplayName(), standIn.DisplayName(), name, until)
	}
	go func() {
		if err := e.sendNoticeOrOwnerDM(sessionKey, text); err != nil {
			slog.Warn("cooldown: could not post stand-in notice", "project", e.name, "job", jobID, "stand_in", standIn.name, "error", err)
		}
	}()
}
