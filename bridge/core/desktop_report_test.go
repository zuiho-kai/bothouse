package core

import (
	"strings"
	"testing"
)

func TestDesktopWorkspaceReportSummary(t *testing.T) {
	r := desktopWorkspaceReport{Task: 46, Kind: exitKindBatch, Body: "[report] #46 背景：修正构建。\r\n构建现已通过。单元测试通过。第三句放在完整汇报。\r\n要你做的：确认发布窗口。\r\n给你的：\r\n- https://example.com/build/46\r\n- https://example.com/extra\r\n我加的：无\r\n细节：构建日志。"}
	want := "Task #46 · Progress\n构建现已通过。单元测试通过。\nYour action: 确认发布窗口。\nhttps://example.com/build/46"
	if got := r.summary(false); got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}
	r.Kind = exitKindFailed
	r.Body = "The signing certificate expired. Rebuild after renewal."
	if got := r.summary(false); got != "Task #46 · Failed\nThe signing certificate expired. Rebuild after renewal." {
		t.Fatalf("plain failure summary = %q", got)
	}
}

func TestDesktopWorkspaceReportKeepsExternalBlocker(t *testing.T) {
	r := desktopWorkspaceReport{Task: 46, Kind: exitKindBatch, Body: "[report] #46 背景：检查构建。\n已完成编译。\n要你做的：没有。\n给你的：无\n我加的：无\n细节：\n等外部：等待 #51 合入"}
	got := r.summary(false)
	if !strings.Contains(got, "Waiting on 等待 #51 合入") || strings.Contains(got, "Your action:") {
		t.Fatalf("summary of a blocked task = %q", got)
	}
}
