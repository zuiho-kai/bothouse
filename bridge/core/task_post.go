package core

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// taskPoster is the one way into a task's post (its card's thread, or its board item's forum
// post). Every path that puts something there — the progress card's notes, a th back stage
// result, the turn's reply, [ask], [report] — goes through it, and it alone decides what is
// posted (user 11-29 「统一抽象出来一个类，专门去管这个东西，不要每次都乱改……同一个拦截位」).
// TestTaskPostOnlyThroughPoster keeps other files from sending there directly.
//
// Why: the card's thread copy (e3d2e4d88 11-27) posted every Info line, and the wait line is
// redrawn every 2s, so 「在等模型 24 秒」「26 秒」… became one message each. #2121 unhooked the
// copy at one call site, on the wrong writer (the workspace card, not the thread copy that
// holds it), and its test had no thread copy, so it passed while the posts went on (#2133).
type taskPoster struct{ e *Engine }

type workspaceTurnClaimKey struct{}

// taskPostKind is what a line is to the task post.
type taskPostKind int

const (
	// taskPostStage is written once: a stage note, a th back result, a reply, [ask], [report].
	taskPostStage taskPostKind = iota + 1
	// taskPostLive is state redrawn in place on the card (the 「在等模型 N 秒」 / 「等子 agent」
	// / retry line): it stays on the card and is never a message in the post.
	taskPostLive
)

func (e *Engine) taskPoster() taskPoster { return taskPoster{e} }

// admits is the gate: only what is written once reaches the post.
func (taskPoster) admits(kind taskPostKind, text string) bool {
	return kind == taskPostStage && strings.TrimSpace(text) != ""
}

// post puts text into the thread of the task card session is on. Best effort: a failure is
// only logged (user 10-30 「我点开这个任务子频道可以看到他具体在干什么东西」).
func (tp taskPoster) post(ctx context.Context, p Platform, session string, kind taskPostKind, text string) {
	e := tp.e
	text = strings.TrimSpace(text)
	if !tp.admits(kind, text) {
		return
	}
	claim, bound := ctx.Value(workspaceTurnClaimKey{}).(string)
	var facts []stageFact
	if e.progressOn.Load() {
		facts = workspaceFacts(text)
	}
	if bound || len(facts) != 0 {
		claims := e.workspaceOpenHandoffs(session)
		if bound && len(claims) > 0 && (len(claims) != 1 || teamHandoffID(claims[0]) != claim) {
			return
		}
		if len(claims) == 1 && len(facts) != 0 {
			queueWorkspaceFacts(e, p, teamChatKey(session), claims[0], facts, time.Now())
		}
	}
	target, ok := p.(TaskThreadTarget)
	if !ok || e.publicProgress == nil || !e.isTeamWorkspaceChat(session) {
		return
	}
	t := e.outputThreadTask(ctx, session)
	if t == nil {
		return
	}
	if !noteThreadPost(t.ThreadID, text) {
		return // already there: the narration a turn ends with is also its final reply
	}
	rc, ok := target.TaskThreadReplyCtx(t)
	if !ok {
		return
	}
	for _, c := range SplitMessageCodeFenceAware(text, maxPlatformMessageLen) {
		if err := e.sendRenderedWithContext(ctx, p, rc, c); err != nil {
			slog.Warn("task thread: copy failed", "session", session, "task_id", t.ID, "thread", t.ThreadID, "error", err)
			return
		}
	}
	noteTaskPost(teamChatKey(session), text) // #2524: the progress line's 「任务帖最新一条」
	slog.Info("task thread: workspace post copied", "session", session, "task_id", t.ID, "thread", t.ThreadID)
}

// postBoard puts a workspace's [report]/[ask] into board item hid's forum post.
func (tp taskPoster) postBoard(hid int, text string) {
	if !tp.admits(taskPostStage, text) {
		return
	}
	noteTaskPost(taskPostBoardKey(hid), text)
	tp.e.sendTaskForumNode(hid, text)
}
