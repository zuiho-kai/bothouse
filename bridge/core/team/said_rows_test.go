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
