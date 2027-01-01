package core

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// A fixed action, never a shell command taken from the job. No role, platform
// or chat is needed, including on a manual run from the management API.
const (
	forumNightSession = "system:forum-night"
	forumNightExec    = "builtin:gate/score_night.py"
)

func (j *CronJob) isForumNight() bool {
	return j.Project == "" && j.SessionKey == forumNightSession && j.Exec == forumNightExec &&
		j.Prompt == "" && !j.Poll && !j.IsEventJob() && j.Executor == ""
}

func (s *CronStore) forumDataDir() string {
	return filepath.Dir(filepath.Dir(s.path))
}

// Only convert the exact command the old wizard installed. The interpreter
// may have been refreshed independently. A label or script name alone is
// insufficient, and no part of a saved shell command is run by the bridge.
func oldForumCommand(project, wiki, script, py string) string {
	cmd := shellRun(py, "-X", "utf8", "-I", cmdQuote(script))
	if runtime.GOOS == "windows" {
		return "$env:GATE_DEFAULT_BOT=" + cmdQuote(project) + "; $env:GATE_WIKI=" + cmdQuote(wiki) + "; " + cmd
	}
	return "GATE_DEFAULT_BOT=" + cmdQuote(project) + " GATE_WIKI=" + cmdQuote(wiki) + " " + cmd
}

// Run before registration even if the wizard's once-only setup marks exist.
// Keep the job ID, schedule, history and user pauses. Only the old scheduler's
// specific missing-project failure is eligible for a one-time restart.
func (s *CronStore) migrateForumNight() error {
	w := s.lockWrite("", nil)
	defer s.unlockWrite(w)
	for _, j := range s.jobs {
		if j.Description != forumCronDesc || j.Project == "" || !j.Mute || j.Poll || j.IsEventJob() ||
			j.Prompt != "" || j.WorkDir != "" || j.Executor != "" {
			continue
		}
		wiki, ok := FindWiki()
		if _, made := mainWikiLead(wiki); !ok || !made {
			continue
		}
		script := filepath.Join(s.forumDataDir(), "gate", "score_night.py")
		py := wikiCronPython.FindStringSubmatch(j.Exec)
		if len(py) < 2 || j.Exec != oldForumCommand(j.Project, wiki, script, py[1]) {
			continue
		}
		old := *j
		if j.FailStreak > 0 && j.LastError == fmt.Sprintf("project %q not found", j.Project) {
			j.Enabled = true
		}
		j.Project, j.SessionKey, j.Exec = "", forumNightSession, forumNightExec
		if err := s.save(); err != nil {
			*j = old
			return err
		}
		slog.Info("cron: migrated nightly forum settlement", "id", j.ID, "enabled", j.Enabled)
		break
	}
	return nil
}

func (cs *CronScheduler) runForumNight(schedule context.Context, job *CronJob) {
	ctx, cancel := context.WithCancel(schedule)
	defer cancel()
	if timeout := job.ExecutionTimeout(); timeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, timeout)
		defer stop()
	}
	go func() {
		select {
		case <-cs.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	err := executeForumNight(ctx, cs.store.forumDataDir())
	if ctx.Err() == context.Canceled {
		return
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	streak := cs.store.MarkRun(job.ID, err)
	if err != nil {
		slog.Error("cron: nightly forum settlement failed", "id", job.ID, "error", err, "streak", streak)
	}
}

func executeForumNight(ctx context.Context, dataDir string) error {
	wiki, ok := FindWiki()
	lead, made := mainWikiLead(wiki)
	if !ok || !made {
		return fmt.Errorf("nightly forum settlement: wizard main wiki unavailable")
	}
	py, err := ProductPython(dataDir)
	if err != nil {
		return err
	}
	gate := filepath.Join(dataDir, "gate")
	cmd := exec.CommandContext(ctx, py, "-X", "utf8", "-I", filepath.Join(gate, "score_night.py"))
	cmd.Dir = dataDir
	cmd.Env = append(os.Environ(), "BOTHOUSE_DATA_DIR="+dataDir, "GATE_SETUP_DIR="+dataDir,
		"GATE_DEFAULT_BOT="+lead, "GATE_WIKI="+wiki, "MEMVOTE_DIR="+gate,
		"PATH="+AppendPathDirs(os.Getenv("PATH"), ExtraBinDirs()...))
	hideWindow(cmd)
	ownScheduledShell(cmd)
	scheduledShellDeadline(cmd, ctx)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("score_night.py: %w: %s", err, truncateStr(strings.TrimSpace(string(out)), 500))
	}
	return nil
}
