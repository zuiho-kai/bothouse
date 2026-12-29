package core

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type workspaceStartingRelayAgent struct {
	*relayMemoryAgent
	starting chan struct{}
	release  chan struct{}
}

func (a *workspaceStartingRelayAgent) StartSession(ctx context.Context, resume string) (AgentSession, error) {
	if a.starting != nil {
		close(a.starting)
		<-a.release
		a.starting = nil
	}
	return a.relayMemoryAgent.StartSession(ctx, resume)
}

func TestWorkspaceResetRelayWhileStarting(t *testing.T) {
	agent := &workspaceStartingRelayAgent{relayMemoryAgent: &relayMemoryAgent{}, starting: make(chan struct{}), release: make(chan struct{})}
	e := NewEngine("peer", agent, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	starting := agent.starting
	done := make(chan error, 1)
	go func() {
		_, err := e.HandleRelay(context.Background(), "lead", "discord:ws1", "old task")
		done <- err
	}()
	<-starting
	n := e.ResetTeamWorkspaceSessions("discord:ws1")
	close(agent.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("reset count during relay startup = %d, want 1", n)
	}
	if _, err := e.HandleRelay(context.Background(), "lead", "discord:ws1", "new task"); err != nil {
		t.Fatal(err)
	}
	if _, resume := agent.turn(1); resume != "" {
		t.Fatalf("new task resumed old starting relay %q", resume)
	}
}

func TestWorkspaceResetSessionKeyBoundaries(t *testing.T) {
	for _, target := range []string{"discord:ws1", "qq:g:12345"} {
		t.Run(target, func(t *testing.T) {
			e := NewEngine("peer", &stubAgent{}, nil, "", LangEnglish)
			t.Cleanup(e.cancel)
			keys := map[string]bool{
				target: true, target + ":user": true,
				"relay:lead:" + target:                  true,
				"relay:other:" + target + ":task:t1:r1": true,
				"relay:lead:" + target + "0":            false,
				"relay:lead:discord:parent":             false,
				"":                                      false, "relay:": false, "relay:lead:": false,
				"invalid": false, "relay:lead:invalid": false,
			}
			if target == "qq:g:12345" {
				keys["qq:12345:67890"] = true
				keys["relay:lead:qq:12345:67890"] = true
			}
			old := map[string]*Session{}
			wantCount := 0
			for k, match := range keys {
				old[k] = e.sessions.GetOrCreateActive(k)
				old[k].SetAgentSessionID("old-agent", "test")
				if match {
					wantCount++
				}
			}
			if n := e.ResetTeamWorkspaceSessions(target); n != wantCount {
				t.Fatalf("reset count = %d, want %d", n, wantCount)
			}
			for k, match := range keys {
				cur := e.sessions.GetOrCreateActive(k)
				if (cur != old[k]) != match {
					t.Errorf("session %q changed = %v, want %v", k, cur != old[k], match)
				}
			}
		})
	}
}

func TestWorkspaceResetRelayQQFromSourceKey(t *testing.T) {
	for _, source := range []string{"qq:g:12345", "qq:12345:67890"} {
		t.Run(source, func(t *testing.T) {
			agent := &relayMemoryAgent{}
			e := NewEngine("peer", agent, nil, "", LangEnglish)
			t.Cleanup(e.cancel)
			if _, err := e.HandleRelay(context.Background(), "lead", source, "old task"); err != nil {
				t.Fatal(err)
			}
			if n := e.ResetTeamWorkspaceSessions("qq:g:12345"); n != 1 {
				t.Errorf("reset count = %d, want 1", n)
			}
			if _, err := e.HandleRelay(context.Background(), "lead", source, "next task"); err != nil {
				t.Fatal(err)
			}
			if _, resume := agent.turn(1); resume != "" {
				t.Fatalf("new task resumed previous QQ conversation %q", resume)
			}
		})
	}
}

func TestWorkspaceResetRelayKeepsNewSessionDuringClose(t *testing.T) {
	e := NewEngine("peer", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	const key = "relay:lead:discord:ws1"
	e.sessions.GetOrCreateActive(key).SetAgentSessionID("old-task", "test")
	old := newBlockingCloseSession("old-task")
	e.interactiveStates[key] = &interactiveState{agent: e.agent, agentSession: old}
	done := make(chan int, 1)
	go func() { done <- e.ResetTeamWorkspaceSessions("discord:ws1") }()
	<-old.closeStarted
	fresh := e.sessions.NewSession(key, "")
	fresh.SetAgentSessionID("new-task", "test")
	close(old.releaseClose)
	if n := <-done; n != 0 {
		t.Fatalf("reset count = %d, want 0 after active session replacement", n)
	}
	if cur := e.sessions.GetOrCreateActive(key); cur != fresh || cur.GetAgentSessionID() != "new-task" {
		t.Fatal("reset replaced the new task's session after closing the old one")
	}
}

func TestWorkspaceResetRelayInWorkspaceManager(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "relay-ws")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := &mockChannelResolver{name: "mock", names: map[string]string{"C42": "relay-ws"}}
	e := NewEngine("peer", &relayMemoryAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)
	e.SetMultiWorkspace(base, filepath.Join(t.TempDir(), "bindings.json"))
	ws := e.workspacePool.GetOrCreate(normalizeWorkspacePath(workDir))
	ws.agent = &relayMemoryAgent{}
	ws.sessions = NewSessionManager("")
	if _, err := e.HandleRelay(context.Background(), "lead", "mock:C42", "first task"); err != nil {
		t.Fatal(err)
	}
	const relayKey = "relay:lead:mock:C42"
	old := ws.sessions.GetOrCreateActive(relayKey)
	if old.GetAgentSessionID() == "" {
		t.Fatal("relay did not retain its agent session ID")
	}
	if n := e.ResetTeamWorkspaceSessions("mock:C42"); n != 1 {
		t.Fatalf("reset count = %d, want 1", n)
	}
	if cur := ws.sessions.GetOrCreateActive(relayKey); cur == old || cur.GetAgentSessionID() != "" {
		t.Fatal("workspace relay retained its previous conversation")
	}
	if _, err := e.HandleRelay(context.Background(), "lead", "mock:C42", "next task"); err != nil {
		t.Fatal(err)
	}
	if _, resume := ws.agent.(*relayMemoryAgent).turn(1); resume != "" {
		t.Fatalf("next task resumed %q, want fresh context", resume)
	}
}

func TestWorkspaceRelayAfterWorkspaceUnload(t *testing.T) {
	for _, operation := range []string{"reset", "archive"} {
		t.Run(operation, func(t *testing.T) {
			base := t.TempDir()
			workDir := filepath.Join(base, "relay-ws")
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				t.Fatal(err)
			}
			workDir = normalizeWorkspacePath(workDir)
			e := newTestEngineWithMultiWorkspaceAgent(t, base)
			t.Cleanup(func() { e.cancel(); _ = e.Stop() })
			e.workspaceBindings.Bind("project:test", "mock:C42", "relay-ws", workDir)
			_, sessions, err := e.getOrCreateWorkspaceAgent(workDir)
			if err != nil {
				t.Fatal(err)
			}
			const relayKey = "relay:lead:mock:C42"
			sessions.GetOrCreateActive(relayKey).SetAgentSessionID("previous-task", "test")
			sessions.Save()
			e.SetWorkspaceIdleTimeout(time.Nanosecond)
			if reaped := e.workspacePool.ReapIdle(); len(reaped) != 1 {
				t.Fatalf("unloaded workspaces = %v, want one", reaped)
			}
			if operation == "archive" {
				e.SetDataDir(t.TempDir())
				archive, err := e.archiveTeamWorkspace(context.Background(), "mock:C42", teamWorkspaceRecords{Key: "mock:C42"}, "idle")
				if err != nil {
					t.Fatal(err)
				}
				assertWorkspaceArchiveSessions(t, archive, map[string]bool{relayKey: true})
				return
			}
			if n := e.ResetTeamWorkspaceSessions("mock:C42"); n != 1 {
				t.Errorf("reset count after workspace unload = %d, want 1", n)
			}
			_, sessions, err = e.getOrCreateWorkspaceAgent(workDir)
			if err != nil {
				t.Fatal(err)
			}
			if id := sessions.GetOrCreateActive(relayKey).GetAgentSessionID(); id != "" {
				t.Fatalf("unloaded workspace retained previous conversation %q", id)
			}
		})
	}
}

