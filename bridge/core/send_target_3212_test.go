package core

import (
	"strings"
	"testing"
)

// #3212: two web channels live at once. A send that names no --session used to take whichever state the Go
// map handed out first, so an answer or notice could land in the other channel. It must be refused instead.
func TestSendTargetRefusesTwoLiveChannels(t *testing.T) {
	e := &Engine{interactiveStates: map[string]*interactiveState{
		"cloud_web:room-1": {replyCtx: "room-1"},
		"cloud_web:room-3": {replyCtx: "room-3"},
	}}
	// Go randomises map order per iteration: repeat, so "it happened to pick room-1" cannot pass by luck.
	for i := 0; i < 20; i++ {
		if _, err := e.resolveSendTarget("", false); err == nil || !strings.Contains(err.Error(), "must specify --session") {
			t.Fatalf("resolveSendTarget guessed a channel: %v", err)
		}
		if _, _, _, err := e.resolveOutboundSessionTarget("", false); err == nil || !strings.Contains(err.Error(), "must specify --session") {
			t.Fatalf("resolveOutboundSessionTarget guessed a channel: %v", err)
		}
	}
	// Naming the channel still works (the state is found, there is just no platform to send through here).
	if _, _, _, err := e.resolveOutboundSessionTarget("cloud_web:room-1", false); err == nil || strings.Contains(err.Error(), "must specify --session") {
		t.Fatalf("a named channel must not be refused as ambiguous: %v", err)
	}
}
