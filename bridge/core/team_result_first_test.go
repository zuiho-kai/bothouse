package core

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// A milestone post must carry the result the workspace actually found, not only the fixed
// milestone label; the fixed label stays as the fallback when no public result sentence exists.
func TestWorkspaceStageResultLeadsWithResearchConclusion(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "research comparison", 46); err != nil {
		t.Fatal(err)
	}
	engine.taskPoster().post(engine.ctx, platform, exitWSKey, taskPostStage, "已完成改前改后的对比：新方案启动快 20%，等待时间更短。")
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 1 {
		t.Fatalf("stage posts = %q, want one", posts)
	}
	t.Logf("isolated platform text: %q", posts[0])
	if !strings.Contains(posts[0], "新方案启动快 20%，等待时间更短") {
		t.Fatalf("research conclusion missing from user-facing stage post: %q", posts[0])
	}
	for _, overclaim := range []string{"已上线", engine.i18n.T(MsgStageEffective)} {
		if strings.Contains(posts[0], overclaim) {
			t.Fatalf("comparison stage claims deployment or activation: %q", posts[0])
		}
	}
}

// A blocked handback is still a result report: first what is already true, then what blocks it.
func TestWaitingReportStageLeadsWithProgressAndBlocker(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "collect samples", 46); err != nil {
		t.Fatal(err)
	}
	body := "#46 28 份样本已收齐，还没结论；卡在管理员授权。\n\n细节：\n等外部：卡在管理员授权\n再看：2h"
	exitByCommand(t, engine, exitWSKey, body)
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 1 {
		t.Fatalf("blocked stage posts = %q, want one", posts)
	}
	t.Logf("isolated platform text: %q", posts[0])
	result := "28 份样本已收齐，还没结论；卡在管理员授权"
	blocker := "卡在：卡在管理员授权。条件恢复后会继续处理，完成后再汇报。"
	if !strings.Contains(posts[0], result) || !strings.Contains(posts[0], blocker) || strings.Index(posts[0], result) > strings.Index(posts[0], blocker) {
		t.Fatalf("blocked stage does not lead with verified progress and blocker: %q", posts[0])
	}
}

// A report whose result sentence is too long or sensitive is not exposed piecemeal. Its
// review-stage notice keeps the accurate blocker and next step.
func TestWaitingReportStageOmitsUnpublicResult(t *testing.T) {
	evidence := strings.Repeat("验证记录覆盖启动等待输出错误处理和回退路径，", 8)
	for _, test := range []struct {
		name, result, leak string
	}{
		{"long", "修复已合并，" + evidence + "还没上线。", "验证记录覆盖"},
		{"sensitive", "修复已合并，证据在 /tmp/private，还没上线。", "/tmp/private"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, _, _ := heldFixture(t)
			engine.i18n.SetLang(LangChinese)
			engine.SetProactiveProgress(true)
			chat := "discord:chat1"
			group := stageGroup{engine.dataDir, chat}
			if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "verify fix", 46); err != nil {
				t.Fatal(err)
			}
			body := "#46 " + test.result + "\n\n细节：\n等外部：卡在管理员授权\n再看：2h"
			exitByCommand(t, engine, exitWSKey, body)
			flushStages(group)
			posts := platform.sentTo(chat)
			if len(posts) != 1 {
				t.Fatalf("unpublic report stage posts = %q, want one", posts)
			}
			post := posts[0]
			t.Logf("isolated platform text: %q", post)
			if strings.Contains(post, "...") || strings.Contains(post, "…") || strings.Contains(post, test.leak) {
				t.Fatalf("unpublic report result leaked or was truncated: %q", post)
			}
			if !strings.HasSuffix(post, "】卡在：卡在管理员授权。条件恢复后会继续处理，完成后再汇报。") {
				t.Fatalf("notice is not exactly the accurate blocker and next step: %q", post)
			}
		})
	}
}

// A passed stage of a longer goal is not a deployment claim: the released note leads with the
// verified result from the report summary and keeps the remaining unchecked rollout explicit.
func TestStageAcceptanceDeliveryLeadsWithResultWithoutClaimingDeployment(t *testing.T) {
	engine, platform, _, item := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	item.ClosureOriginal = "修复后在实际入口可用"
	item.GoalVersion = 1
	item.Bound = time.Now().UTC().Format(time.RFC3339Nano)
	writeReviewBoard(t, engine, *item)
	body := "#46 修复已合并，11 项隔离回归通过，还没上线。\n\n细节：隔离环境验收记录已核对。"
	hline := "修复已合并，11 项隔离回归通过，还没上线。"
	if !engine.holdReportForLead(engine.ctx, platform, "chat1", "ws1", "橘", body, exitWSKey, 46, hline, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := engine.heldReportFor(46)
	if rec == nil || rec.Closure == nil {
		t.Fatalf("expected a goal closure review: %+v", rec)
	}
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "隔离回归通过"}, Remaining: "实际入口可用验收"}
	saved.Closure.Worker = "worker"
	saved.Closure.Reviewer = "reviewer"
	saved.Closure.Coverage = "隔离回归证据已核"
	if err := engine.saveReportsLocked(); err != nil {
		engine.teamExit.mu.Unlock()
		t.Fatal(err)
	}
	engine.teamExit.mu.Unlock()
	if err := engine.deliverHeldReport(rec.Key, "逐条：隔离回归证据成立", false); err != nil {
		t.Fatal(err)
	}
	posts := platform.sentTo("discord:chat1")
	if len(posts) != 1 {
		t.Fatalf("stage acceptance posts = %q, want one", posts)
	}
	t.Logf("isolated platform text: %q", posts[0])
	result := "修复已合并，11 项隔离回归通过，还没上线"
	stage := "阶段通过"
	if !strings.Contains(posts[0], result) || !strings.Contains(posts[0], stage) || strings.Index(posts[0], result) > strings.Index(posts[0], stage) {
		t.Fatalf("stage acceptance does not lead with the verified result: %q", posts[0])
	}
	for _, overclaim := range []string{"已上线", "新版已在本机生效", "（验收通过）"} {
		if strings.Contains(posts[0], overclaim) {
			t.Fatalf("stage acceptance overclaims deployment or final acceptance: %q", posts[0])
		}
	}
}