func TestCloseIdleTeamWorkspaceRelayAgents(t *testing.T) {
	for _, pooled := range []bool{false, true} {
		name := "global"
		if pooled {
			name = "workspace"
		}
		t.Run(name, func(t *testing.T) {
			g := newWorkspaceGuild()
			dataDir := t.TempDir()
			lead := newWorkspaceLead(t, g, dataDir)
			lead.teamWS = newTeamWorkspaces()
			lead.sessions.GetOrCreateActive("discord:100")
			_, w, err := lead.NewTeamWorkspace("discord:100")
			if err != nil {
				t.Fatal(err)
			}
			key := "discord:" + w.ID
			if err := lead.ClaimTeamWorkspace("discord:100", w.ID, ""); err != nil {
				t.Fatal(err)
			}
			if !lead.releaseTeamWorkspace(key, time.Now(), false) {
				t.Fatal("workspace not released")
			}
			backend := strictTurnLifetimeAgent{&turnLifetimeAgent{}}
			e := NewEngine("peer", backend, nil, "", LangEnglish)
			t.Cleanup(func() { e.cancel(); _ = e.Stop() })
			e.SetDataDir(dataDir)
			sessions := e.sessions
			if pooled {
				e.SetMultiWorkspace(t.TempDir(), filepath.Join(t.TempDir(), "bindings.json"))
				ws := e.workspacePool.GetOrCreate(t.TempDir())
				ws.agent, ws.sessions = backend, NewSessionManager("")
				sessions = ws.sessions
			}
			keys := []string{key, "relay:lead:" + key, "relay:other:" + key + ":task:t1:r1", "relay:busy:" + key, "relay:lead:" + key + "0"}
			agents := make([]*controllableAgentSession, len(keys))
			for i, k := range keys {
				s := sessions.GetOrCreateActive(k)
				s.SetAgentSessionID(k, "test")
				if i == 3 {
					s.TryLock()
					t.Cleanup(s.Unlock)
				}
				agents[i] = newControllableSession(k)
				e.interactiveStates[k] = &interactiveState{agent: backend, agentSession: agents[i]}
			}
			if n := e.CloseIdleTeamWorkspaceAgents(key); n != 3 {
				t.Fatalf("scheduled closes = %d, want 3", n)
			}
			for i, k := range keys {
				if i < 3 {
					select {
					case <-agents[i].closed:
					case <-time.After(time.Second):
						t.Fatalf("idle process %s not closed", k)
					}
					waitForInteractiveStateRemoved(t, e, k)
				} else {
					select {
					case <-agents[i].closed:
						t.Fatalf("busy or other-channel process %s closed", k)
					default:
					}
				}
				if got := sessions.GetOrCreateActive(k).GetAgentSessionID(); got != k {
					t.Fatalf("saved conversation = %q, want %q", got, k)
				}
			}
		})
	}
}

