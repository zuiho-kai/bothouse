package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestAcceptedStageResultTextAllowsSafeEngineeringSummariesAndBlocksPrivateContent(t *testing.T) {
	allowed := []struct {
		name, headline string
	}{
		{
			name:     "over-160-plain-chinese",
			headline: "阶段功能与配置校验已完成并通过隔离测试：任务在状态切换后，满足恢复条件且当前分支指标明显下降时，会按规则切回默认路径，统计记录同步跟随实际分支；可选增强项默认关闭。其余历史用例的失败原因也已逐项查明：一部分在旧基线提交即已失败，另一部分源于缺失的夹具文件，均不涉及本次核心逻辑改动。当前未合并、未发布、未做真实流量验证，后续等待独立复审。",
		},
		{
			name:     "inline-backtick-branch",
			headline: "界面占位缺口已补齐，并核对与预期产物一致；独立复审提出的 3 个问题已按根因修复。复核仍待后续安排，所以尚未合入 `release/main`。未上线。",
		},
		{
			name:     "inline-backtick-relative-path-over-24-chars",
			headline: "缺失的 `pkg/long_component/result_text_test.go` 已补齐：整包不再跳过任何用例，普通运行和 -race 均通过。相关提交仍待复审，尚未合入 `release/main`。未上线。",
		},
		{
			name:     "relative-path-and-line-ref",
			headline: "检查 core/foo.go:12 和 docs/a.md 通过，分支 fix/bar 待复审。",
		},
		{
			name:     "adjacent-relative-branch-and-path",
			headline: "已合入release/main并核对core/foo.go:12，未上线。",
		},
		{
			name:     "ordinary-secret-nouns-without-value",
			headline: "配置检查仅拦截受影响的密钥项，服务令牌与身份绑定校验已补齐。隔离分支自测完，待复审，未上线。",
		},
		{
			name:     "backtick-secret-nouns-without-value",
			headline: "已补齐 `令牌` 和 `密钥` 检查，未上线。",
		},
		{
			name:     "chinese-status-question",
			headline: "已检查令牌是否过期。",
		},
		{
			name:     "backtick-label-chinese-status-question",
			headline: "已检查 `密钥` 是否配置。",
		},
		{
			name:     "branch-containing-sk-substring",
			headline: "已合入 `fix/task-status`，待验证。",
		},
		{
			name:     "relative-path-containing-sk-substring",
			headline: "已核对 docs/task-list.md。",
		},
		{
			name:     "branch-at-short-commit",
			headline: "访问申请流程已补齐并通过隔离验证，改动在 work/sample-change@0a1b2c3，待复审，未上线。",
		},
		{
			name:     "backtick-branch-at-full-commit",
			headline: "已提交 `fix/sample@0123456789abcdef0123456789abcdef01234567`，未上线。",
		},
		{
			name:     "spaced-commit-reference",
			headline: "已本地提交（work/sample-change @ 0a1b2c3），未合入。",
		},
		{
			name:     "separately-quoted-commit-reference",
			headline: "已本地提交（`work/sample-change` @ `0a1b2c3`，另见 `fix/other`@`1b2c3d4`），未合入。",
		},
		{
			name:     "commit-reference-ends-sentence",
			headline: "Patch ready at release/1.2@0a1b2c3d.",
		},
		{
			name:     "uppercase-commit-reference",
			headline: "已提交 fix/sample@0A1B2C3D，未上线。",
		},
		{
			name:     "spaced-slash-separator",
			headline: "甲 / 乙两项均已核对，未上线。",
		},
		{
			name:     "slash-separated-words",
			headline: "合并/上线、导入/导出和（隔离）前端/API 均已核对，未上线。",
		},
		{
			name:     "slash-separated-mixed-list",
			headline: "离线检查完成，`tool.py` 已更新，全程零 PF/路由/Relay/NET/系统设置改动，待复核。",
		},
		{
			name:     "slash-separated-code-and-brackets",
			headline: "已核对 `alpha`/`beta`、`.xlsx`/`.csv`、`gamma`/Delta 与目录链接（junction）/符号链接，误收 2（原 5）/0，未上线。",
		},
		{
			name:     "slash-separated-lowercase-list",
			headline: "零 ab/线路/relay/net/系统设置改动。",
		},
		{
			name:     "english-noun-phrase-after-token",
			headline: "Improved token validation.",
		},
		{
			name:     "english-titlecase-noun-phrase",
			headline: "Updated Token Validation checks.",
		},
		{
			name:     "benign-key-prefix-backtick-mention",
			headline: "已补齐 `sk-`、`ghp_` 前缀过滤，未上线。",
		},
		{
			name:     "benign-key-prefix-list-mention",
			headline: "已屏蔽 sk-、ghp_ 前缀密钥，未上线。",
		},
		{
			name:     "redacted-sk-placeholder",
			headline: "已将日志中的 sk-*** 替换为掩码，未上线。",
		},
		{
			name:     "token-status-expired",
			headline: "已修复 token: expired 未触发重登的问题，未上线。",
		},
		{
			name:     "token-status-invalid",
			headline: "已修复 token: invalid 处理逻辑，未上线。",
		},
		{
			name:     "token-status-expired-chinese-period",
			headline: "已处理 token: expired。",
		},
		{
			name:     "token-status-expired-ascii-period",
			headline: "Handled token: expired.",
		},
		{
			name:     "english-is-read-only",
			headline: "Token is read-only.",
		},
		{
			name:     "english-is-case-sensitive",
			headline: "The token is case-sensitive.",
		},
		{
			name:     "english-is-expired-uppercase",
			headline: "Token is EXPIRED.",
		},
		{
			name:     "english-was-invalid-uppercase",
			headline: "Token was INVALID.",
		},
		{
			name:     "relative-source-path-after-credential-noun",
			headline: "已修复凭据 bridge/core/redact.go 过滤逻辑，未上线。",
		},
		{
			name:     "source-filename-after-token",
			headline: "已修复 token team_result_text.go 过滤逻辑，未上线。",
		},
		{
			name:     "version-after-token",
			headline: "Updated token v2.1 parser.",
		},
		{
			name:     "bracketed-chinese-slash-pair",
			headline: "已核对「开发」/「验收」两阶段，未上线。",
		},
		{
			name:     "heavy-bracket-slash-pair",
			headline: "已核对【隔离】/【线上】状态，未上线。",
		},
		{
			name:     "square-bracket-slash-pair",
			headline: "已核对 [读]/[写] 权限，未上线。",
		},
		{
			name:     "english-is-status",
			headline: "The token is expired and triggers relogin.",
		},
	}

	for _, tc := range allowed {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			got, err := acceptedStageResultText(tc.headline)
			if err != nil || got != tc.headline {
				t.Fatalf("safe conclusion refused or altered: %q, %v", got, err)
			}
		})
	}

	refused := []struct {
		name, headline, leak string
	}{
		{"local-tmp-path", "修复已合并，证据在 /tmp/private/out.log，还没上线。", "/tmp/private"},
		{"local-users-path-backtick", "修复已在 `/Users/alice/repo/worktree` 完成。", "/Users/alice"},
		{"local-volumes-path-backtick", "修复已在 `/Volumes/disk/work/repo` 完成。", "/Volumes/disk"},
		{"root-abs-path", "配置写在 /srv/app/secret.toml，还没上线。", "/srv/app"},
		{"adjacent_absolute_path", "产物写入/srv/app/result.log，未上线。", "/srv/app"},
		{"unicode_absolute_path", "产物在 /srv/内部/result.log，未上线。", "/srv/内部"},
		{"root_file", "产物在 /snapshot，未上线。", "/snapshot"},
		{"adjacent_root_file", "产物写入/snapshot，未上线。", "/snapshot"},
		{"adjacent_unicode_root_file", "产物在/快照，未上线。", "/快照"},
		{"unicode_root_file", "产物在 /快照，未上线。", "/快照"},
		{"file_url", "产物在 file:///srv/app/result.log，未上线。", "file://"},
		{"adjacent_file_url", "产物在file:///srv/app/result.log，未上线。", "file://"},
		{"single_slash_file_url", "产物在 file:/srv/app/result.log，未上线。", "file:/srv"},
		{"windows_forward_slash_path", "产物在 C:/Users/alice/out.log，未上线。", "C:/Users"},
		{"home_path", "产物在 ~alice/.config/out.log，未上线。", "~alice/"},
		{"parent_traversal", "产物在 pkg/../../etc/hosts，未上线。", "../../etc"},
		{"url", "详情见 https://example.invalid/internal/report ，未上线。", "https://example.invalid"},
		{"email", "已发给 alice@example.invalid 确认。", "alice@example.invalid"},
		{"email-hex-label-domain", "已发给 alice@0a1b2c3.example.invalid 确认。", "alice@0a1b2c3"},
		{"email-hyphen-domain", "已发给 alice@0a1b2c3-corp.invalid 确认。", "alice@0a1b2c3"},
		{"email-beside-commit-reference", "fix/sample@0a1b2c3 已发给 alice@example.invalid。", "alice@example.invalid"},
		{"host-login", "已在 alice@buildhost 验证。", "alice@buildhost"},
		{"mention", "请 @alice 复核。", "@alice"},
		{"hex-mention", "请 @0a1b2c3 复核。", "@0a1b2c3"},
		{"hex-mention-after-word", "Ask alice @0a1b2c3 to review.", "@0a1b2c3"},
		{"spaced-email", "已发给 alice @ example.invalid 确认。", "alice @ example.invalid"},
		{"adjacent-hex-mention", "请找@0a1b2c3复核。", "@0a1b2c3"},
		{"platform-mention", "请 <@1234567890> 复核。", "<@1234567890>"},
		{"everyone", "已完成 @everyone 请看。", "@everyone"},
		{"hash-shaped-domain", "结果已交给 alice@deadbeef。", "alice@deadbeef"},
		{"hash-shaped-domain-backtick", "结果已交给 `alice@deadbeef`。", "alice@deadbeef"},
		{"hash-shaped-domain-spaced", "结果已交给 alice @ deadbeef。", "alice @ deadbeef"},
		{"hash-shaped-domain-after-separator", "已通知联系人/alice@deadbeef。", "alice@deadbeef"},
		{"commit-shaped-non-ascii-domain", "已发给 team/alice@deadbeef.例子 确认。", "team/alice@deadbeef"},
		{"fullwidth-email", "结果已交给 alice＠example.invalid。", "alice＠example.invalid"},
		{"fullwidth-hash-email", "结果已交给 ａｌｉｃｅ＠ｄｅａｄｂｅｅｆ。", "ａｌｉｃｅ"},
		{"fullwidth-mention", "修复已完成，通知 ＠everyone。", "＠everyone"},
		{"small-form-mention", "修复已完成，通知 ﹫alice。", "﹫alice"},
		{"commit-reference-then-fullwidth-email", "修复在 fix/sample@deadbeef，通知 alice＠example.invalid。", "alice＠example.invalid"},
		{"fullwidth-slash-path", "产物在 ／Users／alice／out，未上线。", "alice"},
		{"home-after-word", "产物备份/Users/alice/out，未上线。", "/Users/alice"},
		{"nested-path-after-word", "产物打包/build/output，未上线。", "/build/output"},
		{"code-span-path", "产物在 `/build`，未上线。", "/build"},
		{"home-after-code-span", "已核对 `out`/Users/alice/x，未上线。", "/Users/alice"},
		{"single-segment-after-lead-word", "产物存入/snapshot，未上线。", "/snapshot"},
		{"unicode-directory-after-write", "产物写入/快照，未上线。", "/快照"},
		{"unicode-nested-directory-after-save", "产物保存至/构建/输出，未上线。", "/构建"},
		{"unicode-directory-after-bare-save", "产物保存/快照，未上线。", "/快照"},
		{"unicode-directory-after-list", "甲/乙已存入/快照，未上线。", "/快照"},
		{"unicode-directory-after-location-noun", "产物位置/构建/输出，未上线。", "/构建"},
		{"wrapped-directory-after-write", "产物写入/`快照`，未上线。", "快照"},
		{"wrapped-ascii-directory-after-write", "产物写入/`snapshot`，未上线。", "snapshot"},
		{"quoted-directory-after-save", "产物保存至/“构建”/输出，未上线。", "构建"},
		{"bracketed-directory-after-save", "产物保存至/「构建」/输出，未上线。", "构建"},
		{"wrapped-lead-word", "产物 `写入`/快照，未上线。", "/快照"},
		{"wrapped-path-after-word", "产物备份`/snapshot`，未上线。", "/snapshot"},
		{"emphasized-path", "产物写入 _/snapshot_，未上线。", "/snapshot"},
		{"emphasized-parent-traversal", "已核对 _../secret_，未上线。", "secret"},
		{"emphasized-home", "已核对/_Users_/alice/out，未上线。", "alice"},
		{"emphasized-directory-components", "产物备份/__build__/_output_，未上线。", "output"},
		{"struck-home", "已核对/~~Users~~/alice/out，未上线。", "alice"},
		{"spoiler-home", "已核对/||Users||/alice/out，未上线。", "alice"},
		{"zero-width-home", "已核对/\u200bUsers\u200b/alice/out，未上线。", "alice"},
		{"invisible-mark-home", "已核对/\u034fUsers/alice/out，未上线。", "alice"},
		{"variation-selector-home", "已核对/\ufe0fUsers/alice/out，未上线。", "alice"},
		{"invisible-letter-home", "已核对/\u3164Users/alice/out，未上线。", "alice"},
		{"combining-mark-home", "已核对/\u0301Users/alice/out，未上线。", "alice"},
		{"invisible-in-credential-label", "排查发现 to\u200bken=sampleSecretValue 未轮换。", "sampleSecretValue"},
		{"invisible-in-credential-label-plain-value", "排查发现 to\u200bken=demoVal12345 未轮换。", "demoVal12345"},
		{"invisible-in-chinese-label-plain-value", "排查发现 密\u200b钥：demoVal12345 未轮换。", "demoVal12345"},
		{"fullwidth-credential-label-plain-value", "排查发现 ｔｏｋｅｎ＝demoVal12345 未轮换。", "demoVal12345"},
		{"invisible-in-sk-prefix", "配置误写了 s\u200bk-demoVal12345。", "demoVal12345"},
		{"backtick-prefixed-api-key-assignment", "排查发现 `OPENAI_API_KEY` = demoVal12345 未轮换。", "demoVal12345"},
		{"backtick-prefixed-token-chinese-connector", "排查发现 `auth_token` 为 demoVal12345 未轮换。", "demoVal12345"},
		{"backtick-prefixed-password-backtick-value", "排查发现 `db_password` `myPass12345` 未轮换。", "myPass12345"},
		{"suffixed-secret-key", "排查发现 secret_key = demoVal12345 未轮换。", "demoVal12345"},
		{"camelcase-secret-key", "排查发现 secretKey: demoVal12345 未轮换。", "demoVal12345"},
		{"suffixed-token-prod", "排查发现 token_prod=demoVal12345 未轮换。", "demoVal12345"},
		{"suffixed-api-key-v2", "排查发现 api_key_v2=demoVal12345 未轮换。", "demoVal12345"},
		{"access-key-chinese-colon", "排查发现 access_key：demoVal12345 未轮换。", "demoVal12345"},
		{"private-key-chinese-connector", "排查发现 private_key 为 demoVal12345 未轮换。", "demoVal12345"},
		{"credential-backtick-value", "排查发现 credential `demoVal12345` 未轮换。", "demoVal12345"},
		{"passphrase-assignment", "排查发现 passphrase=demoVal12345 未轮换。", "demoVal12345"},
		{"english-is-bare-credential", "Found token is superVal12345 in logs.", "superVal12345"},
		{"spaced-backtick-label-chinese-connector", "Found `api key` 为 demoVal12345 in logs.", "demoVal12345"},
		{"spaced-backtick-label-quoted-value", "Found `api key` \"demoVal12345\" in logs.", "demoVal12345"},
		{"version-prefixed-credential", "Found token v2.1:demoVal12345 in logs.", "demoVal12345"},
		{"english-is-status-prefix-credential", "Token is EXPIRED_demoVal123 in logs.", "EXPIRED_demoVal123"},
		{"english-is-hyphen-colon-credential", "Token is read-only:demoVal123 in logs.", "demoVal123"},
		{"chinese-equals-value", "发现密钥等于 demoVal12345。", "demoVal12345"},
		{"chinese-whether-equals-value", "已检查令牌是否等于 demoVal12345。", "demoVal12345"},
		{"aws-access-key", "配置误写了 AKIAIOSFODNN7EXAMPLE。", "AKIAIOSFODNN7EXAMPLE"},
		{"google-api-key", "配置误写了 AIzaSyDemoKey1234567890。", "AIzaSyDemoKey1234567890"},
		{"slack-token", "配置误写了 xoxb-1234567890-abcdef。", "xoxb-1234567890-abcdef"},
		{"gitlab-pat", "配置误写了 glpat-1234567890abcdef。", "glpat-1234567890abcdef"},
		{"stripe-live-key", "配置误写了 sk_live_1234567890abcdef。", "sk_live_1234567890abcdef"},
		{"unlabelled-jwt", "配置误写了 eyJhbGci.eyJzdWIi.SflKxwRJ。", "eyJhbGci.eyJzdWIi.SflKxwRJ"},
		{"pem-private-key-header", "配置误写了 -----BEGIN RSA PRIVATE KEY-----。", "PRIVATE KEY"},
		{"emphasized-path-after-symbol", "产物就绪✅_/Snapshot_，未上线。", "/Snapshot"},
		{"wrapped-home", "已核对/`Users`/alice/x，未上线。", "alice"},
		{"wrapped-parent-traversal", "产物在 pkg/`..`/secret，未上线。", "secret"},
		{"file-after-word", "请看结果/Snapshot/Report.txt，未上线。", "/Snapshot"},
		{"path-after-relative-branch", "已合入release/main并写入/srv/app/out，未上线。", "/srv/app"},
		{"path-after-list", "甲/乙/Users/alice/out 已核对。", "/Users/alice"},
		{"path-with-commit-reference", "产物在 /srv/app@0a1b2c3，未上线。", "/srv/app"},
		{"token-assignment", "排查发现 token=sampleSecretValue 未轮换。", "sampleSecretValue"},
		{"chinese-secret-assignment", "排查发现 密钥：sampleSecret123 过期。", "sampleSecret123"},
		{"inline_token", "修复中发现 token `demoOnlyNotASecret12345` 未轮换。", "demoOnlyNotASecret12345"},
		{"inline_chinese_secret", "修复中发现 密钥 `demoOnlyNotASecret12345` 未轮换。", "demoOnlyNotASecret12345"},
		{"inline_chinese_secret_no_space", "修复中发现 密钥`demoOnlyNotASecret12345` 未轮换。", "demoOnlyNotASecret12345"},
		{"wrapped_label_inline_value", "修复中发现 `token` `demoOnlyNotASecret12345` 未轮换。", "demoOnlyNotASecret12345"},
		{"wrapped_label_chinese_connector", "修复中发现 `api_key` 为 `demoOnlyNotASecret12345`，未轮换。", "demoOnlyNotASecret12345"},
		{"chinese_value", "修复中发现 密钥为demoOnlyNotASecret12345，未轮换。", "demoOnlyNotASecret12345"},
		{"chinese_is_value", "修复中发现 密钥是demoOnlyNotASecret12345，未轮换。", "demoOnlyNotASecret12345"},
		{"fullwidth_equals", "修复中发现 密码＝demoOnlyNotASecret12345，未轮换。", "demoOnlyNotASecret12345"},
		{"english_is_backtick", "修复中发现 token is `demoOnlyNotASecret12345` 未轮换。", "demoOnlyNotASecret12345"},
		{"bearer-value", "日志里出现了 Bearer sampleBearerToken。", "sampleBearerToken"},
		{"key-prefix", "配置误写了 sk-sampleprefixvalue123。", "sk-sampleprefixvalue123"},
		{"underscore-prefixed-key", "配置误写了 api_sk-sampleprefixvalue123。", "api_sk-sampleprefixvalue123"},
		{"github-pat-prefix", "配置误写了 github_pat_samplevalue12345。", "github_pat_samplevalue12345"},
		{"chinese-whether-assignment", "已检查密钥是否为demoOnlyNotASecret12345。", "demoOnlyNotASecret12345"},
		{"chinese-whether-inline-value", "已检查密钥是否 `demoOnlyNotASecret12345`。", "demoOnlyNotASecret12345"},
		{"chinese-whether-bare-token", "已检查密钥是否 demo1234。", "demo1234"},
		{"chinese-whether-then-real-secret", "已检查令牌是否过期，但密钥是demoOnlyNotASecret12345。", "demoOnlyNotASecret12345"},
		{"bare-digit-token", "发现 token abcd1234 未轮换。", "abcd1234"},
		{"bare-uppercase-token", "发现 token ABCDEFGH 未轮换。", "ABCDEFGH"},
		{"bare-dotted-token", "发现 token eyJhbG.eyJzdW.SflKxw 未轮换。", "eyJhbG.eyJzdW.SflKxw"},
		{"bare-adjacent-cjk-token", "发现 token abc123未轮换。", "abc123"},
		{"bare-underscore-token", "发现 token abc_defg 未轮换。", "abc_defg"},
		{"env-var", "请检查 $HOME 下的配置文件。", "$HOME"},
		{"windows-path", `产物在 C:\Users\alice\out.txt。`, `C:\Users`},
		{"tool-prefix", "Bash go test ./...", "Bash"},
		{"over-max-runes", "修复已合并，" + strings.Repeat("验证记录覆盖启动等待输出错误处理和回退路径，", 18) + "还没上线。", "验证记录覆盖"},
	}

	for _, tc := range refused {
		t.Run("refuse/"+tc.name, func(t *testing.T) {
			if got := publicResultText(tc.headline); got != "" {
				t.Fatalf("strict publicResultText unexpectedly accepted %q: %q", tc.headline, got)
			}
			got, err := acceptedStageResultText(tc.headline)
			if err == nil || got != "" {
				t.Fatalf("unsafe conclusion was not refused: %q", got)
			}
			if strings.Contains(err.text(NewI18n(LangChinese)), tc.leak) {
				t.Fatalf("reason repeats the unsafe text %q: %v", tc.leak, err)
			}
		})
	}

	t.Run("strict-separation", func(t *testing.T) {
		for _, input := range []string{"令牌与身份绑定已补齐。", "修复已合入 `release/main`。", "检查 pkg/long_component/result_text.go 通过。"} {
			if _, err := acceptedStageResultText(input); err != nil || publicResultText(input) != "" {
				t.Errorf("strict/stage separation failed for %q", input)
			}
		}
	})

	t.Run("length-boundary", func(t *testing.T) {
		for _, ch := range []string{"验", "😀"} {
			if _, err := acceptedStageResultText(strings.Repeat(ch, 360)); err != nil {
				t.Errorf("360 runes of %q refused", ch)
			}
			if _, err := acceptedStageResultText(strings.Repeat(ch, 361)); err == nil {
				t.Errorf("361 runes of %q accepted", ch)
			}
		}
	})
}

