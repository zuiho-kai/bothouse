package core

import (
	"fmt"
	"regexp"
	"strings"
)

// A verdict that says the acceptance did not cover the work, the user's goal was not met, or the
// decision is left to someone else cannot close the task (user 11-26 「为什么没事件触发，你这个
// 不连贯，没有验收」). Before this, #2026 passed with 「只核了数字表，未读 summary 全文」 and #2030
// passed with 「结论没过关、最近差 1 个点…放行」; both closed as done, and the decision they left
// open went nowhere.
//
// The gate refuses the pass at the tool boundary, so the lead's own turn gets the error and must
// finish the check, send the question (bothouse send --ask-user) or send the work back. The task is
// not closed and the report stays held, so nothing ends silently.
//
// 来源：#2032 交接里橘的记录（任务板事件 #2026 10:28:06 交回、10:28:20 收口；#2030 11:11 交回、
// 11:12 收口；两条 verdict 分别自认没读完和没过关）。
var (
	// deferred: the verdict hands the decision to someone else instead of deciding or asking.
	verdictDeferRe = regexp.MustCompile(`等\s*(?:用户|主角色|派活人|你|他|她|谁)(?:\s*和\s*用户)?\s*(?:来)?\s*(?:定|拍板|决定|答复|定夺)|待定|让用户定|交给用户定|看用户(?:怎么)?定`)
	// unmet: the verdict itself says the user's goal was not reached.
	verdictUnmetRe = regexp.MustCompile(`没过关|未过关|没达标|未达标|没达到|未达到|不合格|未通过|没做到|未做到|还差|差\s*[0-9一二两几]+\s*(?:个)?(?:点|百分点)|不如现在|没比现在|没压过`)
	// incomplete: the verdict admits the check did not cover the work.
	verdictIncompleteRe = regexp.MustCompile(`未(?:读|看|核|查|验|对)(?:完|过|全文)?|没(?:读|看|核|查|验|对)(?:完|过|全文)?|只(?:核|看|查|对|验)了`)
	// stepSubject: the clause before an unmet word names a check, a step or a test run (「合并闸门登记
	// 未通过」「有 2 个用例未通过，develop 原样也不过」). That is a factual note about a tool, not the
	// user's goal; #2208 (12-01) was refused once for it. goalSubject wins when the clause also names
	// the goal (「用户要的第 2 条测试未通过」 still counts).
	verdictStepSubjectRe = regexp.MustCompile(`(?i)闸门|门禁|检查|校验|测试|单测|用例|lint|\bci\b|job|check|core-?\d|e2e|钩子|hook|流水线|workflow|登记|步骤|构建|编译|build`)
	verdictGoalSubjectRe = regexp.MustCompile(`目标|原话|要求|用户|第\s*[0-9一二三四五六七八九十]+\s*条|[①②③④⑤⑥⑦⑧⑨⑩]|这件活|本活|结论|整体|验收|效果|成品`)
	// verdictClauseCut: where the subject of an unmet word starts.
	verdictClauseCut = regexp.MustCompile(`[，,、：:（(]`)
	// absolved: the sentence says there was nothing left unread/unmet, not that it was skipped.
	verdictAbsolveRe = regexp.MustCompile(`(?:没有|无|不存在|不用|不必|不需要|不是)[^，。；\n]{0,6}(?:未读|没看|未核|没核|未验|没验|没过关|未过关|未通过|没通过|没做到|等用户|待定)|(?:未|没)(?:读|看|核|查|验)(?:的)?(?:部分|地方|东西)?[：:]\s*(?:无|没有|0)`)
	// self-hold: closing with an unnumbered "I'll finish the leftover myself" drops the follow-up (#2758 / #2764).
	verdictSelfHoldRe = regexp.MustCompile(`我自己收|留给自己收|回头我自己|后续我自己|我回头补|自己收尾`)
	verdictTrackIDRe  = regexp.MustCompile(`#\d+|已开卡|已进待办|已放弃|放弃`)
	// board label: the task board's own section name (「①等你定」), not a verdict that
	// hands the decision to the user. Only the circled form is a label; a bare
	// 「等你定」 in the verdict body still counts as deferring.
	verdictBoardLabelRe = regexp.MustCompile(`[①❶]\s*等(?:你|用户)定`)
)

// verdictGateProblem: why this pass verdict cannot close the task, "" when it can. A progress
// report (Waiting) and a batch delivery are not final: their verifier may legitimately report a
// partial check or a question, so the gate only applies to a final report.
func verdictGateProblem(rec *pendingReport, verdict string) string {
	return verdictGateProblemWithScope(rec, verdict, false, "")
}

// verdictGateProblemWithScope enforces outcome checks (deferred/unmet) on both verdict and
// unverified, while checking incomplete-review wording only against verdict when scopeChecked is
// false so out-of-scope disclosures in unverified and explicit --scope-checked passes are not
// misclassified.
func verdictGateProblemWithScope(rec *pendingReport, verdict string, scopeChecked bool, unverified string) string {
	if rec == nil || rec.Waiting || rec.Batch {
		return ""
	}
	board := rec.Board
	if why := verdictOutcomeProblem(board, verdict); why != "" {
		return why
	}
	if strings.TrimSpace(unverified) != "" {
		if why := verdictOutcomeProblem(board, unverified); why != "" {
			return why
		}
	}
	if scopeChecked {
		return ""
	}
	return verdictIncompleteProblem(board, verdict)
}

