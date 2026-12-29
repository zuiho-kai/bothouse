package team

import (
	"strings"
	"testing"
)

const foldDraft = `[report] #7 背景：用户问能不能提速，要先量一下。
做了两项。跑了十轮对比。结果差不多。上线没有。
要你做的：没有
给你的：无
我加的：无
细节：
- 数在 /tmp/out.txt
入口自验：离线回放，成品在 /tmp/out.txt
用户原话逐条：
- 「量一下」—— 做到：数在表里
等外部：无`

func TestFoldReportDraftLengthMovesToDetails(t *testing.T) {
	got, notes := FoldReportDraft(foldDraft, nil)
	if len(notes) == 0 {
		t.Fatal("no fold note")
	}
	_, body, _ := ParseExitKind(got)
	_, line, _ := ExitHeadline(body)
	if p := LengthProblems(ActiveExitRules().withoutGive(line)); p != nil {
		t.Fatalf("still long: %v\n%s", p, got)
	}
	if !strings.Contains(got, "结果差不多。上线没有。") || !strings.Contains(got, "做了什么（超过每段 2 句") {
		t.Fatalf("moved sentences lost:\n%s", got)
	}
	// idempotent
	if again, n := FoldReportDraft(got, nil); again != got || len(n) != 0 {
		t.Fatalf("fold not idempotent: %v\n%s", n, again)
	}
}

func TestFoldLengthKeepsTodoAndAddedWhole(t *testing.T) {
	in := "[report] #7 背景：一。\n做了。\n要你做的：甲。乙。丙。\n给你的：无\n我加的：无\n细节：\n- x"
	got, notes := FoldReportDraft(in, nil)
	if notes != nil || got != in {
		t.Fatalf("要你做的 must never be folded: %v\n%s", notes, got)
	}
}

func TestFoldVentLinesFillsAndDropsBlank(t *testing.T) {
	vents := []string{"bgrun 的 --then 写了不存在的脚本，退出码 1"}
	draft := "[report] #7 背景：一。\n做了。\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n- 卡点「" + VentKey(vents[0]) + "」—— 原因：（待填：为什么卡住，查不了写「没核」）"
	got, notes := FoldReportDraft(draft, vents)
	if len(notes) == 0 {
		t.Fatal("no vent note")
	}
	if strings.Contains(got, ReportBlank) {
		t.Fatalf("blank line kept:\n%s", got)
	}
	_, body, _ := ParseExitKind(got)
	if p := VentReportProblems(body, vents); p != nil {
		t.Fatalf("still unaccounted: %v\n%s", p, got)
	}
	// a draft that already accounts for the vent is left alone
	if again, n := FoldReportDraft(got, vents); again != got || n != nil {
		t.Fatalf("not idempotent: %v", n)
	}
}

func TestFoldSaidEvidenceSharesOnlyWhenEvidenceExists(t *testing.T) {
	notes := "交回骨架\n用户原话逐条：\n- 「量一下」—— （待答）\n"
	got, n := FoldReportDraft(foldDraft, nil)
	_, body, _ := ParseExitKind(got)
	if p := SaidRowsReportProblems(notes, body); p != nil {
		t.Fatalf("row should share the report's evidence: %v\n%s (%v)", p, got, n)
	}
	// no evidence anywhere: stays a problem
	bare := strings.ReplaceAll(strings.ReplaceAll(foldDraft, "/tmp/out.txt", "表里"), "做到：数在表里", "做到：好了")
	got, _ = FoldReportDraft(bare, nil)
	_, body, _ = ParseExitKind(got)
	if p := SaidRowsReportProblems(notes, body); p == nil {
		t.Fatalf("no evidence anywhere must still bounce:\n%s", got)
	}
}

func TestFoldLengthKeepsLabelLinesWhole(t *testing.T) {
	in := "[report] #7 背景：一。\n做了甲。\n原因：乙。\n下一步：丙。\n要你做的：没有\n给你的：无\n我加的：无\n细节：\n- x"
	got, _ := FoldReportDraft(in, nil)
	if !strings.Contains(got, "\n原因：乙。") || !strings.Contains(got, "\n下一步：丙。") {
		t.Fatalf("label lines must stay at line start:\n%s", got)
	}
}