func stageReleaseFixture(t *testing.T, result string) (*Engine, *reportTestPlatform, *pendingReport) {
	t.Helper()
	engine, platform, _, item := heldFixture(t)
	engine.i18n.SetLang(LangChinese)
	engine.agent = &acceptRestoreAgent{defaultModel: "worker", models: []ModelOption{{Name: "worker"}, {Name: "judge"}}}
	SetDispatchTiers(engine, "worker", "judge", "", "worker")
	item.ClosureOriginal, item.GoalVersion = "实际入口可用", 1
	item.Bound = time.Now().UTC().Format(time.RFC3339Nano)
	writeReviewBoard(t, engine, *item)
	if !engine.holdReportForLead(engine.ctx, platform, "chat1", "ws1", "橘", "#46 "+result+"\n\n细节：隔离验收证据已核对。", exitWSKey, 46, result, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := engine.heldReportFor(46)
	engine.noteScheduledTurn(rec.JobID, item.Chat)
	engine.setTurnModel(item.Chat, "judge")
	return engine, platform, rec
}

func stagePassCall(t *testing.T, engine *Engine, conclusion string) *httptest.ResponseRecorder {
	t.Helper()
	server := &APIServer{engines: map[string]*Engine{engine.name: engine}}
	raw, err := json.Marshal(map[string]any{"board": 46, "action": "pass", "verdict": "隔离证据已核", "by": engine.name, "session": "discord:chat1",
		"closure": goalDecision{Result: "stage", NextAction: "continue", Required: []string{"R1", "隔离"}, Stages: map[string]string{"隔离": "已有证据"}, Remaining: "实际入口验收", Conclusion: conclusion}})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	server.handleTeamReportVerdict(response, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(raw)))
	return response
}