// Final delivery keeps the result or failure reason in the first sentence after the
// hold → accept → deliver path. A failed task is labeled as unfinished, never as accepted.
func TestResultReportFinalDeliveryKeepsResultFirst(t *testing.T) {
	for _, test := range []struct {
		name       string
		failed     bool
		result     string
		wantStatus string
	}{
		{"success", false, "修复已合并，启动等待缩短 20%。", "验收通过"},
		{"failed", true, "修复未达标，真实入口仍报错。", "任务未完成"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, _, item := heldFixture(t)
			body := "[report] #46 背景：用户要修启动等待。\n" + test.result + "\n要你做的：没有。\n给你的：无\n我加的：无\n细节：隔离回归记录已核。"
			hline := "背景：用户要修启动等待。\n" + test.result + "\n要你做的：没有。\n给你的：无\n我加的：无"
			if !engine.holdReportForLead(engine.ctx, platform, "chat1", "ws1", "橘", body, exitWSKey, 46, hline, "", "", item) {
				t.Fatal("report was not held")
			}
			rec := engine.heldReportFor(46)
			if rec == nil {
				t.Fatal("missing held report")
			}
			if test.failed {
				engine.teamExit.mu.Lock()
				saved := engine.loadReportsLocked()[rec.Key]
				saved.Failed = true
				if err := engine.saveReportsLocked(); err != nil {
					engine.teamExit.mu.Unlock()
					t.Fatal(err)
				}
				engine.teamExit.mu.Unlock()
			}
			if err := engine.deliverHeldReport(rec.Key, "逐条：隔离回归证据成立", false); err != nil {
				t.Fatal(err)
			}
			posts := platform.sentTo("discord:chat1")
			if len(posts) != 1 {
				t.Fatalf("final report posts to owner chat = %q, want one", posts)
			}
			platform.mu.Lock()
			total := len(platform.out)
			platform.mu.Unlock()
			if total != 1 {
				t.Fatalf("final report delivery count = %d, want one routed copy", total)
			}
			post := posts[0]
			t.Logf("isolated platform text: %q", post)
			first := strings.SplitN(post, "\n", 2)[0]
			if !strings.Contains(first, test.result) || !strings.Contains(first, test.wantStatus) {
				t.Fatalf("first line lacks the result/reason or accurate status: %q", post)
			}
			if test.failed && strings.Contains(post, "验收通过") {
				t.Fatalf("failed final report claims acceptance: %q", post)
			}
		})
	}
}

func workspaceFactPost(t *testing.T, text string) (string, *Engine) {
	t.Helper()
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "verify result", 46); err != nil {
		t.Fatal(err)
	}
	engine.taskPoster().post(engine.ctx, platform, exitWSKey, taskPostStage, text)
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 1 {
		t.Fatalf("stage posts to owner chat = %q, want one", posts)
	}
	platform.mu.Lock()
	total := len(platform.out)
	platform.mu.Unlock()
	if total != 1 {
		t.Fatalf("stage delivery count = %d, want one routed copy", total)
	}
	t.Logf("isolated platform text: %q", posts[0])
	return posts[0], engine
}

// A stage sentence and the conclusion immediately after it are one short progress line: the
// user-facing milestone keeps that whole line, while later tool output stays out.
func TestWorkspaceStageKeepsFollowingConclusion(t *testing.T) {
	post, _ := workspaceFactPost(t, "改前改后对比已完成。结论：新方案启动快 20%，等待更短。\nBash cat /tmp/private")
	if !strings.Contains(post, "结论：新方案启动快 20%，等待更短") {
		t.Fatalf("following conclusion missing: %q", post)
	}
	if strings.Contains(post, "Bash") || strings.Contains(post, "/tmp") {
		t.Fatalf("tool output or private path leaked: %q", post)
	}
}

// A negative outcome in the next sentence is part of the result, not noise to drop.
func TestWorkspaceStageKeepsNegativeOutcome(t *testing.T) {
	post, _ := workspaceFactPost(t, "11项隔离回归通过。尚未上线。")
	if !strings.Contains(post, "尚未上线") {
		t.Fatalf("negative outcome missing: %q", post)
	}
}

