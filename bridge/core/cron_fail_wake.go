package core

import (
	"fmt"
	"log/slog"
	"time"
)

// wakeOnCronFailure hands a failed cron job to the session it belongs to, so that role looks
// into the cause and fixes it instead of the failure only reaching the user as a ⚠️ notice
// (#2341). Only the first failure of a streak
// wakes it: a job that fails every few minutes would otherwise wake the session each time;
// after a success the next failure wakes it again. The wake rides the same one-shot timer path
// a finished background command uses (inject into a running turn, else start one).
// A wake that cannot be queued is said in the job's chat, never dropped silently.
func wakeOnCronFailure(e *Engine, job *CronJob, runErr error, streak int) {
	if job == nil || runErr == nil || streak != 1 || job.SessionKey == "" {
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
		Prompt:       cronFailureWakePrompt(job, runErr),
		InjectIfBusy: true,
		Forward:      true,
		OwnerOnly:    job.OwnerOnly,
		CreatedAt:    now,
	}
	if err := e.timerScheduler.addJob(wake, true); err != nil {
		slog.Error("cron: wake session on failure failed", "project", e.name, "job", job.ID, "error", err)
		_ = e.sendNoticeOrOwnerDM(job.SessionKey,
			fmt.Sprintf("⚠️ 定时任务「%s」失败后没能叫醒本频道的角色去查：%v", cronJobLabel(job), err))
		return
	}
	slog.Info("cron: woke session to look into failed job", "project", e.name, "job", job.ID, "timer", wake.ID)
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

func cronFailureWakePrompt(job *CronJob, runErr error) string {
	what := "提示词：" + truncateStr(job.Prompt, 300)
	if job.Exec != "" {
		what = "命令：" + truncateStr(job.Exec, 300)
		if job.WorkDir != "" {
			what += "（目录 " + job.WorkDir + "）"
		}
	}
	return fmt.Sprintf("定时任务失败了，用户刚收到⚠️。这件事归你：查根因，自己修；修不了或改动大就交工作区。\n"+
		"任务：%s「%s」，%s\n报错：%s\n"+
		"这是这轮连续失败的第一次；它接着失败不会再叫你，成功一次后再失败才会再叫。\n"+
		"看配置 `bothouse cron info %s`，桥日志 ~/.bothouse/logs/bothouse.log（搜 %s）。修完在本频道说一句原因和改了什么。",
		job.ID, cronJobLabel(job), what, truncateStr(runErr.Error(), 600), job.ID, job.ID)
}