// The pass itself refuses a conclusion that cannot be made public and says why. The report stays
// held and unposted until a pass carries a usable conclusion.
func TestStageReleaseReportsUnpublicConclusionToReviewer(t *testing.T) {
	for _, test := range []struct{ name, result, leak, reason string }{
		{"path", "修复已提交，证据在 /tmp/private/out.log。", "/tmp/private", "本机路径"},
		{"hash-shaped-domain", "修复已提交，已发给 alice@deadbeef。", "alice@deadbeef", "邮箱"},
		{"fullwidth-email", "修复已提交，已发给 alice＠example.invalid。", "alice＠example.invalid", "邮箱"},
		{"email", "修复已提交，已发给 alice@example.invalid。", "alice@example.invalid", "邮箱"},
		{"credential", "修复已提交，token=sampleSecretValue。", "sampleSecretValue", "凭据"},
		{"long", "修复已提交，" + strings.Repeat("逐项验证记录，", 60), "逐项验证记录", "上限"},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, rec := stageReleaseFixture(t, test.result)
			for _, conclusion := range []string{"", test.result} {
				response := stagePassCall(t, engine, conclusion)
				if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), test.reason) || strings.Contains(response.Body.String(), test.leak) {
					t.Fatalf("release did not name the reason: %d %q", response.Code, response.Body.String())
				}
				held := engine.heldReportFor(46)
				if held == nil || held.Key != rec.Key || held.Closure.Reviewer != "" || held.Exception != "" {
					t.Fatalf("refused release changed the held report: %+v", held)
				}
				if _, recorded := taskVerdictSince(engine.dataDir, 46, rec.CreatedAt); recorded || engine.settleFromTaskVerdict(rec.Key) || len(platform.sentTo("discord:chat1")) != 0 {
					t.Fatal("refused release was recorded or posted")
				}
			}
			fixed := "修复已提交到 fix/sample@0a1b2c3，尚未上线。"
			if response := stagePassCall(t, engine, fixed); response.Code != http.StatusOK {
				t.Fatalf("release with a conclusion failed: %d %q", response.Code, response.Body.String())
			}
			posts, inbox := platform.sentTo("discord:chat1"), inboxReports([]*Engine{engine})
			if len(posts) != 1 || len(inbox) != 1 || engine.heldReportFor(46) != nil {
				t.Fatalf("released once on both surfaces: posts=%q inbox=%+v", posts, inbox)
			}
			for surface, text := range map[string]string{"platform": posts[0], "inbox": inbox[0].Text} {
				if !strings.Contains(text, fixed+"\n阶段通过。\n待办：实际入口验收。") || strings.Contains(text, test.leak) {
					t.Errorf("%s = %q", surface, text)
				}
			}
		})
	}
}

