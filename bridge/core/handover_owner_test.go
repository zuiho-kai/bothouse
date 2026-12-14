package core

import (
	"testing"
	"time"
)

func TestTimerWithoutModelSwitchReleasesWriter(t *testing.T) {
	const key = "test:chat"
	base := &turnLifetimeAgent{}
	agent := strictTurnLifetimeAgent{base}
	platform := &cronCapPlatform{stubPlatformEngine{n: "test"}}
	engine := NewEngine("test", agent, []Platform{platform}, "", LangEnglish)
	t.Cleanup(func() { _ = engine.Stop() })
	if err := engine.ExecuteTimerJob(&TimerJob{ID: "wake", SessionKey: key, Prompt: "hello", ReportID: "report"}); err != nil {
		t.Fatal(err)
	}
	waitForInteractiveStateRemoved(t, engine, key)
	runTurnLifetimeTurn(t, engine, agent, key)
	waitForInteractiveStateRemoved(t, engine, key)
	starts, sessions := base.snapshot()
	if len(starts) != 2 || starts[1] != "conv-1" || !sessions[0].closed.Load() {
		t.Fatalf("timer must close before the next message resumes once, starts=%v", starts)
	}
}

func TestRetirementHoldsOnlyUntilWriterCloses(t *testing.T) {
	agent := strictTurnLifetimeAgent{&turnLifetimeAgent{}}
	engine := newTurnLifetimeEngine(t, agent)
	release := make(chan struct{})
	idle := &turnLifetimeSession{id: "saved", closeStarted: make(chan struct{}), closeRelease: release}
	working := &turnLifetimeSession{id: "running"}
	working.background.Store(1)
	engine.interactiveMu.Lock()
	engine.interactiveStates["idle"] = &interactiveState{agent: agent, agentSession: idle}
	engine.interactiveStates["busy"] = &interactiveState{agent: agent, agentSession: working}
	engine.interactiveMu.Unlock()
	retirement := &Retirement{engines: []*Engine{engine}}
	first := retirement.Busy()
	select {
	case <-idle.closeStarted:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("retiring bridge left the idle writer open")
	}
	during := retirement.Busy()
	close(release)
	waitForInteractiveStateRemoved(t, engine, "idle")
	after := retirement.Busy()
	if len(first) != 2 || len(during) != 2 || len(after) != 1 || after[0].InteractiveKey != "busy" || !working.Alive() {
		t.Fatalf("owners before, during and after close: %v, %v, %v", first, during, after)
	}
	working.background.Store(0)
	retirement.Busy()
	waitForInteractiveStateRemoved(t, engine, "busy")
	if remaining := retirement.Busy(); len(remaining) != 0 {
		t.Fatalf("finished work still held: %v", remaining)
	}
}
