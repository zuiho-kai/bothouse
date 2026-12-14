package cloudweb

import "testing"

// #3212: two web channels on one member. The answer belongs to the channel whose message started the turn
// (session key); a reply context left over from the other channel must not post it there.
func TestAnswerToItsChannel(t *testing.T) {
	p := &Platform{name: "cloud_web"}
	for _, tc := range []struct {
		name    string
		rc      replyContext
		wantCtx string
	}{
		{"the reply context already names the asking channel", replyContext{SessionKey: "cloud_web:room-1", ReplyCtx: "room-1"}, "room-1"},
		{"a reply context from another channel is replaced", replyContext{SessionKey: "cloud_web:room-1", ReplyCtx: "room-3"}, "room-1"},
		{"one member per channel (key carries the user) still answers its room", replyContext{SessionKey: "cloud_web:room-3:u5", ReplyCtx: "room-1"}, "room-3"},
		{"a query on the reply context is kept out of the comparison", replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2?x=1"}, "room-2?x=1"},
		{"another platform's key is left alone", replyContext{SessionKey: "discord:1", ReplyCtx: "room-3"}, "room-3"},
		{"an empty reply context falls back to nothing to compare", replyContext{SessionKey: "cloud_web:room-1"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.answerToItsChannel(tc.rc); got.ReplyCtx != tc.wantCtx {
				t.Fatalf("reply_ctx = %q, want %q", got.ReplyCtx, tc.wantCtx)
			}
		})
	}
}