func TestStageReleaseShowsReportConclusion(t *testing.T) {
	for name, result := range map[string]string{
		"commit-reference": "访问申请流程已补齐并通过隔离验证，改动在 work/sample-change@0a1b2c3，待复审，未上线。",
		"slash-separators": "离线检查完成，`tool.py` 已更新，全程零 PF/路由/Relay/NET/系统设置改动，待复核。",
	} {
		t.Run(name, func(t *testing.T) {
			engine, platform, _ := stageReleaseFixture(t, result)
			if response := stagePassCall(t, engine, ""); response.Code != http.StatusOK {
				t.Fatalf("release refused: %d %q", response.Code, response.Body.String())
			}
			posts, inbox := platform.sentTo("discord:chat1"), inboxReports([]*Engine{engine})
			if len(posts) != 1 || len(inbox) != 1 || !strings.Contains(posts[0], result) || !strings.Contains(inbox[0].Text, result) {
				t.Fatalf("conclusion lost: posts=%q inbox=%+v", posts, inbox)
			}
		})
	}
}

func TestStageConclusionRefusalIsLocalized(t *testing.T) {
	seen := map[string]bool{}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		for _, text := range []string{"", "token=sampleSecretValue", "alice@example.invalid", "/srv/app", "$HOME", "Bash go test", strings.Repeat("a ", 400)} {
			_, refusal := acceptedStageResultText(text)
			if refusal == nil {
				t.Fatalf("%q accepted", text)
			}
			got := refusal.text(NewI18n(lang))
			if got == "" || strings.Contains(got, "%!") || strings.Contains(got, string(refusal.key)) || !strings.Contains(got, `"conclusion"`) || seen[got] {
				t.Errorf("%s %s: %q", lang, refusal.key, got)
			}
			seen[got] = true
		}
	}
}

