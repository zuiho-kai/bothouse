package core

import (
	"sync"
	"testing"
	"time"
)

// #2584: a panel page showing storage session s1 sends a follow-up after the
// same key moved to s2 (another tab ran /new or switched). The Bridge must
// refuse it on the submitting socket instead of routing it into s2, while a
// client that omits expected_session_id keeps today's active-session routing.
func TestBridge_StalePanelSendIsRejectedNotRoutedToActive(t *testing.T) {
	bs, wsURL := startTestBridge(t, "")
	bp := bs.NewPlatform("harbor")
	e := NewEngine("harbor", &stubAgent{}, []Platform{bp}, "", LangEnglish)
	sm := NewSessionManager("")
	e.sessions = sm
	bs.RegisterEngine("harbor", e, bp)

	var mu sync.Mutex
	var got []string
	bp.handler = func(p Platform, msg *Message) {
		mu.Lock()
		// What dispatchMessage does with an unguarded message: the key's active session.
		got = append(got, msg.Content+" -> "+sm.GetOrCreateActive(msg.SessionKey).ID)
		mu.Unlock()
	}

	const key = "web:web-admin:harbor"
	s1 := sm.GetOrCreateActive(key)
	s2 := sm.NewSession(key, "second") // s2 is now active; the old page still shows s1

	conn := dialWS(t, wsURL, nil)
	register(t, conn, "web", []string{"text"})

	mustWriteJSON(t, conn, map[string]any{
		"type": "message", "msg_id": "web-1", "session_key": key, "user_id": "web-admin",
		"content": "  follow-up for s1 \n", "reply_ctx": key, "project": "harbor",
		"expected_session_id": s1.ID,
	})
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		mu.Unlock()
		t.Fatalf("stale panel send was routed to the active session: %q", got)
	}
	mu.Unlock()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	frame := readMsg(t, conn)
	if frame["type"] != "session_changed" || frame["expected_session_id"] != s1.ID ||
		frame["active_session_id"] != s2.ID || frame["msg_id"] != "web-1" ||
		frame["draft"] != "  follow-up for s1 \n" {
		t.Fatalf("stale send: want session_changed with s1->s2 and the untouched draft, got %v", frame)
	}
	// Unguarded (older) client: unchanged, goes to whatever the key's active session is.
	mustWriteJSON(t, conn, map[string]any{
		"type": "message", "msg_id": "legacy-1", "session_key": key, "user_id": "web-admin",
		"content": "legacy", "reply_ctx": key, "project": "harbor",
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "legacy -> "+s2.ID {
		t.Fatalf("unguarded client must keep routing to the active session, got %q", got)
	}
}
