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
	dir      string
	granted  string
	readOnly bool
	worker   *cronBlockedAgent
}

type cronBlockedAgent struct {
	namedStubModelModeAgent
	starts    int
	sessionID string
	env       []string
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
	g.granted, g.readOnly = dir, readOnly
	g.worker = &cronBlockedAgent{}
	g.worker.name = name
	return g.worker, nil
}

func TestCronExecutorPermissionAndRestartIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	scheduler := NewCronScheduler(store)
	t.Cleanup(scheduler.Stop)
	job := &CronJob{ID: "j", Project: "owner", SessionKey: "test:owner", Event: "member.join", Prompt: "check", Model: "previous", Enabled: true, SessionMode: "reuse", Mute: true}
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
	if err := resumePinnedCron(e, entries[0]); err != nil {
		t.Fatal(err)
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
