package feishu

import (
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.DetailedCardStarter = (*Platform)(nil)

// detailedChats: chats whose progress cards open with the 细节 panel expanded (workspaces,
// core workspace_display.go; user 11-30 「为什么工作区不是从一开始的……就从最最后的那个开始」).
var detailedChats sync.Map // chat ID -> struct{}

// StartCardsDetailed implements core.DetailedCardStarter.
func (p *Platform) StartCardsDetailed(rctx any) {
	if rc, ok := rctx.(replyContext); ok && rc.chatID != "" {
		detailedChats.Store(rc.chatID, struct{}{})
	}
}

func (p *Platform) cardsDetailed(chatID string) bool {
	_, ok := detailedChats.Load(chatID)
	return ok
}
