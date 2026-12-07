package team

import (
	"strings"
	"testing"
)

func TestVentReportProblems(t *testing.T) {
	vent := "后台命令 1203-122843-full-68971 拦路：失败行 1407/1460，最近一条「ds 失败 HTTP Error 429」"
	if p := VentReportProblems("[report] #1 背景：x\n细节：\n入口自验：ok", []string{vent}); len(p) != 1 || !strings.Contains(p[0], VentKey(vent)) {
		t.Fatalf("missing vent must bounce with the line to copy: %v", p)
	}
	skeleton := "[report] #1\n" + VentReportLine(vent)
	if p := VentReportProblems(skeleton, []string{vent}); len(p) != 1 {
		t.Fatalf("unfilled skeleton line must bounce: %v", p)
	}
	for _, line := range []string{
		"- 卡点「" + VentKey(vent) + "」—— 原因：两个号并发上限 24，开 32 被限流",
		"- 卡点「" + VentKey(vent) + "」—— 没核",
	} {
		if p := VentReportProblems("[report] #1\n"+line, []string{vent}); p != nil {
			t.Fatalf("accounted vent bounced: %q → %v", line, p)
		}
	}
	if p := VentReportProblems("- 卡点「"+VentKey(vent)+"」—— 原因：", []string{vent}); len(p) != 1 {
		t.Fatalf("empty cause must bounce: %v", p)
	}
	if p := VentReportProblems("[report] #1", nil); p != nil {
		t.Fatalf("no vents, no problem: %v", p)
	}
}