// A pass signed before releases were checked, still unposted, gets one review turn for its public
// conclusion. The signature stays, and the report is posted once.
func TestSignedStageWithoutPublicConclusionIsCompleted(t *testing.T) {
	for _, test := range []struct {
		name      string
		exception string
		retried   bool
	}{{"fresh", "", false}, {"failed-post", "delivery_failed", false}, {"review-already-recovered", "delivery_failed", true}} {
		t.Run(test.name, func(t *testing.T) {
			engine, platform, rec := stageReleaseFixture(t, "证据在 /private/legacy/out.log，修复已提交。")
			engine.teamExit.mu.Lock()
			saved := engine.loadReportsLocked()[rec.Key]
			saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1", "隔离"}, Stages: map[string]string{"隔离": "已有证据"}, Remaining: "实际入口验收"}
			saved.Closure.Reviewer, saved.Closure.Coverage, saved.Exception = "first-judge", "隔离证据已核", test.exception
			if test.retried {
				saved.ReviewRetryAt = time.Now().Add(-2 * leadAcceptTimeout)
			}
			if err := engine.saveReportsLocked(); err != nil {
				t.Fatal(err)
			}
			engine.teamExit.mu.Unlock()
			recordTaskVerdict(engine.dataDir, 46, "stage", "隔离证据已核", time.Now())

			engine = restartStageEngine(t, engine, platform)
			store := engine.timerScheduler.Store()
			for range 3 {
				engine.recoverPendingReports(false)
				engine.recoverPendingReports(true)
			}
			held := engine.heldReportFor(46)
			if held == nil || held.JobID == rec.JobID || held.Closure.Reviewer != "first-judge" || len(platform.sentTo("discord:chat1")) != 0 {
				t.Fatalf("signed report was posted, lost or not reopened: %+v", held)
			}
			jobs := 0
			for _, job := range store.List() {
				if job.ReportID == rec.Key && job.ID != rec.JobID {
					jobs++
				}
			}
			job := store.Get(held.JobID)
			if jobs != 1 || job == nil || !strings.Contains(job.Prompt, "conclusion") || staleGoalReview(engine, job) {
				t.Fatalf("want one live turn for the conclusion: jobs=%d job=%+v", jobs, job)
			}

			fixed := "修复已提交，隔离检查通过，未上线。"
			if response := stagePassCall(t, engine, fixed); response.Code != http.StatusConflict {
				t.Fatalf("a pass outside the review turn was taken: %d", response.Code)
			}
			engine.noteScheduledTurn(held.JobID, "discord:chat1")
			engine.setTurnModel("discord:chat1", "judge")
			if response := stagePassCall(t, engine, "证据在 /private/legacy/out.log。"); response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "本机路径") {
				t.Fatalf("second unpublic conclusion: %d %q", response.Code, response.Body.String())
			}
			if response := stagePassCall(t, engine, fixed); response.Code != http.StatusOK {
				t.Fatalf("conclusion refused: %d %q", response.Code, response.Body.String())
			}
			if response := stagePassCall(t, engine, fixed); response.Code == http.StatusOK {
				t.Fatal("a delivered report was released again")
			}
			engine.recoverPendingReports(false)
			engine = restartStageEngine(t, engine, platform)
			engine.recoverPendingReports(false)
			posts := platform.sentTo("discord:chat1")
			if len(posts) != 1 || !strings.Contains(posts[0], fixed) || engine.heldReportFor(46) != nil {
				t.Fatalf("want one post: %q", posts)
			}
			engine.teamExit.mu.Lock()
			defer engine.teamExit.mu.Unlock()
			done := engine.loadReportsLocked()[rec.Key]
			if done.Closure.Reviewer != "first-judge" || done.Closure.Coverage != "隔离证据已核" || done.Verdict != "隔离证据已核" || done.Closure.Remaining != "实际入口验收" {
				t.Fatalf("signature changed: %+v", done)
			}
		})
	}
}

