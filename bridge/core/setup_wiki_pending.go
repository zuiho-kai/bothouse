package core

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// pendingWikiFile: setup apply wrote the members but the Python for the wikis was still downloading (#2353).
// It keeps what the wiki steps need, so the bridge makes them once the Python is there (ResumePendingWiki):
// the same applyRoleWikis / applyWizardWiki steps apply runs, not a second implementation.
const pendingWikiFile = ".wiki-pending-v1.json"

type pendingWikiRole struct {
	Project       string `json:"project"`
	Name          string `json:"name"`
	AgentType     string `json:"agent_type"`
	WorkDir       string `json:"work_dir"`
	ReplyLanguage string `json:"reply_language,omitempty"`
}

type pendingWiki struct {
	Language     string            `json:"language,omitempty"`
	Platform     string            `json:"platform,omitempty"`
	Wiki         *WizardWiki       `json:"wiki,omitempty"`
	Fallback     string            `json:"fallback"`
	FallbackName string            `json:"fallback_name"`
	Session      string            `json:"session"`
	Roles        []pendingWikiRole `json:"roles"`
}

// recordPendingWiki writes the marker (mode 0600: the wiki models may carry keys).
func recordPendingWiki(env WizardEnv, req WizardRequest, pl *wizardPlan, session string) {
	if env.DataDir == "" {
		return
	}
	p := pendingWiki{Language: req.Language, Platform: req.Platform, Wiki: req.Wiki, Fallback: pl.fallback, FallbackName: pl.fallbackName, Session: session}
	for _, r := range pl.roles {
		if !r.reused && r.workDir != "" {
			p.Roles = append(p.Roles, pendingWikiRole{r.project, r.Name, r.AgentType, r.workDir, r.ReplyLanguage})
		}
	}
	if err := writeJSONFile(filepath.Join(env.DataDir, pendingWikiFile), p, 0o600); err != nil {
		slog.Warn("wiki pending: marker not written", "error", err)
	}
}

var resumeWikiMu sync.Mutex

// ResumePendingWiki makes the wiki steps setup apply left for later, when the marker is there and a Python
// is. env.Store is the config store (hook, memory_index), env.Cron the job store. The marker goes only when
// no wiki step failed; false, nil = nothing to do or Python still not there.
func ResumePendingWiki(ctx context.Context, env WizardEnv) (bool, error) {
	resumeWikiMu.Lock()
	defer resumeWikiMu.Unlock()
	mark := filepath.Join(env.DataDir, pendingWikiFile)
	var p pendingWiki
	if env.DataDir == "" || !readJSONFile(mark, &p) {
		return false, nil
	}
	if _, err := ProductPythonReady(env.DataDir); err != nil {
		if errors.Is(err, ErrPythonPending) {
			return false, nil
		}
		return false, err
	}
	pl := &wizardPlan{fallback: p.Fallback, fallbackName: p.FallbackName}
	for _, r := range p.Roles {
		pr := plannedRole{project: r.Project, workDir: r.WorkDir}
		pr.Name, pr.AgentType, pr.ReplyLanguage = r.Name, r.AgentType, r.ReplyLanguage
		pl.roles = append(pl.roles, pr)
	}
	req := WizardRequest{Language: p.Language, Platform: p.Platform, Wiki: p.Wiki}
	res := &WizardResult{Roles: []WizardRoleResult{}, Steps: []WizardStep{}, Warnings: []WizardWarning{}, dataDir: env.DataDir}
	if len(pl.roles) > 0 {
		for range pl.roles {
			res.Roles = append(res.Roles, WizardRoleResult{})
		}
	}
	env.WikiSubScript = applyRoleWikis(ctx, res, env, req, pl, nil)
	applyWizardWiki(res, env, req, pl.fallback, p.Session)
	var failed error
	for _, st := range res.Steps {
		if !st.OK {
			failed = errors.New(st.Step + ": " + st.Detail)
		}
	}
	if failed != nil {
		return false, failed
	}
	return true, os.Remove(mark)
}