// An overlong or sensitive result is neither cut into a partial sentence nor repeated. The
// user still gets the accurate milestone and next check.
func TestWorkspaceStageOmitsUnpublicResult(t *testing.T) {
	evidence := strings.Repeat("验证记录覆盖启动等待输出错误处理和回退路径，", 8)
	for _, test := range []struct {
		name, input, leak string
	}{
		{"long", "11项隔离回归通过，" + evidence + "尚未上线。", "验证记录覆盖"},
		{"sensitive", "11项隔离回归通过，证据在 /tmp/private。", "/tmp/private"},
	} {
		t.Run(test.name, func(t *testing.T) {
			post, engine := workspaceFactPost(t, test.input)
			if strings.Contains(post, "...") || strings.Contains(post, "…") || strings.Contains(post, test.leak) {
				t.Fatalf("unpublic result leaked or was truncated: %q", post)
			}
			fixed := engine.i18n.Tf(MsgStageIsolated, 11)
			next := engine.i18n.T(MsgStageNeedCheck)
			if !strings.HasSuffix(post, "】"+fixed+next) {
				t.Fatalf("notice is not exactly the accurate milestone and next check: %q", post)
			}
		})
	}
}

// The copied result already says the milestone; its fixed label is not appended a second time,
// while the remaining handback warning stays.
func TestWorkspaceStageResultSkipsDuplicateFixedStatus(t *testing.T) {
	post, engine := workspaceFactPost(t, "改前改后对比已完成。结论：新方案启动快 20%，等待更短。")
	if strings.Contains(post, engine.i18n.T(MsgStageCompared)) {
		t.Fatalf("fixed comparison label duplicated the result: %q", post)
	}
	if !strings.Contains(post, engine.i18n.T(MsgStageNeedReturn)) {
		t.Fatalf("remaining handback warning missing: %q", post)
	}
}

// Two facts established by the same sentence (here: effective and 11 isolated checks) repeat
// that sentence once. The second fixed label stays out, but the second fact still drives next.
func TestWorkspaceStageSameResultTextDoesNotRepeatFixedStatus(t *testing.T) {
	original := "新版已接管，11项隔离回归通过，还没上线。"
	post, engine := workspaceFactPost(t, original)
	if strings.Count(post, original) != 1 {
		t.Fatalf("original result not intact exactly once: %q", post)
	}
	if fixed := engine.i18n.Tf(MsgStageIsolated, 11); strings.Contains(post, fixed) {
		t.Fatalf("duplicate fixed isolated-regression status present: %q", post)
	}
	if !strings.Contains(post, engine.i18n.T(MsgStageNeedCheck)) {
		t.Fatalf("next check derived from the repeated-text fact missing: %q", post)
	}
}

// Quiet automatic queue/stall notices already describe the machine state; they do not invent
// a missing-result conclusion for the workspace.
func TestWorkspaceStageQuietFactsDoNotInventPublicResult(t *testing.T) {
	engine := &Engine{i18n: NewI18n(LangChinese)}
	stages := workspaceStages{Pending: []stageFact{{Stage: MsgStageQueued}, {Stage: MsgStageStalled}}}
	got := stages.message(engine)
	if got != engine.i18n.T(MsgStageQueued)+engine.i18n.T(MsgStageStalled) {
		t.Fatalf("quiet automatic notice is not exactly the machine state: %q", got)
	}
}

func TestWorkspaceDutyHandbackAsksForResultAndEvidence(t *testing.T) {
	for name, body := range map[string]string{"lead-workspace": team.LeadWorkspaceDutyBody, "member-workspace": team.MemberWorkspaceDutyBody} {
		for _, want := range []string{"结果和影响", "做到哪、卡在哪", "逐条", "验收", "证据"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s handback duty lacks %q:\n%s", name, want, body)
			}
		}
	}
}

// Delivery posts only a conclusion that can be public; otherwise nothing is sent and the report stays held.
func TestStageAcceptanceDeliveryRefusesUnpublicResult(t *testing.T) {
	// Exceed stageAcceptanceMaxRunes (360) so the overlong case tests whole-line refusal rather than truncation.
	evidence := strings.Repeat("验证记录覆盖启动等待输出错误处理和回退路径，", 18)
	for _, test := range []struct {
		name, result, leak string
	}{
		{"long", "修复已合并，" + evidence + "还没上线。", "验证记录覆盖"},
		{"sensitive", "修复已合并，证据在 /tmp/private，还没上线。", "/tmp/private"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, _, item := heldFixture(t)
			engine.i18n.SetLang(LangChinese)
			item.ClosureOriginal = "修复后在实际入口可用"
			item.GoalVersion = 1
			item.Bound = time.Now().UTC().Format(time.RFC3339Nano)
			writeReviewBoard(t, engine, *item)
			body := "#46 " + test.result + "\n\n细节：隔离环境验收记录已核对。"
			if !engine.holdReportForLead(engine.ctx, platform, "chat1", "ws1", "橘", body, exitWSKey, 46, test.result, "", "", item) {
				t.Fatal("report was not held")
			}
			rec := engine.heldReportFor(46)
			if rec == nil || rec.Closure == nil {
				t.Fatalf("expected a goal closure review: %+v", rec)
			}
			engine.teamExit.mu.Lock()
			saved := engine.loadReportsLocked()[rec.Key]
			saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "隔离回归通过"}, Remaining: "实际入口可用验收"}
			saved.Closure.Worker = "worker"
			saved.Closure.Reviewer = "reviewer"
			saved.Closure.Coverage = "隔离回归证据已核"
			if err := engine.saveReportsLocked(); err != nil {
				engine.teamExit.mu.Unlock()
				t.Fatal(err)
			}
			engine.teamExit.mu.Unlock()
			if err := engine.deliverHeldReport(rec.Key, "逐条：隔离回归证据成立", false); err == nil || strings.Contains(err.Error(), test.leak) {
				t.Fatalf("unpublic conclusion delivered or repeated: %v", err)
			}
			platform.mu.Lock()
			total := len(platform.out)
			platform.mu.Unlock()
			if total != 0 || engine.heldReportFor(46) == nil {
				t.Fatalf("unpublic conclusion posted %d messages or ended the held report", total)
			}
		})
	}
}

