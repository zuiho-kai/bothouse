package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleMilestonePlan(now time.Time) *milestonePlan {
	return &milestonePlan{Version: 1, ConfirmedBy: "123", ProgressAt: now.UnixNano(), Items: []milestoneItem{
		{ID: 1, Name: "命中", Op: "gte", Current: 3, Target: 5},
		{ID: 2, Name: "错误", Op: "lte", Current: 2, Target: 1},
		{ID: 3, Name: "上线", Op: "bool", Current: 0, Target: 1},
	}}
}

func TestAutoMilestoneUsesOnlyEvidence(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	plan.ConfirmedBy = ""
	plan.Items[0].Current = 5
	if plan.count() != 0 {
		tester.Fatal("unverified initial value counted")
	}
	value := 5.0
	receipt := goalReceipt{Board: 2, MilestoneGoal: 1, MilestoneVersion: 1, Report: "proof"}
	receipt.Milestones = []milestoneChange{{ID: 1, Before: &value, After: &value, Evidence: "receipt"}}
	if err := plan.update(receipt, start); err != nil || plan.Achieved != 1 || plan.ConfirmedBy != "" {
		tester.Fatalf("automatic evidence: %+v, error: %v", plan, err)
	}
}

func TestMilestoneEvidenceAndRework(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	apply := func(key string, id int, before, after float64, proof string) error {
		receipt := goalReceipt{Board: 2, MilestoneGoal: 1, MilestoneVersion: 1, Report: key}
		receipt.Result = "final"
		receipt.Milestones = []milestoneChange{{ID: id, Before: &before, After: &after, Evidence: proof}}
		return plan.update(receipt, start.Add(time.Hour))
	}
	if apply("a", 1, 3, 5, "") == nil || apply("b", 3, 0, 2, "invalid") == nil || plan.Achieved != 0 {
		tester.Fatal("unverified change counted")
	}
	if apply("c", 1, 3, 5, "result") != nil || apply("c", 1, 3, 5, "result") != nil || apply("d", 1, 3, 6, "old") == nil || plan.Achieved != 1 {
		tester.Fatal("stale or duplicate update")
	}
	if apply("e", 2, 2, 1, "result") != nil || apply("f", 3, 0, 1, "actual") != nil || plan.Achieved != 3 {
		tester.Fatal("three different criteria should be met")
	}
	if apply("g", 3, 1, 0, "rollback") != nil || plan.Achieved != 2 {
		tester.Fatal("regression not shown")
	}
	receipt := goalReceipt{Board: 1, MilestoneGoal: 1, MilestoneVersion: 1, Report: "last"}
	receipt.Result, receipt.Milestones = "final", []milestoneChange{}
	if plan.update(receipt, start) == nil {
		tester.Fatal("closed with missing milestone")
	}
	receipt.Result = "stage"
	previous := plan.ProgressAt
	if err := plan.update(receipt, start.Add(5*time.Hour)); err != nil || plan.ProgressAt != previous {
		tester.Fatal("activity reset progress clock")
	}
}

func TestMilestoneCardHidesStaleRemainingAfterTargetsMet(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	for index := range plan.Items {
		plan.Items[index].Current = plan.Items[index].Target
		plan.Items[index].Evidence = "verified"
	}
	plan.Achieved = plan.count()
	plan.ProgressAt = start.Add(time.Hour).UnixNano()
	plan.Remaining = "旧待办：读回、重启、停滞恢复"
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "整体进度可见", Milestones: plan}
	title, body, _, _ := milestoneDetails(goal, nil, &milestoneCardState{}, NewI18n(LangChinese), start.Add(2*time.Hour))
	if !strings.Contains(title, "已达标") || strings.Contains(title, "已结束") {
		tester.Fatal(title)
	}
	if strings.Contains(body, "旧待办") || !strings.Contains(body, "下一步 · 暂无") {
		tester.Fatal(body)
	}
}

func TestMilestoneCardIgnoresBoardNextCheckTime(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	for index := range plan.Items {
		plan.Items[index].Current = plan.Items[index].Target
		plan.Items[index].Evidence = "verified"
	}
	plan.Achieved = plan.count()
	plan.ProgressAt = start.Add(time.Hour).UnixNano()
	plan.Remaining = "旧待办：读回、重启、停滞恢复"
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "整体进度可见", Next: "01:16", NextTS: 1797351360, Milestones: plan}
	title, body, _, _ := milestoneDetails(goal, nil, &milestoneCardState{}, NewI18n(LangChinese), start.Add(2*time.Hour))
	if !strings.Contains(title, "已达标") || strings.Contains(title, "已结束") {
		tester.Fatal(title)
	}
	if strings.Contains(body, "01:16") || !strings.Contains(body, "下一步 · 暂无") {
		tester.Fatal(body)
	}
}

