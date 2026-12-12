package core

import (
	"errors"
	"log/slog"
)

// workspaceTurnRefused is the one check every turn that a program (timer, handoff wake, cron,
// restart resume) starts in a workspace channel passes, both a fresh turn (processInteractiveMessage)
// and a message queued behind a running one (drainPendingMessages): a workspace works only on
// the task it holds now (dispatched or working there, team_workspaces.json tasks). "" = may run.
//
// 11-29 #2137: #2132 was handed back from 工作区10 at 13:55:03 (held for the lead). A forwarded
// message queued there at 13:49 still ran at 13:55:20, so 工作区10 kept working while the lead's
// 打回 sent the task to 工作区8 and then 工作区12; after the 14:11 restart the turn journal resumed
// 工作区10's turn in the freed workspace, and it posted a sample to the chat channel with no
// acceptance. Timers already checked the task when they fired (deliverToTask, #928, #2098); the
// queue and the resume did not, so the task was held by three workspaces at once. A person writing
// in a workspace channel is not refused.
//
// 12-01 #2216 follow-up: 工作区8 handed #2216 back at 07:51:49 and was released to the pool at
// 07:52:17; a teammate's post there at 07:52:39 carried @鲸鱼娘 and woke a fresh session that had
// nothing to do but read a report the workspace had already sent. The lead's own forward already refuses to
// go into a handed-back workspace (「工作区会话已清空…话发过去没人接」); a teammate's post is not a
// person writing, so it takes the same check.
func workspaceTurnRefused(e *Engine, chat, trigger string, fromBot bool) string {
	if (trigger == TurnTriggerUser && !fromBot) || !workspaceHoldsNoTask(e, chat) {
		return ""
	}
	slog.Info("workspace turn: refused, the workspace holds no task in work", "workspace", chat, "trigger", trigger, "from_bot", fromBot)
	return "workspace holds no task in work"
}

// workspaceHoldsNoTask: chat is a workspace whose last handoff was a task-board task with a state
// record, and no task
// is dispatched or working there now. Two cases still hold it: a workspace handed work with no
// board task (an install with no task board) has no task record to hold to; and the turn that
// paused or asked its task (th ask) is still running there, which is that task's session
// (deliverToTask sends the task's own wakes to it). A task handed back (returned, failed, closed)
// is the lead's, even while the handing-back turn is still running.
func workspaceHoldsNoTask(e *Engine, chat string) bool {
	if e == nil || e.dataDir == "" || chat == "" {
		return false
	}
	key := teamChatKey(chat)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		return false // an unreadable state refuses nothing: teamTaskTurnStarted logs it
	}
	hs := st.Handoffs[key]
	if len(hs) == 0 || hs[len(hs)-1].Board <= 0 {
		teamWorkspaceStore.mu.Unlock()
		return false
	}
	for _, t := range st.Tasks {
		if teamTaskInWork(t.State) && t.WS == key {
			teamWorkspaceStore.mu.Unlock()
			return false
		}
	}
	last, recorded := st.Tasks[hs[len(hs)-1].Board]
	teamWorkspaceStore.mu.Unlock()
	if !recorded {
		return false // a handoff whose task has no state record (written before #699) has nothing to hold to
	}
	if (last.State == TeamTaskPaused || last.State == TeamTaskAsking) && teamTurnOfTask(key, last.ID) {
		return false
	}
	return true
}

// dropWorkspaceRefusedLocked takes the program messages queued in a workspace that holds no task
// (noTask, from workspaceHoldsNoTask before state.mu was taken) out of the queue, for the drain
// and the chained next turn alike. Caller holds state.mu.
func dropWorkspaceRefusedLocked(e *Engine, state *interactiveState, sessionKey string, noTask bool) {
	if !noTask {
		return
	}
	kept := state.pendingMessages[:0]
	for _, q := range state.pendingMessages {
		if trigger := queuedTurnTrigger(&q); trigger != TurnTriggerUser {
			slog.Info("workspace turn: queued message dropped, the workspace holds no task in work", "workspace", sessionKey, "trigger", trigger)
			settleWakeReturn(q.wakeID, "", errWorkspaceHoldsNoTask)
			e.journalTurnEnd(q.resumedFrom, outcomeStopped(outcomeReasonWorkspaceNoTask))
			continue
		}
		kept = append(kept, q)
	}
	state.pendingMessages = kept
}

var errWorkspaceHoldsNoTask = errors.New("workspace holds no task in work")

// workspaceProductProblem: why a send from workspace session from, carrying images, files, audio,
// video or speech (media), may not go to target ("" when it may). A workspace's work reaches a
// chat channel only through acceptance: th back hands it to the chat's lead, whose th ok posts it
// (user, 11-29: 「为什么你知道还验收」). Text may still go (the 「我理解做完是这样」 line), and
// so may media to the workspace itself or the task's thread.
//
// Before, the bridge moved a workspace's attachments sent without -s to the owning chat on its own
// (#1154), and the old hand-back script told a refused report 「聊天频道里直接跟用户说就行」. 11-29 #2137: 工作区10, its
// task already handed back, was refused by it, then sent its new-song sample with
// `send -s <chat> --file` and it reached the user unaccepted.
func workspaceProductProblem(e *Engine, from, target string, media bool) string {
	if !media || from == "" || target == "" || !e.isTeamWorkspaceChat(from) {
		return ""
	}
	if teamChatKey(from) == teamChatKey(target) || e.isTeamWorkspaceChat(target) || !e.isTeamChat(target) {
		return ""
	}
	slog.Warn("send: refused, a workspace's media goes to a chat channel only through acceptance", "from", from, "target", target)
	return "not sent: 工作区的图、文件、音视频只能经主角色验收进聊天频道，不能直接发。" +
		"成品用 th back 交回（交回里写的成品路径会随交回带上）；主角色验过会发给用户。" +
		"这件活已不在本工作区（交回过、被打回给了别的工作区）时，停手，不再发。"
}
