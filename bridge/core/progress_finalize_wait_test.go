package core

import (
	"context"
	"testing"
)

func TestFinalizeDeletesEmptyWaitOnlyCardWhenCleanerSupported(t *testing.T) {
	p := newCleaningCardPlatform()
	w := newCompactProgressWriter(context.Background(), p, "ctx", "antigravity", LangChinese, nil)
	if !w.ShowSubAgentWait("在等模型 24 秒") {
		t.Fatal("ShowSubAgentWait = false, want true")
	}
	w.removeWaitLine()
	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize on empty wait-only card = false, want true")
	}
	if len(p.deleted) != 1 {
		t.Fatalf("deleted = %d, want empty wait-only card removed", len(p.deleted))
	}
	if w.handle != nil {
		t.Fatalf("handle = %v, want nil after delete", w.handle)
	}
}

func TestFinalizeFlipsEmptyWaitOnlyCardWhenCleanerUnsupported(t *testing.T) {
	p := &stubCompactProgressPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "cloud_web"},
		style:              "card",
		supportPayload:     true,
	}
	w := newCompactProgressWriter(context.Background(), p, "ctx", "antigravity", LangChinese, nil)
	if !w.ShowSubAgentWait("在等模型 24 秒") {
		t.Fatal("ShowSubAgentWait = false, want true")
	}
	w.removeWaitLine()
	if !w.Finalize(ProgressCardStateCompleted) {
		t.Fatal("Finalize fallback = false, want true")
	}
	p.previewMu.Lock()
	if len(p.previewEdits) == 0 {
		p.previewMu.Unlock()
		t.Fatal("expected Finalize to update the wait-only card out of running state")
	}
	last := p.previewEdits[len(p.previewEdits)-1]
	p.previewMu.Unlock()
	payload, ok := ParseProgressCardPayload(last)
	if !ok || payload.State != ProgressCardStateCompleted {
		t.Fatalf("final payload = %+v (ok=%v), want completed state", payload, ok)
	}
}
