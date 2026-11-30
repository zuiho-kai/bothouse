package discord

import (
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/core/model"
)

var _ core.TaskThreadTarget = (*Platform)(nil)

// TaskThreadReplyCtx implements core.TaskThreadTarget: the card's thread is a channel. Its
// progress card opens on the detailed view, so the steps show from the first one (user 11-30
// 「为什么工作区不是从一开始的……就从最最后的那个开始」; #2099 had started it folded).
func (p *Platform) TaskThreadReplyCtx(t *model.Task) (any, bool) {
	if t == nil || t.ThreadID == "" || t.ThreadID == t.ChannelID || t.ThreadArchivedAt != nil {
		return nil, false
	}
	p.cardViews.startDetail(t.ThreadID)
	return replyContext{channelID: t.ThreadID, threadID: t.ThreadID}, true
}

var _ core.DetailedCardStarter = (*Platform)(nil)

// StartCardsDetailed implements core.DetailedCardStarter: a workspace's progress cards open on
// the detailed view unless the user chose another there (core workspace_display.go).
func (p *Platform) StartCardsDetailed(rctx any) {
	switch rc := rctx.(type) {
	case replyContext:
		p.cardViews.startDetail(rc.targetChannelID())
	case *interactionReplyCtx:
		p.cardViews.startDetail(rc.channelID)
	}
}