func restartStageEngine(t *testing.T, previous *Engine, platform *reportTestPlatform) *Engine {
	t.Helper()
	previous.cancel()
	engine := NewEngine(previous.name, previous.agent, []Platform{platform}, "", LangChinese)
	t.Cleanup(engine.cancel)
	engine.SetDataDir(previous.dataDir)
	engine.SetTeam(previous.team.dir, "橘", true)
	engine.platformReady = map[Platform]bool{platform: true}
	SetDispatchTiers(engine, "worker", "judge", "", "worker")
	engine.SetTimerScheduler(previous.timerScheduler)
	return engine
}

// Records delivered before releases were checked keep opening in the inbox.
func TestStageInboxOpensDeliveredRecordWithoutPublicConclusion(t *testing.T) {
	engine, _, rec := stageReleaseFixture(t, "修复已提交，证据在 /tmp/private/out.log。")
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "已有证据"}, Remaining: "实际入口验收"}
	saved.Verdict, saved.DeliveredAt = "已核", time.Now()
	engine.teamExit.mu.Unlock()
	inbox := inboxReports([]*Engine{engine})
	if len(inbox) != 1 || !strings.HasPrefix(inbox[0].Text, "阶段通过。\n待办：实际入口验收。") || !strings.Contains(inbox[0].Text, "隔离验收证据已核对。") || strings.Contains(inbox[0].Text, "/tmp/private") {
		t.Fatalf("delivered record did not open: %+v", inbox)
	}
}

