package discord

import "testing"

// User 11-30 「为什么工作区不是从一开始的……就从最最后的那个开始」: a workspace's cards and its task
// post's cards open on 细节 (every step from the first); a view the user chose there still wins.
func TestWorkspaceCardsStartDetailed(t *testing.T) {
	p := &Platform{}
	p.StartCardsDetailed(replyContext{channelID: "ws1"})
	if got := p.cardViews.startMode("ws1"); got != cardViewDetail {
		t.Fatalf("workspace start view = %q, want detail", got)
	}
	if got := p.cardViews.startMode("chat1"); got != cardViewDefault {
		t.Fatalf("chat channel start view = %q, want the default", got)
	}
	p.cardViews.prefs.modes["ws1"] = cardViewBrief // the user chose 简略 there
	if got := p.cardViews.startMode("ws1"); got != cardViewBrief {
		t.Fatalf("start view = %q, want the user's choice", got)
	}
	p.TaskThreadReplyCtx(nil)
}
