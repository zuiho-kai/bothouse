package core

import (
	"fmt"
	"log/slog"
	"strings"
)

// A `send --cross-channel` relay wakes the lead of the chat it went to (#2526, 12-07).
//
// A chat's lead may not touch another chat's task (board.py refuse_foreign, the user's 11-16
// isolation); the way across is to relay the user's words into that chat. Before, the relay only
// posted a message: nothing ran a turn of that chat's lead, so on 12-07 the user's 19:22 「其他进展
// 报告都暂停」 sat in the other chat 19 minutes until its lead woke for something else. Now the
// relay also queues one silent turn of that chat's lead, through the same door a workspace
// handback wakes its dispatcher by (leadAutowake → queueChatLeadTurn: held while the user is
// talking there). The isolation is unchanged: the woken lead acts in its own chat on its own task.

// crossChannelWake: wakes the lead of target's chat after a cross-channel send from from.
// Not for a send into the caller's own chat or into a workspace (a workspace has its own way back).
func (e *Engine) crossChannelWake(from, target, msg string) bool {
	if e == nil || from == "" || target == "" || strings.TrimSpace(msg) == "" {
		return false
	}
	tchat, fchat := teamChatKey(target), teamChatKey(from)
	if tchat == fchat || e.isWorkspaceKey(tchat) {
		return false
	}
	ok := leadAutowake(e, tchat, "跨频道转告 "+fchat, crossChannelLeadPrompt(fchat, msg), 0)
	slog.Info("send: cross-channel relay, target lead woken", "from", fchat, "to", tchat, "queued", ok)
	return ok
}

func crossChannelLeadPrompt(fromChat, msg string) string {
	plat, id, _ := strings.Cut(fromChat, ":")
	return fmt.Sprintf("[跨频道转告] 频道 %s 刚往本频道转告了下面这条（已贴在本频道，用户看得到，不要再贴一遍）。"+
		"这是要本频道的你接着处理的事：照里面的用户原话处理本频道的活，做了什么在本频道说一句；不用回转告的频道。\n\n%s\n",
		channelLabel(plat, id), msg)
}
