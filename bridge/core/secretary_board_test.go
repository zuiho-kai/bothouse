package core

import (
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestSecretaryBoardFoldsGoalStepsAndSeparatesReview(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	const c = "discord:c"
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: c, Goal: true, GoalOwner: "负责人甲", What: "总目标", GoalSteps: []int{2, 3}},
		teamTaskBoardItem{ID: 2, Chat: c, What: "旧步骤"},
		teamTaskBoardItem{ID: 3, Chat: c, StepGoal: 1, What: "新步骤"},
		teamTaskBoardItem{ID: 4, Chat: c, StepGoal: 1, What: "单向步骤"},
		teamTaskBoardItem{ID: 5, Chat: c, What: "文档", Who: "乙", ReturnedAt: time.Now(), Status: "完成"},
		teamTaskBoardItem{ID: 6, Chat: "c", What: "修复", Who: "丙", WS: "discord:w"},
	)
	active, got := secretaryBoard(e, c+":user")
	if active != 2 || strings.Count(got, "#") != 3 || !strings.Contains(got, "#1 总目标 · 负责人甲 · 进行中") || !strings.Contains(got, "#5 文档 · 乙 · 待验收") || !strings.Contains(got, "#6 修复 · 丙 · 进行中") {
		t.Fatalf("active=%d summary=%q", active, got)
	}
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: c, Goal: true, GoalOwner: "甲", What: "总目标", GoalSteps: []int{2}},
		teamTaskBoardItem{ID: 2, Chat: c, StepGoal: 1, ReturnedAt: time.Now()},
	)
	if active, got := secretaryBoard(e, c); active != 0 || got != "#1 总目标 · 甲 · 待验收" {
		t.Fatalf("a goal waiting on review has no running worker: %d %q", active, got)
	}
}

func TestSecretaryBoardFiltersInactiveAndForeign(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	const c = "discord:c"
	now := time.Now()
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: c, What: "在做", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: c, Paused: "now"},
		teamTaskBoardItem{ID: 3, Chat: c, Backlog: "now"},
		teamTaskBoardItem{ID: 4, Chat: c, Probe: true},
		teamTaskBoardItem{ID: 5, Chat: c, At: now.Add(-48 * time.Hour).Format("01-02 15:04")},
		teamTaskBoardItem{ID: 6, Chat: "discord:else", WS: c, Goal: true, GoalSteps: []int{1}},
		teamTaskBoardItem{ID: 7, Chat: c, WS: "discord:w", Bound: now.Add(-2 * time.Hour).Format(time.RFC3339Nano)},
		teamTaskBoardItem{ID: 8, Chat: c, StepPending: true},
		teamTaskBoardItem{ID: 9, Chat: c, UserPaused: true, Goal: true, GoalSteps: []int{10}},
		teamTaskBoardItem{ID: 10, Chat: c, StepGoal: 9},
		teamTaskBoardItem{ID: 11, SK: c, What: "无来源"},
		teamTaskBoardItem{ID: 12, Chat: c, DoneAt: "now"},
	)
	if active, got := secretaryBoard(e, c); active != 1 || got != "#1 在做 · 甲 · 进行中" {
		t.Fatalf("active=%d summary=%q", active, got)
	}
}

func TestSecretaryBoardIncompleteSnapshot(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	writeTaskBoard(t, e.team.dir, team.TaskBoardFile, "{\"id\":1,\"chat\":\"discord:c\"}\n{bad\n")
	if active, got := secretaryBoard(e, "discord:c"); active != 0 || got != "" {
		t.Fatalf("partial board: %d %q", active, got)
	}
}

func TestSecretaryBoardOnlyLatestWorkspaceAndStepGoalOnly(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	const c = "discord:c"
	now := time.Now()
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: c, Goal: true, GoalOwner: "小鱼", What: "写作"},
		teamTaskBoardItem{ID: 2, Chat: c, StepGoal: 1, ReturnedAt: now},
		teamTaskBoardItem{ID: 3, Chat: c, WS: "discord:w", Bound: now.Add(-time.Minute).Format(time.RFC3339Nano)},
		teamTaskBoardItem{ID: 4, Chat: c, WS: "discord:w", Bound: now.Format(time.RFC3339Nano), Who: "小白", What: "复核"},
	)
	active, got := secretaryBoard(e, c)
	if active != 1 || got != "#1 写作 · 小鱼 · 待验收\n#4 复核 · 小白 · 进行中" {
		t.Fatalf("active=%d summary=%q", active, got)
	}
}

