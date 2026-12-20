package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Capture only the authority crossing the CLI boundary. No model or chat
// account is needed to exercise a restart and a failed session start.
type cronGrant struct {
	namedStubWorkspaceOptionAgent
	dir       string
	granted   string
	readOnly  bool
	worker    *cronBlockedAgent
	attempts  int
	onAttempt func(int)
}

type cronBlockedAgent struct {
	namedStubModelModeAgent
	starts    int
	sessionID string
	env       []string
}

func (a *cronBlockedAgent) GetModel() string {
	if p := a.GetActiveProvider(); p != nil {
		return p.Model
	}
	return a.model
}

func (a *cronBlockedAgent) SetSessionEnv(env []string) { a.env = env }

func (a *cronBlockedAgent) StartSession(_ context.Context, id string) (AgentSession, error) {
	a.starts++
	a.sessionID = id
	return nil, fmt.Errorf("session start denied")
}

func (g *cronGrant) GetWorkDir() string        { return g.dir }
func (g *cronGrant) NextWorkerNames() []string { return []string{"codex"} }
func (g *cronGrant) NewNextWorker(name, dir string, readOnly bool) (Agent, error) {
	if name != "codex" {
		return nil, fmt.Errorf("unsupported CLI")
	}
	g.attempts++
	if g.onAttempt != nil {
		g.onAttempt(g.attempts)
	}
	g.granted, g.readOnly = dir, readOnly
	g.worker = &cronBlockedAgent{}
	g.worker.name = name
	if name == g.name {
		g.worker.providers, g.worker.active = g.providers, g.active
	}
	return g.worker, nil
}

func TestCronExecutorProviderModelStaysLocal(t *testing.T) {
	owner := &cronGrant{dir: t.TempDir()}
	owner.name, owner.active = "codex", "account"
	owner.providers = []ProviderConfig{{Name: "account", Model: "old"}}
	e := NewEngine("owner", owner, nil, "", LangEnglish)
	t.Cleanup(func() { _ = e.Stop() })
	worker, err := newCronExecutor(e, &CronJob{Executor: "codex:selected"}, owner, "test:owner")
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Stop()
	if modelOf(worker) != "selected" || owner.GetActiveProvider().Model != "old" || owner.worker.GetActiveProvider().Model != "selected" {
		t.Fatal("worker must override the provider without changing its owner")
	}
}

func TestCronExecutorPermissionAndRestartIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store)
	t.Cleanup(scheduler.Stop)
	job := &CronJob{ID: "j", Project: "owner", SessionKey: "test:owner", Event: "member.join", Prompt: "check", Model: "previous", Enabled: true, SessionMode: "reuse", Description: "probe: check"}
	if err := store.Add(job); err != nil {
		t.Fatal(err)
	}
	owner := &cronGrant{dir: dir}
	owner.name, owner.mode, owner.model = "claudecode", "bypassPermissions", "original"
	platform := &cronCapPlatform{stubPlatformEngine{n: "test"}}
	e := NewEngine(job.Project, owner, []Platform{platform}, "", LangEnglish)
	e.dataDir = dir
	setLiveSecretEnv(e, "ORIGINAL_ROLE_PRIVATE", "do-not-copy")
	t.Cleanup(func() { liveSecretEnv.Delete(e) })
	e.projectState = NewProjectStateStore(filepath.Join(dir, "project.json"))
	e.cronScheduler = scheduler
	scheduler.RegisterEngine(job.Project, e)
	t.Cleanup(func() { _ = e.Stop() })
	main := e.sessions.GetOrCreateActive(job.SessionKey)
	main.SetAgentSessionID("private", owner.Name())
	e.projectState.SetChannelAccess(job.SessionKey, AccessReadonly)
	const choice = "codex:selected"
	owner.opts = map[string]any{"disallowed_tools": []any{"Bash"}}
	if scheduler.UpdateJob(job.ID, "executor", choice) == nil {
		t.Fatal("discarded tool denial")
	}
	owner.opts = nil
	for _, wrong := range []string{"bad", "codex:", "other:model"} {
		if scheduler.UpdateJob(job.ID, "executor", wrong) == nil || store.Get(job.ID).Executor != "" {
			t.Fatal("invalid executor changed job")
		}
	}
	if err := scheduler.UpdateJob(job.ID, "executor", choice); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pinned := reloaded.Get(job.ID)
	if pinned.Executor != choice || !scheduler.UsesNewSession(pinned) || pinned.Project != "owner" || pinned.SessionKey != "test:owner" || pinned.Event != "member.join" || pinned.Model != "previous" || pinned.SessionMode != "reuse" || len(reloaded.List()) != 1 {
		t.Fatal("job identity, schedule, destination or original model changed")
	}
	mark := RestartDrainPath(dir)
	if err := os.MkdirAll(filepath.Dir(mark), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mark, []byte(strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.ExecuteCronJob(pinned); err != nil {
		t.Fatal(err)
	}
	entries := e.turnJournalStore().List()
	if len(entries) != 1 || !entries[0].Held || entries[0].CronPin == nil || entries[0].AgentType != "codex" || owner.worker.starts != 0 {
		t.Fatal("held turn lost its isolated CLI")
	}
	if err := os.WriteFile(mark, []byte("0"), 0600); err != nil {
		t.Fatal(err)
	}
	// The worker cannot start while quota cools. Delivery retries, then
	// stops as soon as a replacement journal entry takes ownership.
	owner.attempts = 0
	owner.onAttempt = func(n int) {
		e.capMu.Lock()
		defer e.capMu.Unlock()
		if n == 1 {
			e.quotaUntil = time.Now().Add(time.Hour)
		} else {
			e.quotaUntil = time.Time{}
		}
	}
	e.turnResumeHooks = turnResumeHooks{
		ready:      func(TurnJournalEntry) error { return nil },
		reap:       func(TurnJournalEntry) error { return nil },
		retryDelay: 10 * time.Millisecond, retryFor: 2 * time.Second,
	}
	e.deliverTurnResume(entries[0])
	if owner.attempts != 2 || store.Get(job.ID).FailStreak != 1 || len(e.turnJournalStore().List()) != 0 {
		t.Fatalf("resume attempts=%d, failures=%d, pending=%d", owner.attempts, store.Get(job.ID).FailStreak, len(e.turnJournalStore().List()))
	}
	if owner.worker.starts != 1 || owner.worker.model != "selected" || owner.granted != dir || !owner.readOnly || owner.worker.sessionID != "" || store.Get(job.ID).LastError == "" {
		t.Fatal("wrong model, grant, session or failure result on resume")
	}
	if env := owner.worker.env; roleEnvValue(env, "CC_PROJECT") != job.Project || roleEnvValue(env, "CC_SESSION_KEY") != job.SessionKey || roleEnvValue(env, "CC_AGENT") != "codex" || roleEnvValue(env, "ORIGINAL_ROLE_PRIVATE") != "" {
		t.Fatal("lost role identity or copied private environment across CLIs")
	}
	if owner.model != "original" || main.GetAgentSessionID() != "private" || e.sessions.ActiveSessionID(job.SessionKey) != main.ID || len(platform.getSent()) != 0 {
		t.Fatal("failed worker modified or contacted the private chat")
	}
	if err := scheduler.UpdateJob(job.ID, "executor", "default"); err != nil {
		t.Fatal(err)
	}
	restored := store.Get(job.ID)
	if restored.Executor != "" || restored.Model != "previous" || scheduler.UsesNewSession(restored) || resumePinnedCron(e, entries[0]) == nil {
		t.Fatal("rollback did not restore original schedule")
	}
}