// Completing a signed stage pass with a public conclusion must preserve the original
// verdict's recorded unverified scope instead of clearing it on the persisted task verdict.
func TestSignedStageConclusionPreservesOriginalUnverified(t *testing.T) {
	engine, platform, rec := stageReleaseFixture(t, "证据在 /private/legacy/out.log，修复已提交。")
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1", "隔离"}, Stages: map[string]string{"隔离": "已有证据"}, Remaining: "实际入口验收"}
	saved.Closure.Reviewer, saved.Closure.Coverage = "first-judge", "隔离证据已核"
	if err := engine.saveReportsLocked(); err != nil {
		engine.teamExit.mu.Unlock()
		t.Fatal(err)
	}
	engine.teamExit.mu.Unlock()
	origVerdict := formatStoredVerdict("隔离证据已核", "实际入口待后续验证")
	recordTaskVerdict(engine.dataDir, 46, "stage", origVerdict, time.Now())

	engine.noteScheduledTurn(rec.JobID, "discord:chat1")
	engine.setTurnModel("discord:chat1", "judge")
	fixed := "修复已提交，隔离检查通过，未上线。"
	if response := stagePassCall(t, engine, fixed); response.Code != http.StatusOK {
		t.Fatalf("conclusion refused: %d %q", response.Code, response.Body.String())
	}
	if posts := platform.sentTo("discord:chat1"); len(posts) != 1 || !strings.Contains(posts[0], fixed) {
		t.Fatalf("want one post with conclusion: %q", posts)
	}
	tv, ok := taskVerdictSince(engine.dataDir, 46, rec.CreatedAt)
	if !ok || tv.Verdict != origVerdict {
		t.Fatalf("persisted task verdict lost unverified scope: got=%q want=%q", tv.Verdict, origVerdict)
	}
	engine.teamExit.mu.Lock()
	done := engine.loadReportsLocked()[rec.Key]
	engine.teamExit.mu.Unlock()
	if done == nil || done.Verdict != origVerdict {
		t.Fatalf("delivered report verdict lost unverified scope: got=%q want=%q", done.Verdict, origVerdict)
	}
}

// Inbox rendering removes only the structural result section (【做了什么】), leaving a
// 【背景】 section intact even when its wording repeats the conclusion text.
func TestStageInboxPreservesBackgroundMatchingConclusion(t *testing.T) {
	engine, _, rec := stageReleaseFixture(t, "已完成隔离回归。")
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Body = "#46 背景：已完成隔离回归。\n已完成隔离回归。\n要你做的：没有。\n\n细节：隔离验收证据已核对。"
	saved.Headline = "背景：已完成隔离回归。\n已完成隔离回归。\n要你做的：没有。"
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "已有证据"}, Remaining: "实际入口验收"}
	saved.Verdict, saved.DeliveredAt = "已核", time.Now()
	engine.teamExit.mu.Unlock()
	inbox := inboxReports([]*Engine{engine})
	if len(inbox) != 1 {
		t.Fatalf("want one inbox item: %+v", inbox)
	}
	if !strings.Contains(inbox[0].Text, "背景：已完成隔离回归。") {
		t.Fatalf("inbox deleted background text matching conclusion: %q", inbox[0].Text)
	}
	if strings.Count(inbox[0].Text, "已完成隔离回归。") != 2 {
		t.Fatalf("inbox should keep top conclusion and background once each, removing only the result line: %q", inbox[0].Text)
	}
}

