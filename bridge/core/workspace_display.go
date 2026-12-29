package core

import (
	"strings"
)

// Workspace display rule — the one place that says which output of a workspace turn shows
// where. Every CLI (Claude Code, Codex, Gemini, DSH, …) goes through it; platforms follow it as
// far as they can (a platform without task threads only has the workspace side).
//
//   - The agent's own words (the text between steps and the final reply) are the turn's normal
//     output: each goes to the workspace as a message, as in the CLI's terminal, and a copy
//     to the task post.
//   - The details the terminal folds away (tool calls, results, thinking; what Claude Code
//     shows with Ctrl+O) go to the progress card only.
//   - The workspace keeps its progress card: no move into the task post, no removal at a
//     NO_REPLY end. The task post gets a copy of the card.
//   - The card opens on its detailed view, so the steps show from the first one; a view the
//     user chose for the channel still wins.
//
// User 11-30 「每一轮都会显示你claude code会预期输出的东西，其他的cli 也是一样」「只是那些修改
// 细节什么的进到那个压缩卡里面，它正常它输出它不是就直接输出出去就可以了……以前那种-o的才
// 会显示的读到压缩卡里面去」「我任务卡也没了」. Replaces the 10-30 move of the card into the
// task thread (2c519c174), the 11-07 removal of the card at NO_REPLY in a workspace (899d496b8)
// and the narration-into-card of the card style in a workspace.

// workspaceDisplay reports whether session's turns follow the workspace display rule.
func workspaceDisplay(e *Engine, session string) bool {
	if e == nil || session == "" {
		return false
	}
	if e.isTeamWorkspaceChat(session) {
		return true
	}
	// A workspace channel the platform resolver already knows (before its state record
	// loads) still follows the workspace display rule: its report keeps its text.
	if parent, ok := e.workspaceParent(sessionChannel(session)); ok && parent != "" {
		return true
	}
	return false
}

// DetailedCardStarter is an optional platform capability: progress cards started for
// replyCtx open on their detailed view unless the user chose another view there.
type DetailedCardStarter interface {
	StartCardsDetailed(replyCtx any)
}

func startCardsDetailed(p Platform, replyCtx any) {
	if s, ok := p.(DetailedCardStarter); ok {
		s.StartCardsDetailed(replyCtx)
	}
}

// flushWorkspaceNarration sends the open text segment of a workspace turn as a message of its
// own (the preview already showing it is kept) and copies it into the task post. It returns
// false when committing the preview failed and the turn must stop.
func flushWorkspaceNarration(e *Engine, turn *interactiveTurn, p Platform) bool {
	if len(turn.textParts) <= turn.segmentStart {
		return true
	}
	segment := strings.TrimSpace(stripSilentReply(joinReplyParts(turn.textParts[turn.segmentStart:])))
	if turn.sp.canPreview() {
		if !turn.freezePreview() {
			return false
		}
		turn.sp.detachPreview()
	} else if segment != "" {
		turn.sendReplySegment(p, turn.replyCtx, segment)
	}
	if segment != "" {
		e.taskPoster().post(turn.outputCtx, p, turn.sessionKey, taskPostStage, segment)
	}
	turn.segmentStart = len(turn.textParts)
	turn.silentHold = false
	return true
}