func waitingReportResultPost(t *testing.T, text string) (string, *Engine) {
	t.Helper()
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "verify result", 46); err != nil {
		t.Fatal(err)
	}
	body := "#46 " + text + "\n\n细节：\n等外部：卡在管理员授权\n再看：2h"
	exitByCommand(t, engine, exitWSKey, body)
	flushStages(group)
	posts := platform.sentTo(chat)
	if len(posts) != 1 {
		t.Fatalf("waiting report posts to owner chat = %q, want one", posts)
	}
	platform.mu.Lock()
	total := len(platform.out)
	platform.mu.Unlock()
	if total != 1 {
		t.Fatalf("waiting report delivery count = %d, want one routed copy", total)
	}
	t.Logf("isolated platform text: %q", posts[0])
	return posts[0], engine
}

// A qualifier inside quotes or code is part of the result. It is either repeated with the
// whole original sentence or the sentence is refused; it is never stripped so that only the
// positive "passed" fragment survives.
func TestWorkspaceStageQuotedOrCodeQualifierDoesNotBecomeResultFragment(t *testing.T) {
	for _, test := range []struct {
		name, input, hidden string
		public              bool
	}{
		{"safe-quote", "11项隔离回归通过，“尚未上线”。", "", true},
		{"private-quote", "11项隔离回归通过，证据在“/tmp/private”。", "/tmp/private", false},
		{"inline-code", "11项隔离回归通过，`尚未上线`。", "尚未上线", false},
	} {
		for _, surface := range []struct {
			name    string
			waiting bool
		}{
			{"workspace", false},
			{"waiting-report", true},
		} {
			t.Run(test.name+"/"+surface.name, func(t *testing.T) {
				var post string
				var engine *Engine
				if surface.waiting {
					post, engine = waitingReportResultPost(t, test.input)
				} else {
					post, engine = workspaceFactPost(t, test.input)
				}
				next := engine.i18n.T(MsgStageNeedCheck)
				fixed := engine.i18n.Tf(MsgStageIsolated, 11)
				if surface.waiting {
					fixed = "卡在：卡在管理员授权。条件恢复后会继续处理，完成后再汇报。"
					next = "条件恢复后会继续处理"
				}
				if test.public {
					if !strings.Contains(post, test.input) {
						t.Fatalf("safe quoted qualifier not repeated with the whole original result: %q", post)
					}
					if !strings.Contains(post, next) {
						t.Fatalf("accurate next step missing for public result: %q", post)
					}
					return
				}
				if strings.Contains(post, test.input) || strings.Contains(post, "11项隔离回归通过。") || strings.Contains(post, "11项隔离回归通过，") {
					t.Fatalf("unqualified passed fragment or unsafe original result escaped: %q", post)
				}
				if test.hidden != "" && strings.Contains(post, test.hidden) {
					t.Fatalf("unsafe quoted/code qualifier escaped: %q", post)
				}
				fixedAt, nextAt := strings.Index(post, "】"+fixed), strings.Index(post, next)
				if fixedAt < 0 || nextAt < 0 || fixedAt > nextAt {
					t.Fatalf("accurate stage or next step missing/out of order: %q", post)
				}
			})
		}
	}
}

// Facts in a fenced code block remain examples/quotations, not workspace progress.
func TestWorkspaceStageCodeBlockFactDoesNotTrigger(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	group := stageGroup{engine.dataDir, chat}
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "verify result", 46); err != nil {
		t.Fatal(err)
	}
	engine.taskPoster().post(engine.ctx, platform, exitWSKey, taskPostStage, "```\n11项隔离回归通过。\n```")
	flushStages(group)
	if posts := platform.sentTo(chat); len(posts) != 0 {
		t.Fatalf("code block fact triggered a stage post: %q", posts)
	}
}

