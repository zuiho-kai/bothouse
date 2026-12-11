package cloudweb

import "testing"

// A chat frame states the member's channel level; an absent field is a stated empty level (clears).
func TestHandleMessage_AccessField(t *testing.T) {
	p, _ := leadPlatform(t)
	m := inbound(t, p, `{"type":"message","msg_id":"a1","chat_id":"room-1","user_id":"user","content":"hi","chat_type":"group","access":"ask"}`)
	if m.Access == nil || *m.Access != "ask" {
		t.Fatalf("Access = %v, want ask", m.Access)
	}
	m = inbound(t, p, `{"type":"message","msg_id":"a2","chat_id":"room-1","user_id":"user","content":"hi","chat_type":"group"}`)
	if m.Access == nil || *m.Access != "" {
		t.Fatalf("Access = %v, want stated empty", m.Access)
	}
}
