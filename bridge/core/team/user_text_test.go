package team

import (
	"strings"
	"testing"
)

// A lead-written text with an attachment (a real 12-05 acceptance text of the same kind, numbers kept).
const userTextSample = `第1行「然后接着做」要的是改完落到主线，还差两份：00:35 查合并请求 2688 还是 OPEN、CI 没跑完，它上一轮 core 退出码是 3；2690 CI 全绿但还是 OPEN。要补：把退出码 3 红在哪查清，两份都合进主线后带合并时间再交回。第2行：剩下三条接着做完再一起交。已合的五份不用重做；装线上仍等用户点头。
要你做的：没有`

func TestFoldUserTextMovesExtraSentencesToDetails(t *testing.T) {
	got, notes := FoldUserText(userTextSample)
	if len(notes) != 1 {
		t.Fatalf("notes = %v", notes)
	}
	head, detail, _ := strings.Cut(got, "\n细节：\n")
	if ActiveExitRules().sentenceCount(strings.SplitN(head, "\n", 2)[0]) != 2 {
		t.Fatalf("head not cut to 2 sentences:\n%s", got)
	}
	if !strings.Contains(detail, "已合的五份不用重做") || !strings.Contains(head, "要你做的：没有") {
		t.Fatalf("lost text:\n%s", got)
	}
	if again, n := FoldUserText(got); again != got || n != nil {
		t.Fatalf("not idempotent:\n%s", again)
	}
}

func TestFoldUserTextLeavesShortListsFencesAndDetails(t *testing.T) {
	in := "做完了。结果在下面。\n\n- 第一条。第二条。第三条。\n```\na。b。c。\n```\n细节：\n一。二。三。"
	if got, notes := FoldUserText(in); got != in || notes != nil {
		t.Fatalf("changed: %v\n%s", notes, got)
	}
}

func TestFoldUserTextKeepsExistingDetailAfterMoved(t *testing.T) {
	got, _ := FoldUserText("一。二。三。\n细节：\n旧细节")
	if want := "一。二。\n细节：\n三。\n旧细节"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestUserTextProblemsJargonAndLongLabel(t *testing.T) {
	if p := UserTextProblems("已合并 #2690，在 core/team/exit_fold.go。"); len(p) == 0 || !strings.Contains(p[0], "#2690") {
		t.Fatalf("jargon not caught: %v", p)
	}
	if p := UserTextProblems("做完了。\n要你做的：先看。再看。又看。"); len(p) != 1 || !strings.Contains(p[0], "要你做的") {
		t.Fatalf("long label not caught: %v", p)
	}
	if p := UserTextProblems("做完了。\n细节：\n见 #2690 和 exit_fold.go"); p != nil {
		t.Fatalf("details checked: %v", p)
	}
	if p := UserTextProblems(userTextSample); p != nil {
		t.Fatalf("plain sample bounced: %v", p)
	}
}
