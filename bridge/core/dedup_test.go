package core

import (
	"testing"
	"time"
)

func TestMessageDedup_Basic(t *testing.T) {
	var d MessageDedup
	if d.IsDuplicate("msg-1") {
		t.Error("first call should not be duplicate")
	}
	if !d.IsDuplicate("msg-1") {
		t.Error("second call should be duplicate")
	}
	if d.IsDuplicate("msg-2") {
		t.Error("different ID should not be duplicate")
	}
}

func TestMessageDedup_EmptyID(t *testing.T) {
	var d MessageDedup
	if d.IsDuplicate("") {
		t.Error("empty ID should never be duplicate")
	}
	if d.IsDuplicate("") {
		t.Error("empty ID should never be duplicate on second call")
	}
}

func TestMessageDedup_Concurrent(t *testing.T) {
	var d MessageDedup
	done := make(chan struct{})
	for i := 0; i < 100; i++ {
		go func(id string) {
			d.IsDuplicate(id)
			done <- struct{}{}
		}("msg-" + string(rune('a'+i%26)))
	}
	for i := 0; i < 100; i++ {
		<-done
	}
}

func TestIsOldMessage(t *testing.T) {
	if IsOldMessage(time.Now()) {
		t.Error("current time should not be considered old")
	}
	if IsOldMessage(time.Now().Add(1 * time.Minute)) {
		t.Error("future time should not be considered old")
	}
	if !IsOldMessage(StartTime.Add(-10 * time.Second)) {
		t.Error("message 10s before startup should be old")
	}
	if IsOldMessage(StartTime.Add(-1 * time.Second)) {
		t.Error("message 1s before startup should be within grace period")
	}
}

func TestMessageDedup_SecretaryWindow(t *testing.T) {
	e := NewEngine("lead", &stubAgent{}, nil, "", LangChinese)
	defer e.Stop()
	e.SetTeam(t.TempDir(), "lead", true)
	msg := &Message{SessionKey: "test:main", MessageID: "retry", Content: "进度如何", Mentioned: true}
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: msg.SessionKey},
		teamTaskBoardItem{ID: 2, Chat: msg.SessionKey},
		teamTaskBoardItem{ID: 3, Chat: msg.SessionKey})
	session := e.sessions.GetOrCreateActive(msg.SessionKey)
	for _, age := range []time.Duration{59 * time.Second, 61 * time.Second, 119 * time.Second, 121 * time.Second} {
		at := time.Now().Add(-age)
		platform := MessageDedup{seen: map[string]time.Time{msg.MessageID: at}}
		if got := platform.Seen(msg.MessageID); got != (age < time.Minute) {
			t.Errorf("platform lookup after %v: seen=%v", age, got)
		}
		platform.seen[msg.MessageID] = at // Seen also expires old entries.
		if got := platform.IsDuplicate(msg.MessageID); got != (age < time.Minute) {
			t.Errorf("platform retry after %v: duplicate=%v", age, got)
		}
		front := &e.heard().secretary
		front.seen.seen = map[string]time.Time{msg.SessionKey + "\x00" + msg.MessageID: at}
		want := secretaryDuplicate
		if age > 2*time.Minute {
			want = secretaryReply
		}
		if action, _ := secretaryRoute(e, msg, session, nil); action != want {
			t.Errorf("secretary retry after %v: action=%d, want %d", age, action, want)
		}
	}
}
