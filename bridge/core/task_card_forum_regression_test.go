package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #2181 regression tests for forum-backed workspace task cards and thread fallback.
func TestTaskCardForumRestoresWorkspaceBoardLinkAndKeepsChatSeparate(t *testing.T) {
	e, plat, dir := forumRoutingEngine(t)
	plat.posts["th1"] = &fakeForumPost{title: "#2181 工作区任务卡", tag: TaskForumTagRunning}
	bound := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	writeTaskBoard(t, dir, team.TaskBoardFile,
		`{"id":2181,"what":"工作区任务卡","status":"在做","chat":"discord:111","ws":"discord:222","bound":"`+bound+`","post":"https://discord.com/channels/g/th1"}`+"\n")

	progress, err := NewPublicProgress(t.TempDir(), e.name, []Platform{plat})
	if err != nil {
		t.Fatal(err)
	}
	progress.resolveThread = e.resolveTaskThread
	progress.workspaceChat = func(s string) bool { return s == "discord:222" }
	e.publicProgress = progress
	e.workspaceChatForTest = func(s string) bool { return s == "discord:222" }

	// Chat channels remain rejected even when task forum routing is enabled.
	chatRun := progress.begin(plat, "discord:111", LangChinese, nil)
	if _, err := progress.Report(PublicProgressRequest{Project: e.name, SessionKey: "discord:111", Run: chatRun, Seq: 1, Kind: "start", Title: "群聊禁止任务卡", Summary: "不应发卡"}); !errors.Is(err, errCardOutsideWorkspace) {
		t.Fatalf("chat channel Report err = %v, want errCardOutsideWorkspace", err)
	}

	wsRun := progress.begin(plat, "discord:222", LangChinese, nil)
	id, err := progress.Report(PublicProgressRequest{Project: e.name, SessionKey: "discord:222", Run: wsRun, Seq: 1, Kind: "start", Title: "工作区任务卡", Summary: "已接手"})
	if err != nil {
		t.Fatal(err)
	}
	progress.Flush(context.Background())

	task, ok := progress.Task(id)
	if !ok {
		t.Fatal("workspace task not recorded")
	}
	if !task.ForumPost || task.MessageID == "" || task.ThreadID != "th1" || !strings.HasSuffix(task.CardURL, "/"+task.ChannelID+"/"+task.MessageID) {
		t.Fatalf("unexpected forum-backed workspace card: %+v", task)
	}

	links := progress.taskLinks()
	if len(links) != 1 || links[0].URL != task.CardURL || links[0].ThreadURL != "https://discord.com/channels/g/th1" {
		t.Fatalf("workspace taskLinks = %+v, want workspace CardURL and forum ThreadURL", links)
	}
	if plat.cards != 1 || plat.legacyThreads != 0 {
		t.Fatalf("plat cards=%d legacyThreads=%d, want 1 workspace card and 0 legacy threads", plat.cards, plat.legacyThreads)
	}
	idxText, ok := renderTeamTaskIndex([]teamFile{{Project: e.name, Tasks: links}}, "discord:222", LangChinese)
	if !ok || !strings.Contains(idxText, task.CardURL) {
		t.Fatalf("workspace pinned index missing task card link: ok=%v text=%q", ok, idxText)
	}

	// Chat channel pinned 📋 任务表 still prefers the forum post URL (it.Post).
	items := readTeamTaskBoard(dir)
	if len(items) != 1 {
		t.Fatalf("board items = %+v", items)
	}
	if got := teamTaskTableRowURL(items[0], &links[0]); got != "https://discord.com/channels/g/th1" {
		t.Fatalf("teamTaskTableRowURL = %q, want forum post link untouched", got)
	}
}

func TestOutputThreadTaskFallsBackAfterSessionResetAndBeforeAutoStart(t *testing.T) {
	e, plat, dir := forumRoutingEngine(t)
	bound := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)
	writeTaskBoard(t, dir, team.TaskBoardFile,
		`{"id":2181,"what":"恢复任务帖同步","status":"在做","chat":"discord:111","ws":"discord:222","bound":"`+bound+`"}`+"\n")

	progress, err := NewPublicProgress(t.TempDir(), e.name, []Platform{plat})
	if err != nil {
		t.Fatal(err)
	}
	progress.resolveThread = e.resolveTaskThread
	e.publicProgress = progress
	e.workspaceChatForTest = func(s string) bool { return s == "discord:222" }
	ctx := context.Background()

	// Pre-autoStart / ws-forward turn (no publicProgress task card created yet): falls back to board forum post.
	preTask := e.outputThreadTask(ctx, "discord:222")
	if preTask == nil || !preTask.ForumPost || preTask.ThreadID != "th1" {
		t.Fatalf("pre-autoStart outputThreadTask = %+v, want forum post th1", preTask)
	}

	// Non-workspace chat or unbound workspace must not match.
	if got := e.outputThreadTask(ctx, "discord:111"); got != nil {
		t.Fatalf("chat channel outputThreadTask = %+v, want nil", got)
	}
	if got := e.outputThreadTask(ctx, "discord:333"); got != nil {
		t.Fatalf("unbound workspace outputThreadTask = %+v, want nil", got)
	}

	// Simulate an existing publicProgress card followed by a session reset (session.CreatedAt > task.CreatedAt).
	run := progress.begin(plat, "discord:222", LangChinese, nil)
	id, err := progress.Report(PublicProgressRequest{Project: e.name, SessionKey: "discord:222", Run: run, Seq: 1, Kind: "start", Title: "恢复任务帖同步", Summary: "开始"})
	if err != nil {
		t.Fatal(err)
	}
	progress.Flush(ctx)
	e.sessions.GetOrCreateActive("discord:222").CreatedAt = time.Now().UTC().Add(time.Minute)
	if got := e.sessionTask("discord:222"); got != nil {
		t.Fatalf("expected raw sessionTask nil after reset, got %+v", got)
	}
	afterReset := e.outputThreadTask(ctx, "discord:222")
	if afterReset == nil || afterReset.ID != id || !afterReset.ForumPost || afterReset.ThreadID != "th1" {
		t.Fatalf("outputThreadTask after session reset = %+v, want task %s on th1", afterReset, id)
	}
}
