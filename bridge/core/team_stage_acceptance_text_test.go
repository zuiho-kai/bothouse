package core

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Exercise the held-report delivery and inbox, with external sends captured by the platform.
func TestStageAcceptanceSentenceBoundaries(t *testing.T) {
	for _, test := range []struct {
		name, result, remaining, wantRemaining string
	}{
		{"phrase", "修复已合并，还没上线。", "实际入口可用验收", "实际入口可用验收。"},
		{"sentences", "修复已合并，还没上线。", "还没上线。部署后再验实际入口。", "还没上线。部署后再验实际入口。"},
		{"retry-sample", "自动重试已上线，首批5笔正常，尚未遇到真实503。", "继续收集真实503样本。确认重试结果后再交回。", "继续收集真实503样本。确认重试结果后再交回。"},
		{"repeated-result", "自动重试已上线，首批5笔正常，尚未遇到真实503。", "自动重试已上线，首批5笔正常，尚未遇到真实503。继续收集真实503样本。", "继续收集真实503样本。"},
		{"repeated-only", "隔离验证通过，尚未上线。", "隔离验证通过，尚未上线", ""},
		{"repeated-sentence", "修复已合并。尚未上线。", "尚未上线。部署后再验实际入口。", "部署后再验实际入口。"},
		{"qualifier", "修复已合并。", "修复已合并，但尚未上线。", "修复已合并，但尚未上线。"},
		{"english", "Patch merged. Not deployed.", "Not deployed. Verify after deployment.", "Verify after deployment."},
		{"multiline", "修复已合并。", "还没上线。\n部署后再验实际入口。", "还没上线。部署后再验实际入口。"},
		{"decimal", "Version 1.2 ready.", "Version 1.2 ready. Verify 1.3 after deployment.", "Verify 1.3 after deployment."},
		{"four-part", "修复已合并，还没上线。", "部署后再验实际入口。", "部署后再验实际入口。"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, _, item := heldFixture(t)
			engine.i18n.SetLang(LangChinese)
			item.ClosureOriginal = "修复后在实际入口可用"
			item.GoalVersion = 1
			item.Bound = time.Now().UTC().Format(time.RFC3339Nano)
			item.Post = "https://example.com/tasks/46"
			writeReviewBoard(t, engine, *item)
			body := "#46 " + test.result + "\n\n细节：隔离验收证据已核对。"
			headline := test.result
			if test.name == "four-part" {
				headline = "背景：验证汇报。\n" + test.result + "\n要你做的：部署后验证。\n我加的：无"
				body = "#46 " + headline + "\n\n细节：隔离验收证据已核对。"
			}
			if !engine.holdReportForLead(engine.ctx, platform, "chat1", "ws1", "橘", body, exitWSKey, 46, headline, "", "", item) {
				t.Fatal("report was not held")
			}
			rec := engine.heldReportFor(46)
			if rec == nil || rec.Closure == nil {
				t.Fatalf("missing goal review: %+v", rec)
			}
			engine.teamExit.mu.Lock()
			saved := engine.loadReportsLocked()[rec.Key]
			saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "隔离验证通过"}, Remaining: test.remaining}
			saved.Closure.Worker, saved.Closure.Reviewer, saved.Closure.Coverage = "worker", "reviewer", "隔离证据已核"
			if err := engine.saveReportsLocked(); err != nil {
				engine.teamExit.mu.Unlock()
				t.Fatal(err)
			}
			engine.teamExit.mu.Unlock()
			if err := engine.deliverHeldReport(rec.Key, "逐条：隔离证据成立", false); err != nil {
				t.Fatal(err)
			}
			posts := platform.sentTo("discord:chat1")
			platform.mu.Lock()
			total := len(platform.out)
			platform.mu.Unlock()
			if len(posts) != 1 || total != 1 {
				t.Fatalf("expected one routed delivery: posts=%q total=%d", posts, total)
			}
			server := NewManagementServer(0, "inbox-test-token", nil)
			server.RegisterEngine(engine.name, engine)
			inbox := (&inboxFixture{t: t, handler: server.buildHandler(http.NewServeMux())}).list()
			if len(inbox) != 1 || inbox[0].BoardID != 46 || inbox[0].Channel != "discord:chat1" || inbox[0].TaskURL != item.Post || !strings.Contains(inbox[0].Title, "验证报告") {
				t.Fatalf("inbox lost task identity: %+v", inbox)
			}
			for surface, text := range map[string]string{"platform": posts[0], "inbox": inbox[0].Text} {
				t.Logf("%s captured: %q", surface, text)
				resultAt, stageAt := strings.Index(text, test.result), strings.Index(text, "阶段通过。")
				if resultAt < 0 || stageAt < resultAt || strings.Count(text, test.result) != 1 {
					t.Errorf("%s result not first and intact exactly once: %q", surface, text)
				}
				if test.wantRemaining != "" {
					if !strings.Contains(text, "阶段通过。\n待办："+test.wantRemaining) {
						t.Errorf("%s remaining sentences not separated or preserved: %q", surface, text)
					}
				} else if strings.Contains(text, "待办：") {
					t.Errorf("%s repeated conclusion became a task: %q", surface, text)
				}
			}
			if !strings.Contains(posts[0], "验证报告") || !strings.Contains(inbox[0].Text, "隔离验收证据已核对。") {
				t.Fatalf("task label or report details lost: posts=%q inbox=%+v", posts, inbox)
			}
			if test.name == "four-part" && (!strings.Contains(inbox[0].Text, "背景：验证汇报。") || !strings.Contains(inbox[0].Text, "要你做的：部署后验证。")) {
				t.Fatalf("report context or action lost: %q", inbox[0].Text)
			}
		})
	}
}
