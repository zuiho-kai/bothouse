package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A bridge tool gets its arguments unchanged, and a call that needs approval runs only after the
// running turn's permission flow answered "allow".
func TestTapToolArgsAndApproval(t *testing.T) {
	e := newTestEngine()
	state := &interactiveState{}
	e.interactiveStates["test:chat"] = state
	line := state.openTapAsks()
	defer state.closeTapAsks(line)

	var got string
	tool := TapTool{
		Name: "t",
		Approval: func(args json.RawMessage) (string, bool) {
			return "touch x", strings.Contains(string(args), `"ask":true`)
		},
		Handle: func(_ context.Context, call TapCall) (string, error) {
			got = string(call.Args)
			return "ok", nil
		},
	}
	call := func(args string) TapCall {
		return TapCall{Caller: TapResult{SessionKey: "test:chat"}, Tool: "t", Args: json.RawMessage(args)}
	}

	if text, err := runTapTool(context.Background(), e, tool, call(`{"n":1}`)); err != nil || text != "ok" || got != `{"n":1}` {
		t.Fatalf("no approval: text=%q err=%v args=%q", text, err, got)
	}

	for _, behavior := range []string{"allow", "deny"} {
		got = ""
		done := make(chan error, 1)
		go func() {
			_, err := runTapTool(context.Background(), e, tool, call(`{"ask":true}`))
			done <- err
		}()
		var ev Event
		select {
		case ev = <-line.ch:
		case <-time.After(5 * time.Second):
			t.Fatal("no permission request reached the turn")
		}
		if ev.Type != EventPermissionRequest || ev.ToolName != "t" || ev.ToolInput != "touch x" || ev.ToolInputRaw["ask"] != true {
			t.Fatalf("event = %+v", ev)
		}
		// The answer takes the turn's usual way out (respondTurnPermission); nil stands for the agent session.
		if err := e.respondTurnPermission(state, nil, ev.RequestID, PermissionResult{Behavior: behavior}); err != nil {
			t.Fatal(err)
		}
		err := <-done
		if behavior == "allow" && (err != nil || got != `{"ask":true}`) {
			t.Fatalf("allow: err=%v args=%q", err, got)
		}
		if behavior == "deny" && (err == nil || got != "") {
			t.Fatalf("deny: err=%v, handler ran with %q", err, got)
		}
	}
}

// Without a running turn there is nobody to ask: the call is refused at once and does not run.
func TestTapApprovalNeedsRunningTurn(t *testing.T) {
	e := newTestEngine()
	ran := false
	tool := TapTool{
		Name:     "t",
		Approval: func(json.RawMessage) (string, bool) { return "", true },
		Handle:   func(context.Context, TapCall) (string, error) { ran = true; return "", nil },
	}
	_, err := runTapTool(context.Background(), e, tool, TapCall{Caller: TapResult{SessionKey: "test:chat"}, Tool: "t"})
	if err == nil || ran {
		t.Fatalf("err=%v ran=%v", err, ran)
	}
}