func TestMilestoneCardKeepsRemainingWhileUnmet(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	plan.Remaining = "还需要核对真实入口"
	plan.RemainingAt = start.Add(time.Minute).UnixNano()
	plan.Items[0].Current, plan.Items[0].Evidence = 5, "verified"
	plan.Achieved = plan.count()
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "整体进度可见", Milestones: plan}
	title, body, _, _ := milestoneDetails(goal, nil, &milestoneCardState{}, NewI18n(LangChinese), start.Add(2*time.Hour))
	if strings.Contains(title, "已达标") || !strings.Contains(body, "下一步 · 还需要核对真实入口") {
		tester.Fatal(title, body)
	}
}

func TestMilestoneChildReceiptRemaining(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	plan.Remaining = "旧步骤"
	plan.RemainingAt = start.Add(time.Minute).UnixNano()
	before, after := 3.0, 5.0
	receipt := goalReceipt{Board: 2, MilestoneGoal: 1, MilestoneVersion: 1, Report: "partial"}
	receipt.Milestones = []milestoneChange{{ID: 1, Before: &before, After: &after, Evidence: "progress"}}
	if err := plan.update(receipt, start.Add(2*time.Minute)); err != nil || plan.Achieved != 1 || plan.Remaining != "旧步骤" {
		tester.Fatalf("unmet milestone dropped remaining: %+v, %v", plan, err)
	}
	before, after = 2.0, 1.0
	receipt = goalReceipt{Board: 2, MilestoneGoal: 1, MilestoneVersion: 1, Report: "second"}
	receipt.Milestones = []milestoneChange{{ID: 2, Before: &before, After: &after, Evidence: "progress"}}
	if err := plan.update(receipt, start.Add(3*time.Minute)); err != nil {
		tester.Fatal(err)
	}
	before, after = 0.0, 1.0
	receipt = goalReceipt{Board: 2, MilestoneGoal: 1, MilestoneVersion: 1, Report: "done"}
	receipt.Milestones = []milestoneChange{{ID: 3, Before: &before, After: &after, Evidence: "done"}}
	if err := plan.update(receipt, start.Add(4*time.Minute)); err != nil || plan.Achieved != 3 || plan.Remaining != "" || plan.RemainingAt != 0 {
		tester.Fatalf("child completion kept stale remaining: %+v, %v", plan, err)
	}
}

func TestMilestoneCardClosedRemainsClosed(tester *testing.T) {
	start := time.Unix(1000, 0)
	plan := sampleMilestonePlan(start)
	for index := range plan.Items {
		plan.Items[index].Current = plan.Items[index].Target
		plan.Items[index].Evidence = "verified"
	}
	plan.Achieved = plan.count()
	plan.Remaining = "旧待办"
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "整体进度可见", DoneAt: start.Add(2 * time.Hour).Format(time.RFC3339Nano), Milestones: plan}
	title, body, _, _ := milestoneDetails(goal, nil, &milestoneCardState{}, NewI18n(LangChinese), start.Add(3*time.Hour))
	if !strings.Contains(title, "已结束") || strings.Contains(body, "旧待办") || !strings.Contains(body, "下一步 · 暂无") {
		tester.Fatal(title, body)
	}
}

type milestoneTestPoster struct {
	posts, edits, pins, alerts, summaries int
	body                                  string
	missingReceipt                        bool
}

func (poster *milestoneTestPoster) SetMilestoneConfirm(MilestoneConfirm) {}
func (poster *milestoneTestPoster) PrepareTaskText(text string) []string { return []string{text} }
func (poster *milestoneTestPoster) SendTaskTextPart(_ context.Context, chat, key, text string) (string, error) {
	if chat == "discord:room" && strings.HasPrefix(key, "stage:goal-summary:") {
		poster.summaries++
		return "summary", nil
	}
	if chat != "discord:room" || !strings.Contains(text, "<@123>") || !strings.HasPrefix(key, "stage:milestone:") {
		return "", nil
	}
	poster.alerts++
	if poster.missingReceipt {
		return "", nil
	}
	return "alert", nil
}

func TestMilestoneSummaryUsesWaitBinding(tester *testing.T) {
	goal := teamTaskBoardItem{ID: 1, Goal: true, Short: "目标", GoalSteps: []int{2, 3}}
	kind := teamWaitExternal
	items := []teamTaskBoardItem{
		{ID: 2, Paused: "now", PauseWhy: "内部说明 ~/.private/file", WaitKind: &kind, WaitTask: []int{4, 5}, Dispatcher: "owner"},
		{ID: 3, ReturnedAt: time.Now(), Short: "验收 /tmp/private"},
	}
	title, body, _, _ := milestoneDetails(goal, items, &milestoneCardState{}, NewI18n(LangChinese), time.Now())
	if !strings.Contains(title, "等待验收") || strings.Contains(body, "private") || strings.Contains(body, "内部说明") || !strings.Contains(body, "#4, #5") || !strings.Contains(body, "owner 继续处理 #2") {
		tester.Fatal(title, body)
	}
}

