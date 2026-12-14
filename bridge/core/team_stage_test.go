package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceStageEvidence3106(t *testing.T) {
	for input, want := range map[string]MsgKey{
		"甲组已查完清单，正在核对原始记录。":       MsgStagePrepared,
		"乙组已整理完样本，正在比对数量。":        MsgStagePrepared,
		"资料已整理完，等待交叉核对。":          MsgStagePrepared,
		"资料已整理完了吗？":               "",
		"正在确认资料是否已整理完":            "",
		"推了分支 debug：构建失败":         "",
		"后台在跑 构建失败复现":             "",
		"编译通过，检查通过":               "",
		"连接失败，正在自动重试":             "",
		"上次验证失败，已修复":              "",
		"等待外部授权":                  MsgStageAuthorization,
		"测试失败":                    MsgStageCheckFailed,
		"合并已完成，下一步做隔离验收":          MsgStageMerged,
		"初稿已保存到 /tmp/private":     MsgStageDraft,
		"问题已复现，详见 /tmp/private":   MsgStageReproduced,
		"已完成新旧版本对照":               MsgStageCompared,
		"正在检查是否已复现问题":             "",
		"在做：Bash echo '检查。问题已复现'": "",
		"还没完成新旧版本对比":              "",
	} {
		if got := workspaceStage(input); got != want {
			t.Errorf("%q: got %q, want %q", input, got, want)
		}
	}
	if reworkStage("能定：已编译；还缺：实测截图；下一棒：补对照") != MsgStageRecheck || reworkStage("还缺：原文和七图对照") != MsgStageCompare {
		t.Fatal("rework must only describe missing evidence")
	}
}

func TestReworkStageMissingEvidence3106(t *testing.T) {
	for verdict, want := range map[string]MsgKey{
		"还缺：长时进度说明有变化的事实。只知道排队就发相同空话。": MsgStageProgressDetail,
		"还缺：看不出哪件做到哪一步。":               MsgStageProgressDetail,
		"还缺：旧草稿让添加入口跳错。其余走查仍有超时。":      MsgStageDraftNavigation,
		"还缺：打开了错误的页面。":                 MsgStageNavigation,
		"还缺：走查记录。":                     MsgStageRecheck,
		"能定：草稿跳错已修复。还缺：其他。下一棒：核对具体进度。": MsgStageRework,
		"还缺：登录后能否继续发送。":                MsgStageSignInSend,
		"能定：对照已完成。还缺：非作者四态验收和授权返回证据。无法判定登录后能否继续。下一棒：确认能继续发送。": MsgStageIndependentSend,
		"还缺：非作者实测登录后能否继续发送。":             MsgStageIndependentSend,
		"还缺：非作者登录回跳验证。":                  MsgStageIndependentSignIn,
		"还缺: 授权返回证据。下一棒：非作者验收。":          MsgStageSignIn,
		"还缺：登录后是否能继续操作。":                 MsgStageSignIn,
		"还缺：非作者四态验收。下一棒：检查授权返回。":         MsgStageIndependent,
		"能定：授权返回已通过。还缺：对照。下一棒：非作者实测。":    MsgStageCompare,
		"能定：独立验收。还缺：其他事项。下一棒：实测登录后继续发送。": MsgStageRework,
		"private 登录后继续发送":                MsgStageRework,
	} {
		if got := reworkStage(verdict); got != want {
			t.Errorf("%q: got %q, want %q", verdict, got, want)
		}
	}
}

func TestWorkspaceStageTurnClaim3106(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	workspace := teamChatKey(exitWSKey)
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "test", 46); err != nil {
		t.Fatal(err)
	}
	post := func(claim string) {
		ctx := context.WithValue(engine.ctx, workspaceTurnClaimKey{}, claim)
		engine.taskPoster().post(ctx, platform, workspace, taskPostStage, "改动已合入")
		flushStages(group)
	}
	post("previous")
	post("")
	if got := platform.sentTo(chat); len(got) != 0 {
		t.Fatalf("old turn reached a new claim: %q", got)
	}
	claim := engine.workspaceHandoffID(workspace)
	post(claim)
	post(claim)
	if got := platform.sentTo(chat); len(got) != 1 || !strings.Contains(got[0], engine.i18n.T(MsgStageMerged)) {
		t.Fatalf("current merge = %q", got)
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
	post("ws1", "已整理完资料")
	writeReviewBoard(t, engine, teamTaskBoardItem{ID: 31, Chat: "discord:other"})
	flushStages(group)
	if len(platform.sentTo(chat)) != 2 || len(platform.sentTo("discord:other")) != 0 {
		t.Fatal("queued stage followed an ownership change")
	}
}

func TestQuietNoticeOncePerHandoff3106(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	workspace := teamChatKey(exitWSKey)
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "test", 46); err != nil {
		t.Fatal(err)
	}
	handoff := engine.workspaceOpenHandoffs(workspace)[0]
	watch := newHandoffWatch(engine)
	check := func(elapsed time.Duration) {
		now := handoff.At.Add(elapsed)
		watch.postChatProgress(platform, workspace, handoff, watchProgressReal, false, now.Add(-time.Minute), now)
		flushStages(group)
	}
	check(stageQuietAfter - time.Second)
	platform.failSends = 1
	check(stageQuietAfter)
	if len(platform.sentTo(chat)) != 0 {
		t.Fatal("early or failed notice reached chat")
	}
	check(2 * stageQuietAfter)
	if !engine.workspaceOpenHandoffs(workspace)[0].QuietSent {
		t.Fatal("missing handoff receipt after retry")
	}
	if err := os.WriteFile(filepath.Join(engine.dataDir, exitPostedFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(2 * time.Hour)
	engine.taskPoster().post(engine.ctx, platform, workspace, taskPostStage, "已完成新旧版本对照，/tmp/private")
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 2 || !strings.Contains(posts[0], engine.i18n.T(MsgStageQuiet)) || !strings.Contains(posts[1], engine.i18n.T(MsgStageCompared)) || strings.Contains(strings.Join(posts, ""), "private") {
		t.Fatalf("quiet notice and new fact = %q", posts)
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
