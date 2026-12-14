package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseFollowEvidencePromise(t *testing.T) {
	now := time.Date(2026, 12, 14, 23, 50, 0, 0, time.FixedZone("JST", 9*3600))
	for text, minutes := range map[string]int{
		"做完告诉你。":       30,
		"本龙跑完就通知你":     30,
		"我会在十分钟后回复你":   10,
		"00:05 前做完告诉你": 15,
		"承诺：发测试报告；触发条件：构建结束；截止：2026-12-15 00:10": 20,
	} {
		got := parseFollowEvidence(text, now)
		if got.Promise == "" || got.Trigger == "" || !got.Due.Equal(now.Add(time.Duration(minutes)*time.Minute)) || !got.Check.IsZero() || got.Result != "" {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestParseFollowEvidenceIgnore(t *testing.T) {
	for _, text := range []string{
		"NO_REPLY", "**NO_REPLY**。", "还在等", "接下来等消息", "结果：等待通知", "下一步：继续等", "成果：尚未完成", "风险：无", "没失败", "没有报错",
		"不会做完告诉你", "我没承诺做完告诉你", "做完告诉你吗？", "用户说：做完告诉你", "不要说做完告诉你", "示例：下一步：跑测试",
		"> 做完告诉你\n> 成果：已交付", "“做完告诉你”", "「我会告诉你」是例句", "`做完告诉你`", "```text\n结果：验证通过\n做完告诉你\n```",
	} {
		if got := parseFollowEvidence(text, time.Time{}); got != (followEvidence{}) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestParseFollowEvidenceWake(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	for _, text := range []string{"下一步：重跑构建；执行人：小李；检查时间：10:15", "小李负责重跑构建，15分钟后复查"} {
		got := parseFollowEvidence(text, now)
		if got.Plan != "重跑构建" || got.Actor != "小李" || !got.Check.Equal(now.Add(15*time.Minute)) || got.Result != "" || !got.Due.IsZero() {
			t.Errorf("%q: %+v", text, got)
		}
	}
	got := parseFollowEvidence("下一步：重跑构建；检查时间：25:66", now)
	if got.Plan == "" || got.Actor != "" || !got.Check.IsZero() {
		t.Fatalf("incomplete plan: %+v", got)
	}
	got = parseFollowEvidence("成果：构建通过。风险：磁盘不足；遗漏：文档；改进机会：增加告警；决策：先扩容", now)
	if got.Result != "构建通过" || got.Decision != "先扩容" || !strings.Contains(got.Risk, "文档") || !strings.Contains(got.Risk, "磁盘不足") || !strings.Contains(got.Risk, "告警") {
		t.Fatalf("result: %+v", got)
	}
}

func TestParseFollowEvidenceFailure(t *testing.T) {
	first := parseFollowEvidence("第1次构建失败 token=sampleOne", time.Time{})
	second := parseFollowEvidence("第2次构建又失败 token=sampleTwo", time.Time{})
	other := parseFollowEvidence("下载超时", time.Time{})
	if first.Failure == "" || first.Failure != second.Failure || first.Failure == other.Failure || first.Result != "" {
		t.Fatalf("failure keys: %+v %+v %+v", first, second, other)
	}
	got := parseFollowEvidence("成果：已生成报告 https://example.invalid/?token=sampleOne；风险：泄露密码 sampleTwo；下一步：移除 Bearer sampleThree", time.Time{})
	if strings.Contains(fmt.Sprint(got), "sample") {
		t.Fatal("returned a credential")
	}
}
