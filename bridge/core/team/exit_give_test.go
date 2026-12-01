package team

import (
	"strings"
	"testing"
)

// #1982 (user 11-25 「为什么没给我网页？」「加一个栏目就是返回给用户的东西没有可以填无」): the part for the
// user carries a 「给你的：」 line; the link written only in the details does not reach the user.
func TestReportGiveLine(t *testing.T) {
	const head = "[report] #7 背景：你让我照那份思路改首页。\n新网页已上线。\n要你做的：打开网页看一眼。\n"
	cases := []struct {
		name, body string
		bad        bool
		inSummary  string
	}{
		{"link only in the details (#1981)", head + "我加的：无\n细节：\n入口自验：https://x.pages.dev/a\n", true, ""},
		{"link in the give line", head + "给你的：https://x.pages.dev/a\n我加的：无\n细节：\n入口自验：看过\n", false, "https://x.pages.dev/a"},
		{"give line after 我加的", head + "我加的：无\n给你的：~/work/readme.html\n细节：\n入口自验：看过\n", false, "~/work/readme.html"},
		{"nothing to give", head + "给你的：无\n我加的：无\n细节：\n入口自验：看过\n", false, "给你的：无"},
		{"give line with words only", head + "给你的：新网页\n我加的：无\n细节：\n入口自验：看过\n", true, ""},
		{"newline single path before 我加的", head + "给你的：\n/tmp/demo/output.mp4\n我加的：无\n细节：\n入口自验：看过\n", false, "/tmp/demo/output.mp4"},
		{"newline list items before 我加的", head + "给你的：\n- /tmp/demo/output.mp4\n- https://example.com/preview\n我加的：无\n细节：\n入口自验：看过\n", false, "- https://example.com/preview"},
		{"newline list items after 我加的", head + "我加的：无\n给你的：\n- ~/work/readme.html\n- https://example.com/pr/1\n细节：\n入口自验：看过\n", false, "- https://example.com/pr/1"},
		{"newline none value", head + "给你的：\n无\n我加的：无\n细节：\n入口自验：看过\n", false, "给你的：\n无"},
		{"newline empty before 我加的", head + "给你的：\n我加的：无\n细节：\n入口自验：看过\n", true, ""},
		{"newline blank before 我加的", head + "给你的：\n\n我加的：无\n细节：\n入口自验：看过\n", true, ""},
		{"newline empty before 细节 after 我加的", head + "我加的：无\n给你的：\n细节：\n入口自验：看过\n", true, ""},
		{"newline words only rejected", head + "给你的：\n- 说明文字\n我加的：无\n细节：\n入口自验：看过\n", true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, body, ok := ParseExitKind(c.body)
			if !ok {
				t.Fatal("not a marked reply")
			}
			v := JudgeExit(ExitKindReport, body, false, func(int) bool { return true }, 0)
			give := false
			for _, p := range v.Problems {
				give = give || strings.Contains(p, "给你的")
			}
			if give != c.bad {
				t.Fatalf("give problem = %v, want %v: %q", give, c.bad, v.Problems)
			}
			if !c.bad && len(v.Problems) > 0 {
				t.Fatalf("a path or link in 「给你的」 must not trip the plain-language checks: %q", v.Problems)
			}
			sum, detail := ExitSplit(body)
			if c.inSummary != "" && !strings.Contains(sum, c.inSummary) {
				t.Fatalf("「给你的」 must be in the part posted to the user, got %q", sum)
			}
			if !c.bad && strings.Contains(detail, "给你的") {
				t.Fatalf("「给你的」 leaked into detail: %q", detail)
			}
			if !c.bad && strings.Contains(detail, "example.com/pr/1") {
				t.Fatalf("continuation item leaked into detail: %q", detail)
			}
		})
	}
	if !strings.Contains(ReportSkeleton(7, ""), "给你的："+ReportBlank) {
		t.Fatal("the report skeleton must have a 「给你的：」 blank")
	}
}

func TestReportGiveBlockBoundaries(t *testing.T) {
	const head = "[report] #7 背景：你让我改一项功能。\n已改好。\n要你做的：看一下。\n"

	t.Run("prose after inline give is not swallowed and still checked for jargon and length", func(t *testing.T) {
		for _, prose := range []string{
			"顺便改了 `foo_bar.py` 和 `/srv/x/y.go`。第一句。第二句。第三句。",
			"顺便改了 foo_bar.py 和 /srv/x/y.go。第一句。第二句。第三句。",
		} {
			_, body, ok := ParseExitKind(head + "给你的：/tmp/a.mp4\n" + prose + "\n我加的：无\n细节：\n入口自验：看过\n")
			if !ok {
				t.Fatal("not a marked reply")
			}
			v := JudgeExit(ExitKindReport, body, false, func(int) bool { return true }, 0)
			if len(v.Problems) != 2 {
				t.Fatalf("want 2 problems (jargon + length), got %d: %q", len(v.Problems), v.Problems)
			}
		}
	})

	t.Run("detail lines after give without detail heading stay in detail", func(t *testing.T) {
		for _, entry := range []string{"入口自验：看过", "入口自验：/tmp/proof.png"} {
			_, body, ok := ParseExitKind(head + "我加的：无\n给你的：/tmp/a.mp4\n" + entry + "\n根因：边界判断漏掉非列表行\n")
			if !ok {
				t.Fatal("not a marked reply")
			}
			sum, detail := ExitSplit(body)
			if strings.Contains(sum, "入口自验") || strings.Contains(sum, "根因") {
				t.Fatalf("detail lines leaked into summary: %q", sum)
			}
			if !strings.Contains(detail, entry) || !strings.Contains(detail, "根因：边界判断漏掉非列表行") {
				t.Fatalf("detail missing expected lines: %q", detail)
			}
		}
	})

	t.Run("none give line does not absorb following path", func(t *testing.T) {
		for _, give := range []string{"给你的：无\n/tmp/a.mp4\n", "给你的：\n无\n/tmp/a.mp4\n"} {
			_, body, ok := ParseExitKind(head + give + "我加的：无\n细节：\n入口自验：看过\n")
			if !ok {
				t.Fatal("not a marked reply")
			}
			v := JudgeExit(ExitKindReport, body, false, func(int) bool { return true }, 0)
			if len(v.Problems) == 0 {
				t.Fatalf("path after 「给你的：无」 must still be rejected")
			}
		}
	})

	t.Run("inline item followed by list item keeps both in give", func(t *testing.T) {
		_, body, ok := ParseExitKind(head + "给你的：/tmp/a.mp4\n- https://example.com/b\n我加的：无\n细节：\n入口自验：看过\n")
		if !ok {
			t.Fatal("not a marked reply")
		}
		v := JudgeExit(ExitKindReport, body, false, func(int) bool { return true }, 0)
		if len(v.Problems) != 0 {
			t.Fatalf("unexpected problems: %q", v.Problems)
		}
		sum, detail := ExitSplit(body)
		if !strings.Contains(sum, "/tmp/a.mp4\n- https://example.com/b") || strings.Contains(detail, "example.com/b") {
			t.Fatalf("unexpected split: sum=%q detail=%q", sum, detail)
		}
	})
}
