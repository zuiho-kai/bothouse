package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// A pin selects an isolated CLI for a single job. The owning engine still
// supplies the project, permissions, role environment, platform and recipient.
// No other project's agent, provider or private conversation is borrowed.
type cronPin struct {
	JobID    string `json:"job_id"`
	Executor string `json:"executor"`
	Target   string `json:"target"`
	Dir      string `json:"dir"`
	Mute     bool   `json:"mute"`
}

func parseCronExecutor(value string) (string, string, error) {
	name, model, _ := strings.Cut(value, ":")
	if name == "" || model == "" || strings.ContainsAny(value, " \t\r\n\x00") {
		return "", "", fmt.Errorf("executor must be CLI:model or default")
	}
	return name, model, nil
}

func newCronExecutor(e *Engine, job *CronJob, owner Agent, key string) (Agent, error) {
	name, model, err := parseCronExecutor(job.Executor)
	if err != nil {
		return nil, err
	}
	factory, ok := owner.(nextWorkers)
	if !ok {
		return nil, fmt.Errorf("cron: %s has no isolated CLI support", owner.Name())
	}
	if snapshot, ok := owner.(WorkspaceAgentOptionSnapshotter); ok && name != owner.Name() {
		if _, denied := snapshot.WorkspaceAgentOptions()["disallowed_tools"]; denied {
			return nil, fmt.Errorf("cron: cannot transfer denied tools to %s", name)
		}
	}
	// The worker uses its own CLI permissions. Never grant a write-capable
	// worker to a channel or job which would have asked first.
	readOnly := false
	for _, mode := range []string{channelAccessMode(e, owner, key), job.Mode} {
		if mode != "" && AccessLevelOfMode(mode) != AccessFull && AccessLevelOfMode(mode) != AccessEdit {
			readOnly = true
		}
	}
	agent, err := factory.NewNextWorker(name, roleWorkDir(owner), readOnly)
	if err != nil {
		return nil, fmt.Errorf("cron executor: %w", err)
	}
	// Both adapters prefer the active provider's model over SetModel.
	// Update the private worker's copy, never the owning role's provider.
	if ps, ok := agent.(ProviderSwitcher); ok {
		if active := ps.GetActiveProvider(); active != nil && active.Model != "" {
			if providers, found := SetProviderModel(ps.ListProviders(), active.Name, model); found {
				ps.SetProviders(providers)
			}
		}
	}
	switcher, ok := agent.(ModelSwitcher)
	if ok {
		switcher.SetModel(model)
	}
	if !ok || switcher.GetModel() != model {
		_ = agent.Stop()
		return nil, fmt.Errorf("cron: %s cannot select model %q", name, model)
	}
	return agent, nil
}

var errCronPinObsolete = errors.New("original schedule unavailable or changed")

// Recheck the schedule after a restart. A removed, reassigned or retargeted
// job must never be replayed via the role's ordinary conversation.
func resumePinnedCron(e *Engine, en TurnJournalEntry) error {
	pin := en.CronPin
	if e.cronScheduler == nil {
		return fmt.Errorf("cron scheduler unavailable")
	}
	job := e.cronScheduler.store.Get(pin.JobID)
	if job == nil || !job.Enabled || en.Project != e.name || job.Project != e.name || job.SessionKey != pin.Target ||
		job.Executor != pin.Executor || job.IsShellJob() && !job.Poll {
		return errCronPinObsolete
	}
	// Pin the effective mute before the resumed prompt replaces the original.
	job.Mute = job.Mute || isTestJob(job.Description, job.Prompt)
	if job.Mute != pin.Mute {
		return errCronPinObsolete
	}
	// The event or poll already fired. Its output is part of the journaled prompt.
	job.Exec, job.Poll = "", false
	job.Prompt = buildTurnResumePrompt(en, true)
	if en.Held {
		job.Prompt = buildHeldTurnPrompt(en)
	}
	job.resumeCron = &en
	job.runID = "resume-" + en.TurnID
	return e.cronScheduler.runJobWithWait(context.Background(), job, false)
}
