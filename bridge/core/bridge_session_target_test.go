package core

import (
	"context"
	"testing"
)

func TestPanelSessionTargetAtDispatch(t *testing.T) {
	const key = "bridge:web-admin:harbor"
	sm := NewSessionManager("")
	var bound, rejected string
	target := &bridgeSessionTarget{manager: sm, bound: func(id string) { bound = id }, reject: func(id string) { rejected = id }}
	first := sm.activeForMessage(key, target)
	if first == nil || first.ID != bound || target.id != first.ID || !target.matches(sm, key) {
		t.Fatal("a fresh page must bind to the first actual storage session")
	}
	second := sm.NewSession(key, "second") // another tab after the initial check
	if got := sm.activeForMessage(key, target); got != nil || rejected != second.ID {
		t.Fatalf("stale page selected %v, reported active %q", got, rejected)
	}
	if got := sm.activeForMessage(key, nil); got != second {
		t.Fatalf("unmodified client lost active session: %v", got)
	}
	other := NewSessionManager("")
	other.GetOrCreateActive(key) // its first storage ID also reads s1
	if got := other.activeForMessage(key, target); got != nil || rejected != "" {
		t.Fatal("storage IDs from different project managers must not alias")
	}
	if _, err := sm.SwitchSession(key, first.ID); err != nil {
		t.Fatal(err)
	}
	if got := sm.activeForMessage(key, target); got != first {
		t.Fatal("did not select original session")
	}
}

func TestPanelSessionTargetQueuedAndRetried(t *testing.T) {
	const key = "bridge:web-admin:harbor"
	sm := NewSessionManager("")
	first := sm.GetOrCreateActive(key)
	second := sm.NewSession(key, "second")
	rejected := make(chan string, 1)
	target := &bridgeSessionTarget{manager: sm, id: first.ID, reject: func(id string) { rejected <- id }}
	guarded := queuedMessage{msgSessionKey: key, panelTarget: target}
	if queuedToMessage(guarded).panelTarget != target {
		t.Fatal("retry lost its destination")
	}
	state := &interactiveState{pendingMessages: []queuedMessage{guarded, {messageID: "legacy"}}}
	engine := &Engine{ctx: context.Background()}
	state.mu.Lock()
	state.rejectOtherPanelTargetsLocked(sm, first, engine.startMessageWorker)
	if len(state.pendingMessages) != 2 {
		t.Fatal("a queued turn may finish on its original session")
	}
	state.rejectOtherPanelTargetsLocked(sm, second, engine.startMessageWorker)
	state.mu.Unlock()
	engine.messageWorkers.Wait()
	if len(state.pendingMessages) != 1 || state.pendingMessages[0].messageID != "legacy" {
		t.Fatalf("unexpected queue: %v", state.pendingMessages)
	}
	select {
	case id := <-rejected:
		if id != second.ID {
			t.Fatalf("reported %q", id)
		}
	default:
		t.Fatal("missing rejection")
	}
}
