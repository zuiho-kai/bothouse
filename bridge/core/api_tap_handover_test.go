//go:build !windows

package core

import (
	"context"
	"strings"
	"testing"
)

// #3061: 12-14 18:49 a workspace turn called bothouse_computer_launch_app while a bridge update
// was handing over (#2481). The turn ran in the retiring process (pid 50403); api.sock, and so the
// tool's /tap call, belonged to the new process, which has no running turn for the chat. The call
// failed with "this session has no running turn to ask in" — wrong (the turn was running) and with
// no way forward. The new process must say what happened: the turn runs in the retiring process,
// an approval asked here cannot reach it, and the tool works again in the chat's next turn.
func TestTapApprovalDuringHandoverNamesTheRetiringProcess(t *testing.T) {
	dataDir := t.TempDir()
	peer := fakePeer(t)
	if err := writeHandoverState(dataDir, HandoverState{PID: peer, Released: true,
		Busy: []HandoverKey{{Project: "test", InteractiveKey: "discord:1", SessionKey: "discord:1"}}}); err != nil {
		t.Fatal(err)
	}
	resetHandoverPeerCache()
	t.Cleanup(resetHandoverPeerCache)
	e := newResumeEngine(t, dataDir, &stubPlatformEngine{n: "discord"})

	call := TapCall{Caller: TapResult{Project: "test", SessionKey: "discord:1"}, Tool: "bothouse_computer_launch_app"}
	err := askTapApproval(context.Background(), e, call, "launch TextEdit", false)
	if err == nil {
		t.Fatal("no turn here to ask in: the call must fail")
	}
	msg := err.Error()
	if strings.Contains(msg, "no running turn") {
		t.Fatalf("the chat's turn is running (in the retiring process); got %q", msg)
	}
	for _, want := range []string{"previous bridge process", "next turn"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error must contain %q, got %q", want, msg)
		}
	}

	// A chat the retiring process is not busy on keeps the plain answer.
	other := TapCall{Caller: TapResult{Project: "test", SessionKey: "discord:2"}, Tool: "bothouse_computer_launch_app"}
	if err := askTapApproval(context.Background(), e, other, "launch TextEdit", false); err == nil ||
		!strings.Contains(err.Error(), "no running turn") {
		t.Fatalf("no handover on discord:2: want the no-running-turn error, got %v", err)
	}
}
