package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceStageEvidence3106(t *testing.T) {
	for input, want := range map[string]MsgKey{
		"甲组已查完清单，正在核对原始记录。":   MsgStagePrepared,
		"乙组已整理完样本，正在比对数量。":    MsgStagePrepared,
		"推了分支 debug：构建失败":     "",
		"后台在跑 构建失败复现":         "",
		"合并已完成，下一步做隔离验收":      MsgStageMerged,
		"初稿已保存到 /tmp/private": MsgStageDraft,
	} {
		if got := workspaceStage(input); got != want {
			t.Errorf("%q: got %q, want %q", input, got, want)
		}
	}
	if reworkStage("能定：已编译；还缺：实测截图；下一棒：补对照") != MsgStageRecheck || reworkStage("还缺：原文和七图对照") != MsgStageCompare {
		t.Fatal("rework must only describe missing evidence")
	}
}

func TestWorkspaceStageOwnerBatch3106(t *testing.T) {
	engine, platform := reportFixture(t)
	engine.SetTeam(t.TempDir(), "worker", true)
	engine.SetProactiveProgress(true)
	engine.markPlatformReady(platform)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	for index, workspace := range []string{"ws1", "ws2"} {
		exitBoardItemChat(t, engine, 31+index, "internal description", chat)
		if err := engine.ClaimTeamWorkspaceTask(chat, workspace, fmt.Sprintf("工作区%d", index+1), "", "work", 31+index); err != nil {
			t.Fatal(err)
		}
	}
	post := func(workspace, text string) {
		engine.taskPoster().post(engine.ctx, platform, "discord:"+workspace, taskPostStage, text)
	}
	post("ws1", "在做：Bash git status")
	post("ws2", "还没有合并成功")
	flushStages(group)
	if len(platform.sentTo(chat)) != 0 {
		t.Fatal("activity was described as a result")
	}
	for attempt := 0; attempt < 3; attempt++ {
		post("ws1", "合并已完成，内部路径 /tmp/private")
		post("ws2", "初稿已保存到 /tmp/private")
		flushStages(group)
	}
	posts := platform.sentTo(chat)
	if len(posts) != 1 || !strings.Contains(posts[0], "#31") || !strings.Contains(posts[0], "#32") || strings.Contains(posts[0], "private") {
		t.Fatalf("batch = %q", posts)
	}
	platform.failSends = 1
	post("ws1", "构建失败")
	flushStages(group)
	post("ws1", "构建失败")
	flushStages(group)
	if len(platform.sentTo(chat)) != 2 {
		t.Fatal("a failed send consumed the milestone")
	}
	post("ws1", "编译通过")
	writeReviewBoard(t, engine, teamTaskBoardItem{ID: 31, Chat: "discord:other"})
	flushStages(group)
	if len(platform.sentTo(chat)) != 2 || len(platform.sentTo("discord:other")) != 0 {
		t.Fatal("queued stage followed an ownership change")
	}
}

func TestWorkspaceStageReview3106(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "test", 46); err != nil {
		t.Fatal(err)
	}
	handoff := engine.workspaceOpenHandoffs(exitWSKey)[0]
	watch := newHandoffWatch(engine)
	now := handoff.At.Add(stageQuietAfter)
	watch.postChatProgress(platform, "discord:ws1", handoff, watchProgressReal, false, now.Add(-time.Minute), now)
	flushStages(group)
	if len(platform.sentTo(chat)) != 1 {
		t.Fatal("missing quiet interval update")
	}
	exitByCommand(t, engine, exitWSKey, acceptBody)
	flushStages(group)
	held := engine.heldReportFor(46)
	if held == nil || !engine.rejectHeldReport(held.Key, "private correction") {
		t.Fatal("missing held report")
	}
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 3 || !strings.Contains(posts[1], engine.i18n.T(MsgStageReview)) || !strings.Contains(posts[2], engine.i18n.T(MsgStageRework)) || strings.Contains(strings.Join(posts, ""), "private") || strings.Contains(strings.Join(posts, ""), "已上线") {
		t.Fatalf("review = %q", posts)
	}
}
