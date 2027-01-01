package core

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A /new that lands while a message waits for the gate drops the record that message was routed to.
// The turn must run on a session the manager still saves, not on the dropped one.
func TestMessageHeldAtGateDuringNewRunsOnStoredSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &resultAgent{session: newResultAgentSession("answer")}, []Platform{p}, path, LangEnglish)
	defer e.Stop()
	const key = "test:c1:u1"
	old := e.sessions.GetOrCreateActive(key)
	var reset sync.Once
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reset.Do(func() { e.startFreshSession(e.sessions, key, key, "", "") })
		fmt.Fprint(w, `{"action":"reply"}`)
	}))
	defer gate.Close()
	e.SetGate(gate.URL+"/decide", 2000, "reply")
	e.SetGateBurstWindow(1)

	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "test", MessageID: "1", UserID: "u1", UserName: "user",
		Content: "hello", Mentioned: true, ReplyCtx: "ctx"})

	stored := func() bool {
		for _, s := range NewSessionManager(path).ListSessions(key) {
			for _, h := range s.GetHistory(0) {
				if h.Role == "assistant" && h.Content == "answer" {
					return true
				}
			}
		}
		return false
	}
	deadline := time.Now().Add(5 * time.Second)
	for !stored() {
		if time.Now().After(deadline) {
			t.Fatalf("turn not in the store: old record kept=%v, old history=%d entries", e.sessions.FindByID(old.ID) != nil, old.HistoryLen())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