// Mixed workspace lines carrying internal/quote/attribution spans (such as "原话：..." across
// punctuation or a standalone quoted block) must refuse raw result copying whole (falling back
// to the canonical fixed stage template) and never extract facts from the internal span, while
// clean lines carrying necessary caveats (such as "不能保证线上已生效") stay intact verbatim.
func TestWorkspaceStageLineDoesNotLeakSkippedSentence(t *testing.T) {
	for _, test := range []struct {
		name, input string
		leaks       []string
	}{
		{"internal-quote-suffix", "修复已合并。原话：内部讨论内容", []string{"内部讨论内容", "原话"}},
		{"ascii-semicolon-quote-suffix", "修复已合并; 原话：内部讨论内容", []string{"内部讨论内容", "原话"}},
		{"ascii-bang-quote-suffix", "修复已合并! 原话：内部讨论内容", []string{"内部讨论内容", "原话"}},
		{"version-period-quote-suffix", "修复已合并到 v1.2. 原话：内部讨论内容", []string{"内部讨论内容", "原话"}},
		{"multi-clause-internal-quote", "修复已合并。原话：先别通知客户; 价格还在谈。", []string{"先别通知客户", "价格还在谈", "原话"}},
		{"user-original-quote-suffix", "修复已合并。用户原话：先别通知客户; 11项隔离回归通过。", []string{"先别通知客户", "11项隔离回归通过", "用户原话"}},
		{"period-example-suffix", "修复已合并. 例如：11项隔离回归通过。", []string{"例如", "11项隔离回归通过"}},
		{"example-noun-suffix", "修复已合并。示例文案：检查完成. 11项隔离回归通过。", []string{"示例文案", "检查完成", "11项隔离回归通过"}},
		{"quoted-block-suffix", "修复已合并。「内部引用内容」", []string{"内部引用内容"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			facts := workspaceFacts(test.input)
			if len(facts) != 1 || facts[0].Stage != MsgStageMerged || facts[0].Text != "" {
				t.Fatalf("expected only canonical merged fact without leaked text or extra facts: %+v", facts)
			}
			post, engine := workspaceFactPost(t, test.input)
			if !strings.Contains(post, engine.i18n.T(MsgStageMerged)) {
				t.Fatalf("expected canonical merged fallback in stage post: %q", post)
			}
			for _, leak := range test.leaks {
				if strings.Contains(post, leak) {
					t.Fatalf("internal span %q leaked into public stage post: %q", leak, post)
				}
			}
		})
	}
	t.Run("internal-quote-does-not-emit-false-fact", func(t *testing.T) {
		if facts := workspaceFacts("准备讨论。原话：先别通知客户; 11项隔离回归通过。"); len(facts) != 0 {
			t.Fatalf("facts extracted from internal quote span: %+v", facts)
		}
	})
	t.Run("keeps-necessary-caveat-sentence", func(t *testing.T) {
		input := "修复已合并。不能保证线上已生效。"
		facts := workspaceFacts(input)
		if len(facts) != 1 || facts[0].Stage != MsgStageMerged {
			t.Fatalf("expected only merged fact without effective false-positive: %+v", facts)
		}
		post, _ := workspaceFactPost(t, input)
		if !strings.Contains(post, "不能保证线上已生效") {
			t.Fatalf("necessary caveat was stripped from public stage post: %q", post)
		}
	})
}

// If a pending textless stage fact receives its public result text while the earlier
// textless delivery is already in flight, settling the old delivery must not drop the
// newly attached conclusion text.
func TestStageProgressSettleKeepsConcurrentlyAddedText(t *testing.T) {
	engine, platform, _, _ := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.SetProactiveProgress(true)
	chat := "discord:chat1"
	if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "concurrent stage", 46); err != nil {
		t.Fatal(err)
	}
	ws := "discord:ws1"
	handoff, ok := engine.workspaceHandoffByID(ws, teamHandoffID(engine.workspaceOpenHandoffs(ws)[0]))
	if !ok {
		t.Fatal("missing open handoff")
	}
	now := time.Now()
	queueWorkspaceFacts(engine, platform, ws, handoff, []stageFact{{Stage: MsgStageMerged}}, now)
	inFlight := stageEvent{
		engine:    engine,
		platform:  platform,
		board:     46,
		workspace: ws,
		claim:     teamHandoffID(handoff),
		facts:     []stageFact{{Stage: MsgStageMerged}},
	}
	// Simulate new factual text arriving for the same stage while the textless delivery is in flight.
	wantText := "修复已合并，11 项隔离回归通过"
	queueWorkspaceFacts(engine, platform, ws, handoff, []stageFact{{Stage: MsgStageMerged, Text: wantText}}, now.Add(time.Second))
	// Old textless delivery finishes and settles.
	inFlight.settle(handoff, true)

	updated, ok := engine.workspaceHandoffByID(ws, teamHandoffID(handoff))
	if !ok || updated.Stages == nil {
		t.Fatalf("missing updated stages: %+v", updated)
	}
	if len(updated.Stages.Pending) != 1 || updated.Stages.Pending[0].Text != wantText {
		t.Fatalf("concurrently added text was dropped on settle: pending=%+v", updated.Stages.Pending)
	}
	// Follow-up flush delivers the enriched conclusion and clears Pending.
	flushStages(stageGroup{engine.dataDir, chat})
	posts := platform.sentTo(chat)
	if len(posts) != 1 || !strings.Contains(posts[0], wantText) {
		t.Fatalf("enriched stage text was not delivered after settle: %q", posts)
	}
	after, _ := engine.workspaceHandoffByID(ws, teamHandoffID(handoff))
	if after.Stages != nil && len(after.Stages.Pending) != 0 {
		t.Fatalf("pending stages not cleared after delivering enriched text: %+v", after.Stages.Pending)
	}
}

