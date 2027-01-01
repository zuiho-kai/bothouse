package antigravity

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/core"
)

func TestAntigravitySessionCloseDrainsUndeliveredMidTurn(t *testing.T) {
	if !antigravityhook.InboxSupported() {
		t.Skip("file lock unsupported on this platform")
	}
	workDir := t.TempDir()
	inbox, err := antigravityhook.NewInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	as := &antigravitySession{
		workDir: workDir,
		events:  make(chan core.Event, 4),
		ctx:     ctx,
		cancel:  cancel,
		inbox:   inbox,
		run:     &agyRun{cancel: func() {}},
	}
	as.alive.Store(true)

	if err := as.SendMidTurn("delivered message", "mt-1", nil, nil); err != nil {
		t.Fatalf("SendMidTurn mt-1: %v", err)
	}
	// Simulate PreInvocation consuming mt-1 before mt-2 arrives.
	var hookOut bytes.Buffer
	if err := antigravityhook.RunInboxHook("PreInvocation", strings.NewReader(`{}`), &hookOut, inbox.Dir); err != nil {
		t.Fatalf("RunInboxHook: %v", err)
	}
	if err := as.SendMidTurn("undelivered message", "mt-2", nil, nil); err != nil {
		t.Fatalf("SendMidTurn mt-2: %v", err)
	}

	if err := as.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := as.DrainUndeliveredMidTurn()
	if len(got) != 1 || got[0] != "mt-2" {
		t.Fatalf("DrainUndeliveredMidTurn = %v, want [mt-2]", got)
	}
	if second := as.DrainUndeliveredMidTurn(); len(second) != 0 {
		t.Fatalf("second DrainUndeliveredMidTurn = %v, want empty", second)
	}
}

func TestStreamSessionCloseDrainsUndeliveredMidTurn(t *testing.T) {
	if !antigravityhook.InboxSupported() {
		t.Skip("file lock unsupported on this platform")
	}
	workDir := t.TempDir()
	inbox, err := antigravityhook.NewInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	base := &antigravitySession{
		workDir: workDir,
		events:  make(chan core.Event, 4),
		ctx:     ctx,
		cancel:  cancel,
		inbox:   inbox,
	}
	base.alive.Store(true)
	s := &streamSession{
		antigravitySession: base,
		busy:               true,
	}

	if err := s.SendMidTurn("still in inbox", "mt-stream-1", nil, nil); err != nil {
		t.Fatalf("SendMidTurn: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got := s.DrainUndeliveredMidTurn()
	if len(got) != 1 || got[0] != "mt-stream-1" {
		t.Fatalf("DrainUndeliveredMidTurn = %v, want [mt-stream-1]", got)
	}
}