func TestWorkspaceArchiveIncludesRelayManagers(t *testing.T) {
	e := NewEngine("peer", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetMultiWorkspace(t.TempDir(), filepath.Join(t.TempDir(), "bindings.json"))
	ws := e.workspacePool.GetOrCreate(t.TempDir())
	ws.agent, ws.sessions = &stubAgent{}, NewSessionManager("")
	want := map[string]bool{}
	for i, sm := range []*SessionManager{e.sessions, ws.sessions} {
		from := []string{"lead", "other"}[i]
		for _, key := range []string{"relay:" + from + ":discord:ws1", "relay:" + from + ":discord:ws1:task:t1:r1", "relay:" + from + ":discord:ws10"} {
			sm.GetOrCreateActive(key).AddHistory("user", "saved context")
			if !strings.HasSuffix(key, "ws10") {
				want[key] = true
			}
		}
	}
	archive, err := e.archiveTeamWorkspace(context.Background(), "discord:ws1", teamWorkspaceRecords{Key: "discord:ws1"}, "idle")
	if err != nil {
		t.Fatal(err)
	}
	assertWorkspaceArchiveSessions(t, archive, want)
}

func assertWorkspaceArchiveSessions(t *testing.T, archive string, want map[string]bool) {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(h.Name, "sessions/") {
			var dump struct {
				Key string `json:"session_key"`
			}
			if err := json.NewDecoder(tr).Decode(&dump); err != nil {
				t.Fatal(err)
			}
			if !want[dump.Key] {
				t.Fatalf("unexpected archived session %q", dump.Key)
			}
			delete(want, dump.Key)
		}
	}
	if len(want) != 0 {
		t.Fatalf("relay conversations absent from archive: %v", want)
	}
}