func TestWorkspaceStageAndWaitingBlockerNeverLeakObfuscatedCredentials(t *testing.T) {
	t.Run("workspace-updates", func(t *testing.T) {
		for _, tc := range []struct {
			name, input, leak string
		}{
			{"zero-width-token", "11项隔离回归通过，to\u200bken=demoVal12345。", "demoVal12345"},
			{"fullwidth-token", "11项隔离回归通过，ｔｏｋｅｎ＝demoVal12345。", "demoVal12345"},
			{"zero-width-chinese-secret", "11项隔离回归通过，密\u200b钥：demoVal12345。", "demoVal12345"},
			{"aws-key", "11项隔离回归通过，配置含 AKIAIOSFODNN7EXAMPLE。", "AKIAIOSFODNN7EXAMPLE"},
			{"jwt", "11项隔离回归通过，配置含 eyJhbGci.eyJzdWIi.SflKxwRJ。", "eyJhbGci.eyJzdWIi.SflKxwRJ"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				post, engine := workspaceFactPost(t, tc.input)
				if strings.Contains(post, tc.leak) {
					t.Fatalf("credential leaked into workspace stage post: %q", post)
				}
				if !strings.Contains(post, engine.i18n.Tf(MsgStageIsolated, 11)) {
					t.Fatalf("expected canonical stage fallback: %q", post)
				}
			})
		}
	})

	t.Run("waiting-blocker", func(t *testing.T) {
		for _, tc := range []struct {
			name, blocker, leak string
		}{
			{"chinese-labeled-secret", "等待 密钥：demoVal12345 刷新", "demoVal12345"},
			{"github-oauth-token", "等待 gho_1234567890abcdef 授权", "gho_1234567890abcdef"},
			{"zero-width-token", "等待 to\u200bken=demoVal12345 授权", "demoVal12345"},
			{"suffixed-secret-key", "等待 secret_key=demoVal12345 授权", "demoVal12345"},
			{"aws-key", "等待 AKIAIOSFODNN7EXAMPLE 授权", "AKIAIOSFODNN7EXAMPLE"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := safeStageDetail(tc.blocker)
				if strings.Contains(got, tc.leak) {
					t.Fatalf("credential leaked into waiting blocker detail: %q", got)
				}
			})
		}
	})

	t.Run("task-short-name", func(t *testing.T) {
		engine, platform, _, item := heldFixture(t)
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		item.Short = "修复 to\u200bken=demoVal12345"
		writeReviewBoard(t, engine, *item)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "verify result", 46); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, exitWSKey, taskPostStage, "11项隔离回归通过。")
		flushStages(group)
		posts := platform.sentTo(chat)
		if len(posts) != 1 {
			t.Fatalf("want one stage post: %q", posts)
		}
		if strings.Contains(posts[0], "demoVal12345") || !strings.HasPrefix(posts[0], "【#46】") {
			t.Fatalf("obfuscated credential leaked via task short name: %q", posts[0])
		}
	})
}

type stagePartDelivery struct {
	key  string
	text string
}

type stagePartTestPlatform struct {
	*progressTestPlatform
	mu   sync.Mutex
	sent []stagePartDelivery
}

func (p *stagePartTestPlatform) PrepareTaskText(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "|")
}

func (p *stagePartTestPlatform) SendTaskTextPart(_ context.Context, _ string, key, body string) (string, error) {
	p.mu.Lock()
	p.sent = append(p.sent, stagePartDelivery{key: key, text: body})
	p.mu.Unlock()
	return "msg-" + key, nil
}

func TestStageEventDeliverMultiPartBatch(t *testing.T) {
	platform := &stagePartTestPlatform{progressTestPlatform: newProgressPlatform()}
	engine := NewEngine("test", &acceptRestoreAgent{defaultModel: "worker"}, []Platform{platform}, "", LangChinese)
	t.Cleanup(engine.cancel)
	event := stageEvent{engine: engine, platform: platform, board: 46}
	if err := event.deliver("discord:chat1", "stage:singlekey", "only-one"); err != nil {
		t.Fatalf("single-part stage batch failed to deliver: %v", err)
	}
	if err := event.deliver("discord:chat1", "stage:batchkey", "part-one|part-two"); err != nil {
		t.Fatalf("multi-part stage batch failed to deliver: %v", err)
	}
	if len(platform.sent) != 3 {
		t.Fatalf("expected three delivered parts, got %d (%+v)", len(platform.sent), platform.sent)
	}
	if platform.sent[0].key != "stage:singlekey" || platform.sent[0].text != "only-one" {
		t.Fatalf("unexpected single part: %+v", platform.sent[0])
	}
	if platform.sent[1].key != "stage:batchkey:p0" || platform.sent[1].text != "part-one" {
		t.Fatalf("unexpected first part: %+v", platform.sent[1])
	}
	if platform.sent[2].key != "stage:batchkey:p1" || platform.sent[2].text != "part-two" {
		t.Fatalf("unexpected second part: %+v", platform.sent[2])
	}
}

type failingStagePartPlatform struct {
	*progressTestPlatform
	mu       sync.Mutex
	maxLines int
	splitOn  string
	failOnce map[int]bool
	calls    int
	sent     []stagePartDelivery
}

func (p *failingStagePartPlatform) PrepareTaskText(s string) []string {
	if s == "" {
		return nil
	}
	if p.splitOn != "" && strings.Contains(s, p.splitOn) {
		return strings.Split(s, p.splitOn)
	}
	lines := strings.Split(s, "\n")
	if p.maxLines > 0 && len(lines) > p.maxLines {
		var out []string
		for i := 0; i < len(lines); i += p.maxLines {
			end := i + p.maxLines
			if end > len(lines) {
				end = len(lines)
			}
			out = append(out, strings.Join(lines[i:end], "\n"))
		}
		return out
	}
	return []string{s}
}

func (p *failingStagePartPlatform) SendTaskTextPart(_ context.Context, _ string, key, body string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.failOnce[p.calls] {
		return "", context.DeadlineExceeded
	}
	p.sent = append(p.sent, stagePartDelivery{key: key, text: body})
	return "msg-" + key, nil
}

