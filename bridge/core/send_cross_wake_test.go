package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #2526: a `send --cross-channel` relay wakes the lead of the chat it went to; a plain send, a send
// into the caller's own chat and a failed send do not.
func TestCrossChannelSendWakesTargetLead(t *testing.T) {
	calls := captureLeadAutowake(t)
	p := &stubMediaPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	engine := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	engine.interactiveStates["test:b:u1"] = &interactiveState{platform: p, replyCtx: "ctx-b"}
	engine.interactiveStates["test:a:u1"] = &interactiveState{platform: p, replyCtx: "ctx-a"}
	api := &APIServer{engines: map[string]*Engine{"test": engine}}
	send := func(from, to string, cross bool) int {
		body, _ := json.Marshal(SendRequest{Project: "test", FromSession: from, SessionKey: to, Message: "用户原话：其他进展报告都暂停", CrossChannel: cross})
		rec := httptest.NewRecorder()
		api.handleSend(rec, httptest.NewRequest(http.MethodPost, "/send", bytes.NewReader(body)))
		return rec.Code
	}

	if code := send("test:a:u1", "test:b:u1", false); code != http.StatusOK || len(*calls) != 0 {
		t.Fatalf("plain send: code %d, wakes %d; want 200 and no wake", code, len(*calls))
	}
	if code := send("test:b:u1", "test:b:u1", true); code != http.StatusOK || len(*calls) != 0 {
		t.Fatalf("own chat: code %d, wakes %d; want 200 and no wake", code, len(*calls))
	}
	if code := send("test:a:u1", "test:b:u1", true); code != http.StatusOK || len(*calls) != 1 {
		t.Fatalf("cross-channel: code %d, wakes %d; want 200 and one wake", code, len(*calls))
	}
	c := (*calls)[0]
	if c.chat != "test:b" || !strings.Contains(c.prompt, "其他进展报告都暂停") || !strings.Contains(c.prompt, "跨频道转告") {
		t.Fatalf("wake = %+v; want chat test:b with the relayed words", c)
	}
	if code := send("test:a:u1", "test:nobody:u1", true); code == http.StatusOK || len(*calls) != 1 {
		t.Fatalf("failed send: code %d, wakes %d; want an error and no new wake", code, len(*calls))
	}
}
