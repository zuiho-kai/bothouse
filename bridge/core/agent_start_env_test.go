package core

import (
	"context"
	"sync"
	"testing"
	"time"
)

// envRaceAgent stores the env like the real agents and reads it when the process starts.
type envRaceAgent struct {
	stubAgent
	mu  sync.Mutex
	env []string
}

func (a *envRaceAgent) SetSessionEnv(env []string) { a.mu.Lock(); a.env = env; a.mu.Unlock() }

func (a *envRaceAgent) read() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.env[0]
}

// #2470: two sessions of one agent start together. Without the start lock, the second SetSessionEnv
// lands between the first one's SetSessionEnv and StartSession and the first process gets the
// second session's key.
func TestStartWithSessionEnvKeepsEachSessionsEnv(t *testing.T) {
	a := &envRaceAgent{}
	firstSet := make(chan struct{})
	got := make(chan string, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = startWithSessionEnv(a, []string{"CC_SESSION_KEY=ws1"}, func() (AgentSession, error) {
			close(firstSet)
			time.Sleep(50 * time.Millisecond) // the slow part of a start (validate, spawn)
			got <- "ws1:" + a.read()
			return nil, nil
		})
	}()
	<-firstSet
	go func() {
		defer wg.Done()
		_, _ = startWithSessionEnv(a, []string{"CC_SESSION_KEY=ws6"}, func() (AgentSession, error) {
			got <- "ws6:" + a.read()
			return nil, nil
		})
	}()
	wg.Wait()
	close(got)
	for g := range got {
		if g != "ws1:CC_SESSION_KEY=ws1" && g != "ws6:CC_SESSION_KEY=ws6" {
			t.Fatalf("a session started with another session's env: %s", g)
		}
	}
}

// The lock only protects starts if neither caller writes to the shared agent
// while preparing its turn. Check both callers as well as the helper above.
type envStartRecorder struct {
	sessionEnvRecordingAgent
	writes []string
}

func (a *envStartRecorder) SetSessionEnv(env []string) {
	a.sessionEnvRecordingAgent.SetSessionEnv(env)
	a.writes = append(a.writes, a.EnvValue("CC_SESSION_KEY"))
}

func TestSessionEnvWrittenOncePerStart(t *testing.T) {
	p := &stubPlatformEngine{n: "discord"}
	a := &envStartRecorder{}
	e := NewEngine("role", a, []Platform{p}, "", LangEnglish)
	defer e.Stop()

	a.session = newResultAgentSession("ok")
	if _, err := e.HandleRelay(context.Background(), "source", "discord:1234", "test"); err != nil {
		t.Fatal(err)
	}
	a.session = newResultAgentSession("ok")
	key := "discord:4321"
	st := e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, key)
	if st.agentSession == nil {
		t.Fatalf("interactive start failed: %s", st.startErr)
	}
	if len(a.writes) != 2 || a.writes[0] != "discord:1234" || a.writes[1] != key {
		t.Fatalf("want one environment write per session, got %v", a.writes)
	}
}