func TestNormSecretaryChatKeyPreservesQQAndDingTalkGroups(t *testing.T) {
	for _, tt := range []struct {
		key  string
		want string
	}{
		{key: "qq:111", want: "qq:111"},
		{key: "qq:111:456", want: "qq:g:111"},
		{key: "relay:bot:qq:111:456", want: "qq:g:111"},
		{key: "qq:111:thread", want: "qq:111"},
		{key: "qq:g:111", want: "qq:g:111"},
		{key: "qq:g:111:user", want: "qq:g:111"},
		{key: "dingtalk:g:cid-111", want: "dingtalk:cid-111"},
		{key: "dingtalk:g:cid-111:staff", want: "dingtalk:cid-111"},
		{key: "discord:room:user", want: "discord:room"},
	} {
		if got := normSecretaryChatKey(tt.key); got != tt.want {
			t.Errorf("normSecretaryChatKey(%q) = %q, want %q", tt.key, got, tt.want)
		}
	}
}

func TestSecretaryBoardKeepsQQGroupsSeparate(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: "qq:g:111", What: "一号群任务", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: "qq:g:222", What: "二号群任务", Who: "乙"},
		teamTaskBoardItem{ID: 3, Chat: "discord:room-111", What: "Discord 任务", Who: "丙"},
		teamTaskBoardItem{ID: 4, Chat: "qq:111", What: "私聊任务", Who: "丁"},
	)
	if got := taskOwnerOf(teamTaskBoardItem{Chat: "qq:111:456"}); got != "qq:g:111" {
		t.Fatalf("taskOwnerOf(non-shared QQ group) = %q, want qq:g:111", got)
	}
	if active, got := secretaryBoard(e, "qq:111:456"); active != 1 || got != "#1 一号群任务 · 甲 · 进行中" {
		t.Fatalf("non-shared QQ group 111: active=%d summary=%q", active, got)
	}
	if active, got := secretaryBoard(e, "qq:111"); active != 1 || got != "#4 私聊任务 · 丁 · 进行中" {
		t.Fatalf("private QQ chat 111: active=%d summary=%q", active, got)
	}
	if got := taskOwnerOf(teamTaskBoardItem{Chat: "qq:g:111:user"}); got != "qq:g:111" {
		t.Fatalf("taskOwnerOf(QQ group) = %q, want qq:g:111", got)
	}
	if got := taskOwnerOf(teamTaskBoardItem{Chat: "room-111"}); got != "discord:room-111" {
		t.Fatalf("taskOwnerOf(Discord) = %q, want discord:room-111", got)
	}
	if active, got := secretaryBoard(e, "qq:g:111:user"); active != 1 || got != "#1 一号群任务 · 甲 · 进行中" {
		t.Fatalf("QQ group 111 leaked another group's task: active=%d summary=%q", active, got)
	}
	if active, got := secretaryBoard(e, "qq:g:222"); active != 1 || got != "#2 二号群任务 · 乙 · 进行中" {
		t.Fatalf("QQ group 222 leaked another group's task: active=%d summary=%q", active, got)
	}
	if active, got := secretaryBoard(e, "discord:room-111:user"); active != 1 || got != "#3 Discord 任务 · 丙 · 进行中" {
		t.Fatalf("Discord channel match changed: active=%d summary=%q", active, got)
	}
}

func TestSecretaryBoardKeepsDingTalkGroupsSeparate(t *testing.T) {
	e := &Engine{team: &teamState{dir: t.TempDir()}}
	writeReviewBoard(t, e,
		teamTaskBoardItem{ID: 1, Chat: "dingtalk:g:cid-111", What: "一号群任务", Who: "甲"},
		teamTaskBoardItem{ID: 2, Chat: "dingtalk:g:cid-222", What: "二号群任务", Who: "乙"},
	)
	if active, got := secretaryBoard(e, "dingtalk:g:cid-111:staff"); active != 1 || got != "#1 一号群任务 · 甲 · 进行中" {
		t.Fatalf("DingTalk group 111 leaked another group's task: active=%d summary=%q", active, got)
	}
}