func TestFlushStagesPartialMultiPartRetryDoesNotDuplicateAcceptedParts(t *testing.T) {
	t.Run("multi-board-chunk-retry-with-join", func(t *testing.T) {
		engine, _, _, baseItem := heldFixture(t)
		platform := &failingStagePartPlatform{
			progressTestPlatform: newProgressPlatform(),
			maxLines:             1,
			failOnce:             map[int]bool{2: true},
		}
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		b46, b47, b48 := *baseItem, *baseItem, *baseItem
		b46.ID, b46.Short = 46, "任务甲"
		b47.ID, b47.Short = 47, "任务乙"
		b48.ID, b48.Short = 48, "任务丙"
		writeReviewBoard(t, engine, b46, b47, b48)
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "task one", 46); err != nil {
			t.Fatal(err)
		}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws2", "工作区2", "", "task two", 47); err != nil {
			t.Fatal(err)
		}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws3", "工作区3", "", "task three", 48); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, "discord:ws1", taskPostStage, "11项隔离回归通过。")
		engine.taskPoster().post(engine.ctx, platform, "discord:ws2", taskPostStage, "12项隔离回归通过。")
		flushStages(group)
		// Board 48 joins before retry fires.
		engine.taskPoster().post(engine.ctx, platform, "discord:ws3", taskPostStage, "13项隔离回归通过。")
		flushStages(group)

		count := map[string]int{}
		for _, d := range platform.sent {
			for _, tag := range []string{"【任务甲】", "【任务乙】", "【任务丙】"} {
				if strings.Contains(d.text, tag) {
					count[tag]++
				}
			}
		}
		for _, tag := range []string{"【任务甲】", "【任务乙】", "【任务丙】"} {
			if count[tag] != 1 {
				t.Fatalf("expected %s delivered exactly once, got %d (sent=%+v)", tag, count[tag], platform.sent)
			}
		}
	})

	t.Run("single-event-multipart-retry-with-join", func(t *testing.T) {
		engine, _, _, baseItem := heldFixture(t)
		platform := &failingStagePartPlatform{
			progressTestPlatform: newProgressPlatform(),
			splitOn:              "；",
			failOnce:             map[int]bool{2: true},
		}
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		b46, b47 := *baseItem, *baseItem
		b46.ID, b46.Short = 46, "任务甲"
		b47.ID, b47.Short = 47, "任务乙"
		writeReviewBoard(t, engine, b46, b47)
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "task one", 46); err != nil {
			t.Fatal(err)
		}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws2", "工作区2", "", "task two", 47); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, "discord:ws1", taskPostStage, "11项隔离回归通过；性能提升明显。")
		flushStages(group)
		// Board 47 joins before retry fires.
		engine.taskPoster().post(engine.ctx, platform, "discord:ws2", taskPostStage, "12项隔离回归通过。")
		flushStages(group)

		part0Count := 0
		part1Count := 0
		board47Count := 0
		for _, d := range platform.sent {
			if strings.Contains(d.text, "11项隔离回归通过") {
				part0Count++
			}
			if strings.Contains(d.text, "性能提升明显") {
				part1Count++
			}
			if strings.Contains(d.text, "【任务乙】") {
				board47Count++
			}
		}
		if part0Count != 1 || part1Count != 1 || board47Count != 1 {
			t.Fatalf("expected each part delivered once (part0=%d part1=%d board47=%d), sent=%+v", part0Count, part1Count, board47Count, platform.sent)
		}
	})

	t.Run("same-board-new-fact-during-partial-retry", func(t *testing.T) {
		engine, _, _, baseItem := heldFixture(t)
		platform := &failingStagePartPlatform{
			progressTestPlatform: newProgressPlatform(),
			splitOn:              "；",
			failOnce:             map[int]bool{2: true},
		}
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		b46 := *baseItem
		b46.ID, b46.Short = 46, "任务甲"
		writeReviewBoard(t, engine, b46)
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "task one", 46); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, "discord:ws1", taskPostStage, "11项隔离回归通过；性能提升明显。")
		flushStages(group)
		// Same board receives a brand-new stage fact before the partial retry fires.
		engine.taskPoster().post(engine.ctx, platform, "discord:ws1", taskPostStage, "改动已合入。")
		flushStages(group)
		flushStages(group)

		part0Count := 0
		part1Count := 0
		mergedCount := 0
		for _, d := range platform.sent {
			if strings.Contains(d.text, "11项隔离回归通过") {
				part0Count++
			}
			if strings.Contains(d.text, "性能提升明显") {
				part1Count++
			}
			if strings.Contains(d.text, "改动已合入") {
				mergedCount++
			}
		}
		if part0Count != 1 || part1Count != 1 || mergedCount != 1 {
			t.Fatalf("expected part0=1 part1=1 merged=1, got part0=%d part1=%d merged=%d (sent=%+v)", part0Count, part1Count, mergedCount, platform.sent)
		}
	})

	t.Run("unsent-chunk-keeps-retry-budget", func(t *testing.T) {
		engine, _, _, baseItem := heldFixture(t)
		platform := &failingStagePartPlatform{
			progressTestPlatform: newProgressPlatform(),
			maxLines:             1,
			failOnce:             map[int]bool{2: true, 4: true},
		}
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		b46, b47, b48 := *baseItem, *baseItem, *baseItem
		b46.ID, b46.Short = 46, "任务甲"
		b47.ID, b47.Short = 47, "任务乙"
		b48.ID, b48.Short = 48, "任务丙"
		writeReviewBoard(t, engine, b46, b47, b48)
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "task one", 46); err != nil {
			t.Fatal(err)
		}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws2", "工作区2", "", "task two", 47); err != nil {
			t.Fatal(err)
		}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws3", "工作区3", "", "task three", 48); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, "discord:ws1", taskPostStage, "11项隔离回归通过。")
		engine.taskPoster().post(engine.ctx, platform, "discord:ws2", taskPostStage, "12项隔离回归通过。")
		engine.taskPoster().post(engine.ctx, platform, "discord:ws3", taskPostStage, "13项隔离回归通过。")
		// Flush 1: board 46 succeeds (call 1), board 47 fails (call 2), board 48 not yet attempted.
		flushStages(group)
		// Flush 2: board 47 retry succeeds (call 3), board 48 first attempt fails (call 4).
		flushStages(group)
		// Flush 3: board 48 retry succeeds (call 5).
		flushStages(group)

		count := map[string]int{}
		for _, d := range platform.sent {
			for _, tag := range []string{"【任务甲】", "【任务乙】", "【任务丙】"} {
				if strings.Contains(d.text, tag) {
					count[tag]++
				}
			}
		}
		for _, tag := range []string{"【任务甲】", "【任务乙】", "【任务丙】"} {
			if count[tag] != 1 {
				t.Fatalf("expected %s delivered exactly once, got %d (sent=%+v)", tag, count[tag], platform.sent)
			}
		}
	})

	t.Run("waiting-report-replaces-partial-workspace-retry", func(t *testing.T) {
		engine, base := reportFixture(t)
		platform := &reportStagePartPlatform{
			reportTestPlatform: base,
			parts: &failingStagePartPlatform{
				progressTestPlatform: newProgressPlatform(),
				splitOn:              "；",
				failOnce:             map[int]bool{2: true},
			},
		}
		initHeldFixture(t, engine, platform)
		engine.i18n.SetLang(LangChinese)
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}
		if err := engine.ClaimTeamWorkspaceTask(chat, "ws1", "工作区1", "", "collect samples", 46); err != nil {
			t.Fatal(err)
		}
		engine.taskPoster().post(engine.ctx, platform, exitWSKey, taskPostStage, "11项隔离回归通过；性能提升明显。")
		flushStages(group)
		if platform.parts.calls != 2 || len(platform.parts.sent) != 1 {
			t.Fatalf("expected partial first flush (calls=%d sent=%+v)", platform.parts.calls, platform.parts.sent)
		}

		exitByCommand(t, engine, exitWSKey, "#46 28 份样本已收齐，还没结论；卡在管理员授权。\n\n细节：\n等外部：卡在管理员授权\n再看：2h")
		stageQueue.Lock()
		next := stageQueue.groups[group][46]
		stageQueue.Unlock()
		if next.report == "" || !next.current(chat) {
			t.Fatalf("expected current waiting report event queued, got %+v", next)
		}
		flushStages(group)
		flushStages(group)

		var buf strings.Builder
		for _, d := range platform.parts.sent {
			buf.WriteString(d.text)
		}
		if !strings.Contains(buf.String(), "管理员授权") {
			t.Fatalf("waiting report blocker was not delivered; sent=%+v", platform.parts.sent)
		}
		if strings.Contains(buf.String(), "性能提升明显") {
			t.Fatalf("stale workspace tail should not replace waiting report; sent=%+v", platform.parts.sent)
		}
		if !postedWithin(engine, "stage:"+chat, 46, next.claim+string(next.stage), exitHeadlineDedup) {
			t.Fatalf("expected waiting report to be marked posted after delivery")
		}
	})

	t.Run("requeue-does-not-overwrite-newer-different-identity-event", func(t *testing.T) {
		engine, _, _, _ := heldFixture(t)
		platform := newProgressPlatform()
		engine.SetProactiveProgress(true)
		chat := "discord:chat1"
		group := stageGroup{engine.dataDir, chat}

		newer := stageEvent{
			engine:   engine,
			platform: platform,
			board:    46,
			report:   "rep-new",
			claim:    "t2",
			stage:    MsgStageAuthorization,
		}
		newer.queue(chat)

		olderRetry := stageEvent{
			engine:     engine,
			platform:   platform,
			board:      46,
			workspace:  "discord:ws1",
			claim:      "c1",
			sentKey:    "stage:old",
			sentParts:  1,
			frozenLine: "【任务甲】旧进展",
			retried:    true,
		}
		olderRetry.requeue(chat)

		stageQueue.Lock()
		got := stageQueue.groups[group][46]
		delete(stageQueue.groups, group)
		stageQueue.Unlock()
		if !got.sameIdentity(newer) || got.sentParts != 0 || got.frozenLine != "" {
			t.Fatalf("requeue corrupted newer report event: got=%+v", got)
		}

		newerClaim := stageEvent{
			engine:    engine,
			platform:  platform,
			board:     46,
			workspace: "discord:ws2",
			claim:     "c2",
		}
		newerClaim.queue(chat)
		olderRetry.requeue(chat)
		stageQueue.Lock()
		gotClaim := stageQueue.groups[group][46]
		delete(stageQueue.groups, group)
		stageQueue.Unlock()
		if !gotClaim.sameIdentity(newerClaim) || gotClaim.sentParts != 0 || gotClaim.frozenLine != "" {
			t.Fatalf("requeue corrupted newer workspace claim: got=%+v", gotClaim)
		}
	})
}

type reportStagePartPlatform struct {
	*reportTestPlatform
	parts *failingStagePartPlatform
}

func (p *reportStagePartPlatform) PrepareTaskText(s string) []string {
	return p.parts.PrepareTaskText(s)
}

func (p *reportStagePartPlatform) SendTaskTextPart(ctx context.Context, chat, key, body string) (string, error) {
	return p.parts.SendTaskTextPart(ctx, chat, key, body)
}