// Legacy verdict recovery must match the exact signed stage receipt and never reuse an
// unrelated verdict on the same board item or overwrite a final acceptance verdict.
func TestSignedStageVerdictDoesNotReuseUnrelatedOrFinalVerdict(t *testing.T) {
	t.Run("unrelated-stage-coverage", func(t *testing.T) {
		engine, _, rec := stageReleaseFixture(t, "证据在 /private/legacy/out.log，修复已提交。")
		rec.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "已有证据"}, Remaining: "实际入口验收"}
		rec.Closure.Reviewer, rec.Closure.Coverage = "first-judge", "本轮隔离证据已核"
		recordTaskVerdict(engine.dataDir, 46, "stage", formatStoredVerdict("另一轮证据已核", "旧未验项"), time.Now())
		if got := signedStageVerdict(engine.dataDir, rec); got != "本轮隔离证据已核" {
			t.Fatalf("reused unrelated verdict: got=%q want=%q", got, "本轮隔离证据已核")
		}
	})
	t.Run("final-does-not-inherit-stage-unverified", func(t *testing.T) {
		engine, _, rec := stageReleaseFixture(t, "全部验收已完成。")
		rec.Closure.goalDecision = goalDecision{Result: "final", Required: []string{"R1"}, Stages: map[string]string{"R1": "全部已核"}}
		rec.Closure.Reviewer, rec.Closure.Coverage = "final-judge", "终验全项已核"
		recordTaskVerdict(engine.dataDir, 46, "stage", formatStoredVerdict("终验全项已核", "旧阶段未验项"), time.Now())
		if got := signedStageVerdict(engine.dataDir, rec); got != "终验全项已核" {
			t.Fatalf("final receipt inherited stage unverified verdict: got=%q want=%q", got, "终验全项已核")
		}
	})
}

// A thin report whose conclusion starts with an ordinary bracketed prefix (not an exitPartLabel)
// must still have that conclusion stripped once without deleting the following summary line.
func TestStageInboxStripsBracketedThinReportConclusion(t *testing.T) {
	engine, _, rec := stageReleaseFixture(t, "【隔离验证】修复已通过。")
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Body = "#46 【隔离验证】修复已通过。\n补充说明：尚未上线。\n要你做的：没有。\n\n细节：隔离验收证据已核对。"
	saved.Headline = "【隔离验证】修复已通过。\n补充说明：尚未上线。\n要你做的：没有。"
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1"}, Stages: map[string]string{"R1": "已有证据"}, Remaining: "实际入口验收"}
	saved.Verdict, saved.DeliveredAt = "已核", time.Now()
	engine.teamExit.mu.Unlock()
	inbox := inboxReports([]*Engine{engine})
	if len(inbox) != 1 {
		t.Fatalf("want one inbox item: %+v", inbox)
	}
	if strings.Count(inbox[0].Text, "【隔离验证】修复已通过。") != 1 {
		t.Fatalf("bracketed thin-report conclusion duplicated in inbox: %q", inbox[0].Text)
	}
	if !strings.Contains(inbox[0].Text, "补充说明：尚未上线。") {
		t.Fatalf("following summary line was mistakenly deleted: %q", inbox[0].Text)
	}
}

// Completing a signed stage pass with a corrected public conclusion must not be
// blocked by initial report attachment checks that do not apply to conclusion-only updates.
func TestSignedStageConclusionCorrectionSkipsReviewAttachmentGate(t *testing.T) {
	engine, platform, rec := stageReleaseFixture(t, "成片已导出，证据在 /private/legacy/out.log。")
	engine.teamExit.mu.Lock()
	saved := engine.loadReportsLocked()[rec.Key]
	saved.Body = "#46 成片已导出，证据在 /private/legacy/out.log。\n要你做的：打开页面审一下。\n\n细节：隔离验收证据已核对。"
	saved.Headline = "成片已导出，证据在 /private/legacy/out.log。\n要你做的：打开页面审一下。"
	saved.Closure.goalDecision = goalDecision{Result: "stage", Required: []string{"R1", "隔离"}, Stages: map[string]string{"隔离": "已有证据"}, Remaining: "实际入口验收"}
	saved.Closure.Reviewer, saved.Closure.Coverage = "first-judge", "隔离证据已核"
	if err := engine.saveReportsLocked(); err != nil {
		engine.teamExit.mu.Unlock()
		t.Fatal(err)
	}
	engine.teamExit.mu.Unlock()
	recordTaskVerdict(engine.dataDir, 46, "stage", "隔离证据已核", time.Now())

	engine.noteScheduledTurn(rec.JobID, "discord:chat1")
	engine.setTurnModel("discord:chat1", "judge")
	fixed := "隔离验证已完成，尚未上线。"
	response := stagePassCall(t, engine, fixed)
	if response.Code != http.StatusOK {
		t.Fatalf("signed stage conclusion correction blocked: %d %q", response.Code, response.Body.String())
	}
	posts := platform.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.Contains(posts[0], fixed) {
		t.Fatalf("want one post with corrected conclusion: %q", posts)
	}
}
