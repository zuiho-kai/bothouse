package core

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// wakeOnCronFailure hands a failed cron job to the session it belongs to, so that role looks
// into the cause and fixes it instead of the failure only reaching the user as a ⚠️ notice
// (#2341). Only the first failure of a streak
// wakes it: a job that fails every few minutes would otherwise wake the session each time;
// after a success the next failure wakes it again. The wake rides the same one-shot timer path
// a finished background command uses (inject into a running turn, else start one).
// A wake that cannot be queued is said in the job's chat, never dropped silently, and the
// next failure of the same streak tries again (#3053: the first wake was lost to a full
// disk and the streak's later failures never woke anyone).
func wakeOnCronFailure(e *Engine, job *CronJob, runErr error, streak int) {
	if job == nil || runErr == nil || streak < 1 || job.SessionKey == "" {
		return
	}
	key := e.name + "\x00" + job.ID
	if streak == 1 {
		cronWakeMissed.Delete(key)
	} else if _, missed := cronWakeMissed.Load(key); !missed {
		return
	}
	_, alreadyMissed := cronWakeMissed.Load(key)
	missed := func(err error) {
		cronWakeMissed.Store(key, struct{}{})
		if !alreadyMissed && err != nil {
			_ = e.sendNoticeOrOwnerDM(job.SessionKey,
				fmt.Sprintf("⚠️ 定时任务「%s」失败后没能叫醒本频道的角色去查：%v（下次失败会再叫）", cronJobLabel(job), err))
		}
	}
	// #2877: a role without quota cannot look into anything; waking it only fails
	// again (12-12 grok: 402 → cronfail woke grok → 402). The chat's primary role
	// gets the failure instead, once per streak like the own wake.
	if why := cronQuotaOut(e, job.SessionKey); why != "" {
		switch wakeLeadOnCronFailure(e, job, runErr, why) {
		case cronLeadWoken, cronLeadNobody:
			cronWakeMissed.Delete(key)
		default:
			missed(nil)
		}
		return
	}
	if e.timerScheduler == nil {
		slog.Warn("cron: no timer scheduler to wake session on failure", "project", e.name, "job", job.ID)
		return
	}
	now := time.Now()
	wake := &TimerJob{
		// One wake per streak even if this runs twice for the same failure.
		ID:           fmt.Sprintf("cronfail-%s-%d", job.ID, job.LastRunOr(now).Unix()),
		Project:      e.name,
		SessionKey:   job.SessionKey,
		ScheduledAt:  now,
		Description:  "定时任务失败自查：" + cronJobLabel(job),
		Prompt:       cronFailureWakePrompt(job, runErr, streak),
		InjectIfBusy: true,
		Forward:      true,
		OwnerOnly:    job.OwnerOnly,
		CreatedAt:    now,
	}
	// addJobUnsaved: a full disk is a likely cause of the failure itself, so the
	// wake must not depend on writing timers/jobs.json (#3053).
	if err := e.timerScheduler.addJobUnsaved(wake); err != nil {
		slog.Error("cron: wake session on failure failed", "project", e.name, "job", job.ID, "error", err)
		missed(err)
		return
	}
	cronWakeMissed.Delete(key)
	slog.Info("cron: woke session to look into failed job", "project", e.name, "job", job.ID, "timer", wake.ID, "streak", streak)
}

// cronWakeMissed: project+job whose failure wake of the current streak was not
// queued; the streak's next failure wakes again instead of staying silent (#3053).
var cronWakeMissed sync.Map

type cronLeadWake int

const (
	cronLeadWoken cronLeadWake = iota
	cronLeadNobody
	cronLeadFailed
)

// wakeLeadOnCronFailure hands the failure of an exhausted role's job to the
// primary role of the job's chat (leadAutowake, the same turn the team watch
// uses). When that primary role is the exhausted role itself, nobody is woken:
// the ⚠️ notice notifyFailure already sent is all that is left.
func wakeLeadOnCronFailure(e *Engine, job *CronJob, runErr error, why string) cronLeadWake {
	plat, _, ok := strings.Cut(job.SessionKey, ":")
	if !ok {
		return cronLeadNobody
	}
	if p := e.platformForName(plat); p != nil && leadAutowakeHook == nil {
		if lead := currentLead(e, p); lead == nil || lead == e {
			slog.Info("cron: failed job's role has no quota and no other primary role to wake", "project", e.name, "job", job.ID, "why", why)
			return cronLeadNobody
		}
	}
	if !leadAutowake(e, job.SessionKey, "定时任务失败（"+e.name+" 没额度）："+cronJobLabel(job), cronFailureLeadPrompt(e.name, job, runErr, why), 0) {
		slog.Warn("cron: could not wake primary role for failed job", "project", e.name, "job", job.ID)
		return cronLeadFailed
	}
	slog.Info("cron: failed job's role has no quota; woke primary role instead", "project", e.name, "job", job.ID, "why", why)
	return cronLeadWoken
}

func cronFailureLeadPrompt(owner string, job *CronJob, runErr error, why string) string {
	return fmt.Sprintf("[定时失败转交] %s 的定时任务失败了，%s 现在没额度（%s），叫它也查不了，所以转给你。这条没贴给用户，用户已收到⚠️。\n"+
		"任务：%s「%s」\n报错：%s\n"+
		"你是主角色：判断要不要先关掉这条任务（`bothouse cron info %s`），或等它额度恢复；能换人做的换人。这轮连续失败只叫你这一次。处理完一两句说清；确实不用动就回 NO_REPLY。",
		owner, owner, why, job.ID, cronJobLabel(job), truncateStr(runErr.Error(), 600), job.ID)
}

// LastRunOr returns the job's last run time, or fallback when it never ran.
func (j *CronJob) LastRunOr(fallback time.Time) time.Time {
	if j.LastRun.IsZero() {
		return fallback
	}
	return j.LastRun
}

func cronJobLabel(job *CronJob) string {
	if job.Description != "" {
		return job.Description
	}
	if job.Exec != "" {
		return truncateStr(job.Exec, 30)
	}
	return truncateStr(job.Prompt, 30)
}

func cronFailureWakePrompt(job *CronJob, runErr error, streak int) string {
	what := "提示词：" + truncateStr(job.Prompt, 300)
	if job.Exec != "" {
		what = "命令：" + truncateStr(job.Exec, 300)
		if job.WorkDir != "" {
			what += "（目录 " + job.WorkDir + "）"
		}
	}
	errText := runErr.Error()
	hint := ""
	if strings.Contains(strings.ToLower(errText), "no space left on device") {
		hint = "报错里有 no space left on device：盘满了，先查盘 `df -h /System/Volumes/Data`，腾出空间再查别的。\n"
	}
	when := "这是这轮连续失败的第一次；它接着失败不会再叫你，成功一次后再失败才会再叫。"
	if streak > 1 {
		when = fmt.Sprintf("这轮已连续失败 %d 次，前面的叫醒没送到，这次补叫；之后再失败不会再叫你，成功一次后再失败才会再叫。", streak)
	}
	return fmt.Sprintf("定时任务失败了，用户刚收到⚠️。这件事归你：查根因，自己修；修不了或改动大就交工作区。\n"+
		"任务 id：%s，名字「%s」，%s\n报错原文（exec 任务含退出码和输出最后几行）：%s\n%s"+
		"%s\n"+
		"看配置 `bothouse cron info %s`，桥日志 ~/.bothouse/logs/bothouse.log（搜 %s）。修完在本频道说一句原因和改了什么。",
		job.ID, cronJobLabel(job), what, truncateStr(errText, 600), hint, when, job.ID, job.ID)
}
