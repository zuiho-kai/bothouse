package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

// threadCardPlatform is a card platform whose tasks have a thread to post into.
type threadCardPlatform struct{ *cleaningCardPlatform }

func (p threadCardPlatform) TaskThreadReplyCtx(t *Task) (any, bool) {
	if t == nil || t.ThreadID == "" {
		return nil, false
	}
	return "thread:" + t.ThreadID, true
}

// User 11-25: a forum post shows its card on top and the workspace's steps and posts below it;
// user 11-30: the workspace keeps its own card.
func TestForumPostGetsWorkspaceSteps(t *testing.T) {
	p := threadCardPlatform{newCleaningCardPlatform()}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	e.workspaceChatForTest = func(s string) bool { return s == "discord:222" }
	e.sessions.GetOrCreateActive("discord:222")
	task := &Task{ID: "t1", SessionKey: "discord:222", ThreadID: "post1", ForumPost: true, CreatedAt: time.Now()}
	e.publicProgress = &PublicProgress{records: map[string]*publicRun{"t1": {record: progressRecord{Task: task}}}}

	find := e.taskThreadProgressContext(context.Background(), p, "discord:222", nil)
	if find == nil {
		t.Fatal("no thread lookup for a workspace")
	}
	w := newCompactProgressWriter(context.Background(), p, "ws", "cc", LangChinese, nil)
	w.Append("🔧 Bash")
	w.mirrorFor = find
	w.Append("🔧 Read")
	if w.mirror == nil || w.moved || len(p.deleted) != 0 {
		t.Fatalf("mirror=%v moved=%v deleted=%d: the post gets a copy, the workspace keeps its card", w.mirror != nil, w.moved, len(p.deleted))
	}

	before := len(p.getSent())
	e.taskPoster().post(e.ctx, p, "discord:222", taskPostStage, "我理解做完是这样：……")
	if len(p.getSent()) != before+1 {
		t.Fatalf("sent %d, want the workspace's post copied into the forum post", len(p.getSent())-before)
	}
}

// #2099 (user 11-27 「他那帖子那边也没中间过程啊」): the agent's own words reach the post as
// messages under its card, and the turn's answer too — once, even when it is also the last note.
func TestForumPostGetsStageNotes(t *testing.T) {
	p := threadCardPlatform{newCleaningCardPlatform()}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	e.workspaceChatForTest = func(s string) bool { return s == "discord:223" }
	e.sessions.GetOrCreateActive("discord:223")
	task := &Task{ID: "t2", SessionKey: "discord:223", ThreadID: "post2", ForumPost: true, CreatedAt: time.Now()}
	e.publicProgress = &PublicProgress{records: map[string]*publicRun{"t2": {record: progressRecord{Task: task}}}}

	w := newCompactProgressWriter(context.Background(), p, "ws", "cc", LangChinese, nil)
	w.mirrorFor = e.taskThreadProgressContext(context.Background(), p, "discord:223", nil)
	w.AppendEvent(ProgressEntryToolUse, "ls", "Bash", "ls")
	before := len(p.getSent())
	w.Append("PR 已开，在等测试")
	if got := len(p.getSent()) - before; got != 1 {
		t.Fatalf("sent %d, want the stage note posted into the forum post once", got)
	}
	e.taskPoster().post(e.ctx, p, "discord:223", taskPostStage, "PR 已开，在等测试")
	if got := len(p.getSent()) - before; got != 1 {
		t.Fatalf("sent %d: the same text reaching the post twice must be posted once", got)
	}
}

// #2133 (user 11-29 「帖子里面还是那个显示正在等多少秒……这个不是修了吗？」): the wait line is
// drawn on the workspace card, which hands it to the post's copy — the writer with onNote. Over
// the production shape (card + thread mirror) the ticking line must never become a post message,
// while a real stage note still does. #2121's test set onNote on a lone writer and missed this.
func TestForumPostWaitLineNotPosted(t *testing.T) {
	p := threadCardPlatform{newCleaningCardPlatform()}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	e.workspaceChatForTest = func(s string) bool { return s == "discord:224" }
	e.sessions.GetOrCreateActive("discord:224")
	task := &Task{ID: "t3", SessionKey: "discord:224", ThreadID: "post3", ForumPost: true, CreatedAt: time.Now()}
	e.publicProgress = &PublicProgress{records: map[string]*publicRun{"t3": {record: progressRecord{Task: task}}}}

	w := newCompactProgressWriter(context.Background(), p, "ws", "cc", LangChinese, nil)
	w.mirrorFor = e.taskThreadProgressContext(context.Background(), p, "discord:224", nil)
	w.AppendEvent(ProgressEntryToolUse, "ls", "Bash", "ls")
	before := len(p.getSent())
	for _, s := range []string{"在等模型 24 秒", "在等模型 26 秒", "接口无响应，重试中（第 1 次，已等 30 秒）", "等子 agent：查日志 — Bash"} {
		w.ShowSubAgentWait(s)
	}
	w.ClearSubAgentWait()
	if got := len(p.getSent()) - before; got != 0 {
		t.Fatalf("sent %d new messages into the post for the wait line, want 0: %q", got, p.getSent()[before:])
	}
	w.Append("PR 已开，在等测试")
	if got := len(p.getSent()) - before; got != 1 {
		t.Fatalf("sent %d, want the stage note posted once", got)
	}
	if n := strings.Count(strings.Join(w.mirror.entries, "\n"), "在等模型"); n != 0 {
		t.Fatalf("thread card still lists %d wait lines after clear", n)
	}
}