func TestMilestoneSummaryCadenceAndBlocker(tester *testing.T) {
	start := time.Unix(1000, 0)
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "目标", GoalSteps: []int{2}}
	items := []teamTaskBoardItem{{ID: 2, Chat: goal.Chat}}
	engine := &Engine{i18n: NewI18n(LangChinese)}
	engine.progressOn.Store(true)
	poster := &milestoneTestPoster{}
	state := milestoneCardState{Chat: goal.Chat}
	refresh := func(elapsed time.Duration, expected int) {
		tester.Helper()
		if err := syncMilestoneCard(context.Background(), poster, engine, "room", goal, items, &state, start.Add(elapsed)); err != nil || poster.summaries != expected {
			tester.Fatalf("at %v got %d summaries, want %d: %v", elapsed, poster.summaries, expected, err)
		}
	}
	refresh(0, 0)
	if state.SummaryAt != start.UnixNano() || state.SummaryEvent == "" {
		tester.Fatal("first unblocked observation did not establish a summary baseline")
	}
	refresh(9*time.Minute, 0)
	refresh(10*time.Minute, 0)
	items[0].Paused, items[0].PauseWhy = "now", "等构建完成"
	refresh(11*time.Minute, 1)
	refresh(21*time.Minute, 1)
	items[0].Paused, items[0].PauseWhy = "", ""
	refresh(22*time.Minute, 2)
	refresh(32*time.Minute, 2)
	items[0].Paused, items[0].PauseWhy = "now", "等构建完成"
	goal.UserPaused = true
	refresh(time.Hour, 2)

	state = milestoneCardState{Chat: goal.Chat}
	goal.UserPaused = false
	refresh(time.Hour+time.Minute, 3)
	refresh(time.Hour+11*time.Minute, 3)
}

func TestMilestoneCardAndCoveredGroupStayQuiet(tester *testing.T) {
	start := time.Unix(1000, 0)
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", GoalSteps: []int{2, 3, 4, 5}, DependsOn: []int{3}, Milestones: sampleMilestonePlan(start)}
	goal.Milestones.ConfirmedBy = ""
	group := teamTaskBoardItem{ID: 2, Goal: true, WholeTask: true, Chat: goal.Chat, GoalSteps: []int{3, 4, 5}}
	items := []teamTaskBoardItem{goal, group, {ID: 3, Chat: goal.Chat}, {ID: 5, Chat: goal.Chat}}
	engine := &Engine{i18n: NewI18n(LangChinese)}
	engine.progressOn.Store(true)
	poster := &milestoneTestPoster{}
	card := milestoneCardState{Chat: goal.Chat, SummaryAt: start.UnixNano(), SummaryEvent: "old"}
	subgroup := card
	refresh := func(elapsed time.Duration) {
		tester.Helper()
		for index, saved := range []*milestoneCardState{&card, &subgroup} {
			if err := syncMilestoneCard(context.Background(), poster, engine, "room", items[index], items, saved, start.Add(elapsed)); err != nil {
				tester.Fatal(err)
			}
		}
		if poster.summaries != 0 || poster.alerts != 0 || poster.posts != 1 || card.SummaryAt != 0 || subgroup.SummaryAt != 0 {
			tester.Fatalf("unexpected deliveries at %v: %+v", elapsed, poster)
		}
	}
	refresh(10 * time.Minute)
	step := &items[3]
	kind := teamWaitUser
	step.WaitKind, step.Paused, step.PauseWhy = &kind, "now", "等用户定"
	step.Ask = &teamTaskAsk{To: teamWaitUser}
	refresh(11 * time.Minute)
	if !strings.Contains(poster.body, "等用户定") {
		tester.Fatal(poster.body)
	}
	step.Ask.To = teamWaitLead
	refresh(11*time.Minute + 4*time.Second)
	if strings.Contains(poster.body, "等用户定") || !strings.Contains(poster.body, "等待负责人处理") {
		tester.Fatal(poster.body)
	}
	step.Ask, step.WaitKind, step.Paused, step.StepPending = nil, nil, "", true
	goal.Milestones.ProgressAt = start.Add(12 * time.Minute).UnixNano()
	goal.Milestones.Items[0].Current, goal.Milestones.Items[0].Evidence, goal.Milestones.Achieved = 5, "verified", 1
	refresh(12 * time.Minute)
	if strings.Contains(poster.body, "等用户定") || !strings.Contains(poster.body, "✓ 命中") {
		tester.Fatal(poster.body)
	}
	refresh(time.Hour)
	for _, independent := range []teamTaskBoardItem{
		{WholeTask: true, Chat: goal.Chat, GoalSteps: []int{3, 6}},
		{WholeTask: true, Chat: "discord:other", GoalSteps: group.GoalSteps},
		{WholeTask: true, Chat: goal.Chat},
		{Chat: goal.Chat, GoalSteps: group.GoalSteps},
	} {
		if coveredMilestoneGroup(independent, items) {
			tester.Fatal("suppressed independent goal", independent)
		}
	}
}

