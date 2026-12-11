package acp

import (
	"io"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// A session/request_permission from the server (DSH under read-only + ask asks before an edit)
// surfaces as core.EventPermissionRequest, which the engine turns into a permission card.
func TestSessionPermissionRequestEmitsEvent(t *testing.T) {
	s, wResp, rReq := newTestSession(t, nil)
	go func() { _, _ = io.Copy(io.Discard, rReq) }()
	req := `{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{"sessionId":"test-session-id",` +
		`"toolCall":{"toolCallId":"tc-1","title":"Edit main.go","kind":"edit","rawInput":{"path":"main.go"}},` +
		`"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"reject","name":"Reject","kind":"reject_once"}]}}` + "\n"
	go func() { _, _ = wResp.Write([]byte(req)) }()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-s.Events():
			if ev.Type != core.EventPermissionRequest {
				continue
			}
			if ev.RequestID == "" || ev.ToolName != "Edit main.go" || ev.SessionID != "test-session-id" {
				t.Fatalf("permission event = %+v", ev)
			}
			s.permMu.Lock()
			_, pending := s.permByID[ev.RequestID]
			s.permMu.Unlock()
			if !pending {
				t.Fatalf("request %s not kept for the reply", ev.RequestID)
			}
			return
		case <-timeout:
			t.Fatal("no EventPermissionRequest for session/request_permission")
		}
	}
}
