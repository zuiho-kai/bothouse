package team

import (
	"strings"
	"testing"
)

const saidNotes = "## 交回骨架\n```\n用户原话逐条：\n- 「回答输入框可以保留」—— （待填：做到没有、证据；和这件活无关写「无关」）\n  - 打回 12-01 15:57：输入框没了\n- 「标题要短」—— （待填：做到没有、证据；和这件活无关写「无关」）\n- 「修」—— （待填：做到没有、证据；和这件活无关写「无关」）\n```\n"

func TestSaidRowsReportProblems(t *testing.T) {
	if got := SaidRows(saidNotes); len(got) != 3 || len(got[0].Bounces) != 1 {
		t.Fatalf("rows %+v", got)
	}
	ok := "用户原话逐条：\n- 「回答输入框可以保留」—— 做到：/Users/x/shots/q.png 底部有输入框\n- 「标题要短」—— 做到：搜索页第一条「怎么用 H3 生成视频？」\n- 「修」—— 无关\n"
	if p := SaidRowsReportProblems(saidNotes, ok); p != nil {
		t.Fatalf("want none, got %v", p)
	}
	bad := "用户原话逐条：\n- 「回答输入框可以保留」—— 无关\n- 「标题要短」—— 做到，见截图\n"
	p := strings.Join(SaidRowsReportProblems(saidNotes, bad), "\n")
	for _, want := range []string{"没答", "「修」", "打回过", "没给证据", "「标题要短」"} {
		if !strings.Contains(p, want) {
			t.Fatalf("missing %q in %s", want, p)
		}
	}
	if SaidRowsReportProblems("no list", bad) != nil {
		t.Fatal("old handoff without a checklist is not checked")
	}
}

func TestSaidNamedObjects(t *testing.T) {
	cases := map[string][]string{
		"claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗": {"anti-gravity"},
		"让mythos 看看怎么全都搞过来":                             {"mythos"},
		"漏了 issue #2609":                                {"#2609"},
		"好的谢谢，辛苦了":                                      nil,
		"<@1468663018463301632> 你先跟我对齐一下":               nil,
		"改成 “黑名单” 就行，用 gpt5 试":                          {"黑名单", "gpt5"},
	}
	for q, want := range cases {
		got := SaidNamedObjects(q)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q: got %v want %v", q, got, want)
		}
	}
}

func TestSaidNamedMissing(t *testing.T) {
	notes := "用户原话逐条：\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— （待填：做到没有、证据）\n- 「让mythos 看看怎么全都搞过来」—— （待填：做到没有、证据）\n"
	bad := "用户原话逐条：\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— 答：Claude Code 不会；那台机器没装它，没核（/Users/x/a.log）\n- 「让mythos 看看怎么全都搞过来」—— 无关\n"
	p := strings.Join(SaidRowsReportProblems(notes, bad), "\n")
	if !strings.Contains(p, "缺：anti-gravity") || strings.Contains(p, "mythos") {
		t.Fatalf("got %s", p)
	}
	ok := strings.Replace(bad, "那台机器没装它，没核", "Antigravity 在测试机真装核过", 1)
	if p := SaidRowsReportProblems(notes, ok); p != nil {
		t.Fatalf("want none, got %v", p)
	}
}

// Real rows of #2397 / #2401 (12-05): the first-round answer 「没装、没核」 never named Antigravity
// and was bounced by the lead; the second-round answers name it and must pass.
func TestSaidNamedReplay2397(t *testing.T) {
	notes := "用户原话逐条：\n- 「根因 别家的登录别也给我搞得登不上」—— （待填）\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— （待填）\n"
	first := "用户原话逐条：\n- 「根因 别家的登录别也给我搞得登不上」—— 做到：已改成照 CLI 自己的规则（/Users/x/after2.log）\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— 答：Claude Code 不会；那台机器没装它，没核（/Users/x/a.log）\n"
	if p := strings.Join(SaidRowsReportProblems(notes, first), ""); !strings.Contains(p, "缺：anti-gravity") {
		t.Fatalf("first round must be bounced naming anti-gravity: %q", p)
	}
	second := strings.Replace(first, "那台机器没装它，没核", "Antigravity 在 winlocal 真装核过，登录存系统凭据", 1)
	if p := SaidRowsReportProblems(notes, second); p != nil {
		t.Fatalf("second round must pass: %v", p)
	}
	same := "用户原话逐条：\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— 做到（同一句重发）：/Users/x/a.log\n"
	if p := SaidRowsReportProblems("用户原话逐条：\n- 「claude code 还有 anti-gravity cli 之类的呢 会出现这个问题吗」—— （待填）\n", same); p != nil {
		t.Fatalf("same-as-above row must pass: %v", p)
	}
}

// #2522: a quote shortened in the middle still answers its row; a teammate's message on the list is nobody's ask.
func TestSaidRowsMiddleCutAndBotRow(t *testing.T) {
	notes := "用户原话逐条：\n- 「[replying to 橘: 做完了清理硬盘腾空间，细节如下] 那剩下的呢」—— （待填）\n- 「【彩虹猫】收到，傍晚那次提交」—— （待填）\n- 「【片名】 https://b23.tv/x」—— （待填）\n"
	body := "#1 背景：x\n用户原话逐条：\n- 「[replying to 橘: 做完了清理硬盘……] 那剩下的呢」—— 无关\n"
	p := strings.Join(SaidRowsReportProblems(notes, body), "\n")
	if strings.Contains(p, "replying") || strings.Contains(p, "彩虹猫") || !strings.Contains(p, "片名") {
		t.Fatalf("problems = %q", p)
	}
}

// #2522: 「没用上」「没用过」 say something was not used, not that the result is useless.
func TestResponsibilityNotUsedIsNotUseless(t *testing.T) {
	for _, s := range []string{"第一轮精排没用上", "还没用真的安装包装一遍", "四个没用过的插件", "我没用瑞凤的账号"} {
		if p := ResponsibilityReportProblems(s + "\n细节：\nx"); p != nil {
			t.Errorf("%q: %v", s, p)
		}
	}
	for _, s := range []string{"换了几种问法都没用。", "这招没用了", "试过，没用"} {
		if ResponsibilityReportProblems(s+"\n细节：\nx") == nil {
			t.Errorf("%q: want a problem", s)
		}
	}
}