const reworkCommand = `th no %d "能定：<已核实的事实>；还缺：<哪条没过、要补什么>；下一棒：原工作区"`

func verdictOutcomeProblem(board int, text string) string {
	for _, sentence := range cleanVerdictSentences(text) {
		if m := verdictDeferRe.FindString(sentence); m != "" {
			return fmt.Sprintf("验收结论把决定留给了别人（「%s」），这件活不能这样收口，任务没有关。"+
				"二选一：你能定的，直接把结论写进 --verdict 再放行；要用户定的，先在本频道用 "+
				"bothouse send --ask-user -m \"<大白话问题>\" 把问题发出去（任务留在板上等答复），再决定放行或打回；"+
				"没做到就 "+reworkCommand+" 打回。", m, board)
		}
		if m := verdictUnmetMatch(sentence); m != "" {
			return fmt.Sprintf("验收结论说用户原话要的目标没达到（「%s」），不能按做完收，任务没有关。"+
				"没做到就 "+reworkCommand+" 打回，或者接着派下一轮；做到了再放行。", m, board)
		}
		if m := verdictSelfHoldRe.FindString(sentence); m != "" && !verdictTrackIDRe.MatchString(sentence) {
			return fmt.Sprintf("验收结论留了剩余项（「%s」）但没带任务卡号或放弃说明，这样收口后剩余项会悬空，任务没有关。"+
				"请先当场 board add / board backlog 补上新卡号（或写明放弃原因），再带着卡号放行；仍要工作区补完就 "+reworkCommand+" 打回。", m, board)
		}
	}
	return ""
}

// verdictUnmetMatch: the first unmet word in sentence that speaks of the goal, "" when every one
// is about a check or step (see verdictStepSubjectRe).
func verdictUnmetMatch(sentence string) string {
	for _, loc := range verdictUnmetRe.FindAllStringIndex(sentence, -1) {
		pre := sentence[:loc[0]]
		if cut := verdictClauseCut.FindAllStringIndex(pre, -1); len(cut) > 0 {
			pre = pre[cut[len(cut)-1][1]:]
		}
		if verdictStepSubjectRe.MatchString(pre) && !verdictGoalSubjectRe.MatchString(pre) {
			continue
		}
		return sentence[loc[0]:loc[1]]
	}
	return ""
}

func verdictIncompleteProblem(board int, verdict string) string {
	for _, sentence := range cleanVerdictSentences(verdict) {
		if m := verdictIncompleteRe.FindString(sentence); m != "" {
			return fmt.Sprintf("验收结论自己说没看完/没核（「%s」），默认规则不能放行，任务没有关。"+
				"若确实没核完，核完再放行或 "+reworkCommand+" 打回让工作区补证据；"+
				"若指派范围内已核完、仅需如实说明范围外未验项，请把范围外未验项改写进 --unverified \"<说明>\"；"+
				"若范围内已全核、仅因描述根因或引用字眼带到该词，放行时加 --scope-checked 显式确认。", m, board)
		}
	}
	return ""
}

func cleanVerdictSentences(text string) []string {
	// Strip citations before splitting: a board name or a user sentence quoted in the
	// verdict must not be read as the verdict's own words (#2404: citing 「等你定」 was
	// refused as if the decision were left to the user).
	text = verdictOutsideQuotes(text)
	text = verdictBoardLabelRe.ReplaceAllString(text, " ")
	var out []string
	for _, sentence := range verdictSentences(text) {
		sentence = strings.TrimSpace(verdictAbsolveRe.ReplaceAllString(strings.TrimSpace(sentence), ""))
		if sentence != "" {
			out = append(out, sentence)
		}
	}
	return out
}

func formatStoredVerdict(verdict, unverified string) string {
	unverified = strings.TrimSpace(unverified)
	if unverified == "" {
		return verdict
	}
	return verdict + "\n未验（范围外）：" + unverified
}

// verdictOutsideQuotes drops what the verdict cites: a quoted board section name or a
// quoted sentence is being referred to, not said. #2404 was refused because its verdict
// cited the board's 「等你定」; a real deferral written outside the quotes still refuses.
func verdictOutsideQuotes(s string) string {
	pairs := map[rune]rune{'「': '」', '『': '』', '“': '”', '‘': '’', '"': '"'}
	runes := []rune(s)
	var b strings.Builder
	for i := 0; i < len(runes); {
		if close, ok := pairs[runes[i]]; ok {
			j := i + 1
			for j < len(runes) && runes[j] != close {
				j++
			}
			if j < len(runes) { // closed quote: drop what it holds
				b.WriteRune(' ')
				i = j + 1
				continue
			}
		}
		b.WriteRune(runes[i]) // unclosed quote: keep it, cannot tell where the citation ends
		i++
	}
	return b.String()
}

// verdictSentences splits a verdict at sentence ends so an absolved clause (「没看的部分：无」)
// does not hide a real admission in the next clause.
func verdictSentences(verdict string) []string {
	return strings.FieldsFunc(verdict, func(r rune) bool {
		return r == '\n' || r == '。' || r == '；' || r == ';'
	})
}