func TestMilestoneAlertRequiresReceipt(tester *testing.T) {
	start := time.Unix(1000, 0)
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Milestones: sampleMilestonePlan(start)}
	engine := &Engine{i18n: NewI18n(LangChinese)}
	engine.progressOn.Store(true)
	poster := &milestoneTestPoster{missingReceipt: true}
	state := milestoneCardState{Chat: goal.Chat}
	refresh := func() error {
		return syncMilestoneCard(context.Background(), poster, engine, "room", goal, nil, &state, start.Add(milestoneStallAfter))
	}
	if refresh() == nil || state.Alerted != 0 {
		tester.Fatal("missing receipt counted as delivery")
	}
	poster.missingReceipt = false
	if refresh() != nil || refresh() != nil || poster.alerts != 2 || state.Alerted != start.UnixNano() {
		tester.Fatal("expected one retry and no repeat after receipt")
	}
}

func (poster *milestoneTestPoster) PinChannelBoard(context.Context, string, string) error {
	poster.pins++
	return nil
}
func (poster *milestoneTestPoster) UpsertMilestoneCard(_ context.Context, channel, message, marker, title, body, label, action string) (string, error) {
	if message == "" {
		poster.posts++
	} else if message == "same" {
		poster.edits++
	} else {
		return "", nil
	}
	poster.body = body
	return "same", nil
}

func TestMilestoneOneCardAndStallEpisodes(tester *testing.T) {
	start := time.Unix(1000, 0)
	goal := teamTaskBoardItem{ID: 1, Goal: true, Chat: "discord:room", Short: "记忆", GoalSteps: []int{2, 3, 4, 5}, Milestones: sampleMilestonePlan(start)}
	items := []teamTaskBoardItem{{ID: 2, Chat: goal.Chat, WS: "first", wsActive: true}, {ID: 3, Chat: goal.Chat, WS: "second", wsActive: true}, {ID: 4, Chat: "discord:elsewhere", WS: "private", wsActive: true, Short: "private"}, {ID: 5, Chat: goal.Chat, WS: "inactive"}}
	engine := &Engine{i18n: NewI18n(LangChinese)}
	engine.progressOn.Store(true)
	poster := &milestoneTestPoster{}
	state := milestoneCardState{Chat: goal.Chat}
	refresh := func(elapsed time.Duration) {
		tester.Helper()
		if err := syncMilestoneCard(context.Background(), poster, engine, "room", goal, items, &state, start.Add(elapsed)); err != nil {
			tester.Fatal(err)
		}
	}
	refresh(0)
	refresh(milestoneStallAfter - time.Second)
	if poster.alerts != 0 || !strings.Contains(poster.body, "并行 2") || strings.Contains(poster.body, "private") {
		tester.Fatal(poster.body)
	}
	refresh(milestoneStallAfter)
	raw, err := json.Marshal(state)
	if err != nil {
		tester.Fatal(err)
	}
	state = milestoneCardState{}
	if err := json.Unmarshal(raw, &state); err != nil {
		tester.Fatal(err)
	}
	refresh(4 * time.Hour)
	if poster.alerts != 1 || poster.posts != 1 || poster.pins != 1 || poster.edits != 1 {
		tester.Fatalf("unexpected deliveries: %+v", poster)
	}
	goal.Milestones.ProgressAt = start.Add(4 * time.Hour).UnixNano()
	goal.Milestones.Items[0].Current, goal.Milestones.Achieved = 5, 1
	refresh(4 * time.Hour)
	if !strings.Contains(poster.body, "1/3") || strings.Contains(poster.body, "连续三小时") {
		tester.Fatal(poster.body)
	}
	goal.UserPaused = true
	refresh(9 * time.Hour)
	goal.UserPaused = false
	refresh(10 * time.Hour)
	if poster.alerts != 1 {
		tester.Fatal("paused time counted")
	}
	refresh(13 * time.Hour)
	goal.DoneAt = "closed"
	refresh(17 * time.Hour)
	if poster.alerts != 2 || poster.posts != 1 || poster.summaries != 0 || !state.Closed {
		tester.Fatal("incorrect recovery or closure")
	}
}
