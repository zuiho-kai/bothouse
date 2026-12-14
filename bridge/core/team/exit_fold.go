package team

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Hand-back drafts the program can settle itself (#2410). Over three days 124 hand-backs were sent
// back to the workspace and only 77 went through; most reasons were form the program can supply:
// a blocker the vent list already holds (the report had to copy it line by line), a sentence past
// the limit of 背景/做了什么 (it can move into the details), a 「做到」 row without its own path while
// the report shows evidence elsewhere. Those are done here and noted, not bounced. What only the
// worker knows still goes back: a missing row, no evidence anywhere, no 入口自验, a long
// 要你做的/我加的 (a decision or an extra the user must see in full, never moved out of sight).

// FoldReportDraft returns the draft with the settled-by-program parts done, and one note per
// change. vents are the texts of the blockers recorded for the task. A draft that is not a marked
// [report] comes back as it was.
func FoldReportDraft(draft string, vents []string) (string, []string) {
	kind, body, ok := ParseExitKind(draft)
	if !ok || kind != ExitKindReport {
		return draft, nil
	}
	var notes []string
	body, n := foldLengthBody(body)
	notes = append(notes, n...)
	body, n = foldVentLines(body, vents)
	notes = append(notes, n...)
	body, n = foldSaidEvidence(body)
	notes = append(notes, n...)
	if notes == nil {
		return draft, nil
	}
	return strings.ReplaceAll(ExitRules.Mark, "{kind}", kind) + " " + body + "\n", notes
}

// FoldExitLength moves the sentences past the limit of 背景/做了什么 into the details (the bridge
// applies it too, for a hand-back that did not come through the checked th back path).
func FoldExitLength(body string) string {
	out, _ := foldLengthBody(body)
	return out
}

func foldLengthBody(body string) (string, []string) {
	max := ExitRules.Length.MaxSentences
	if max <= 0 || len(ExitRules.Length.Parts) < 4 {
		return body, nil
	}
	first := strings.SplitN(strings.ReplaceAll(body, "\r\n", "\n"), "\n", 2)[0]
	m := ExitRules.headline.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil || m[2] == "" {
		return body, nil
	}
	summary, detail := ExitSplit(body)
	if LengthProblems(withoutGive(summary)) == nil {
		return body, nil
	}
	prefix := first[:strings.LastIndex(first, m[2])]
	lines := strings.Split(summary, "\n")
	var out []string
	moved := make([][]string, 2)
	var count [2]int
	fold := func(part int, text string) string {
		var kept, rest strings.Builder
		start := 0
		var pieces []string
		for _, loc := range ExitRules.sentenceEnd.FindAllStringIndex(text, -1) {
			pieces = append(pieces, text[start:loc[1]])
			start = loc[1]
		}
		pieces = append(pieces, text[start:])
		for _, p := range pieces {
			if strings.TrimSpace(p) == "" {
				if count[part] < max {
					kept.WriteString(p)
				}
				continue
			}
			if count[part] < max {
				count[part]++
				kept.WriteString(p)
			} else {
				rest.WriteString(p)
			}
		}
		if t := strings.TrimSpace(rest.String()); t != "" {
			// one detail line per cut line, so a line that starts with its own label
			// (「原因：」「下一步：」) keeps starting with it where the checks look for it
			moved[part] = append(moved[part], t)
		}
		return kept.String()
	}
	part := 0
	for i := 0; i < len(lines); {
		l := lines[i]
		if ExitRules.give.MatchString(l) {
			e := giveBlockEnd(lines, i)
			out = append(out, lines[i:e]...)
			i = e
			continue
		}
		i++
		if len(out) > 0 && part == 0 {
			part = 1
		}
		cur := ""
		if part < 2 {
			if loc := ExitRules.todo.FindStringIndex(l); loc != nil {
				cur = fold(part, l[:loc[0]])
				part, l = 2, l[loc[0]:]
			}
		}
		if part < 3 && ExitRules.added.MatchString(l) {
			part = 3
		}
		if part < 2 {
			cur = fold(part, l)
			if strings.TrimSpace(cur) == "" && strings.TrimSpace(l) != "" {
				continue
			}
		} else {
			cur += l
		}
		out = append(out, cur)
	}
	var tail []string
	for i, label := range ExitRules.Length.Parts[:2] {
		if moved[i] != nil {
			tail = append(tail, label+"（超过每段 "+strconv.Itoa(max)+" 句，下面是从正文挪来的）：")
			tail = append(tail, moved[i]...)
		}
	}
	if tail == nil {
		return body, nil
	}
	nb := prefix + strings.Join(out, "\n") + "\n细节：\n" + strings.Join(tail, "\n")
	if detail != "" {
		nb += "\n" + detail
	}
	return nb, []string{"「" + strings.Join(partsOf(moved), "」「") + "」写超了句数，多的句子已挪进「细节：」，正文只留前 " + strconv.Itoa(max) + " 句"}
}

func partsOf(moved [][]string) []string {
	var p []string
	for i, m := range moved {
		if m != nil {
			p = append(p, ExitRules.Length.Parts[i])
		}
	}
	return p
}

// foldVentLines writes the line of every recorded blocker the report does not account for, with the
// vent's own text as the cause, and drops the skeleton's blank line for it. The vent list stays the ledger.
func foldVentLines(body string, vents []string) (string, []string) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var add []string
	var keys []string
	seen := map[string]bool{}
	for _, v := range vents {
		key := VentKey(v)
		if key == "" || seen[key] || ventAccounted(lines, key) {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
		cause := strings.Join(strings.Fields(v), " ")
		if utf8.RuneCountInString(cause) > 160 {
			cause = string([]rune(cause)[:160]) + "…"
		}
		if utf8.RuneCountInString(cause) < 4 {
			cause += "（没核）"
		}
		add = append(add, "- 卡点「"+key+"」—— 原因："+cause)
	}
	if add == nil {
		return body, nil
	}
	var kept []string
	for _, ln := range lines {
		n := strings.Join(strings.Fields(ln), " ")
		drop := false
		if strings.Contains(n, ReportBlank) {
			for _, k := range keys {
				if strings.Contains(n, k) {
					drop = true
				}
			}
		}
		if !drop {
			kept = append(kept, ln)
		}
	}
	nb := strings.TrimRight(strings.Join(kept, "\n"), "\n") + "\n\n卡点对账（按卡点记录补入，原因取记录原文）：\n" + strings.Join(add, "\n")
	return nb, []string{"记过的卡点 " + strconv.Itoa(len(add)) + " 条，对账行已按卡点记录补进细节，不用再手写"}
}

// foldSaidEvidence: a row of 「用户原话逐条」 answered 做到 with no path, link or output of its own shares
// evidence the same report shows elsewhere (a link, a local path, or a fenced output). A report with
// no evidence anywhere is left alone and goes back.
func foldSaidEvidence(body string) (string, []string) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	in := false
	bare := map[int]bool{}
	for i, ln := range lines {
		if !in {
			in = ExitRules.saidList.MatchString(ln)
			continue
		}
		m := ExitRules.saidRow.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		a := strings.TrimSpace(m[2])
		if strings.Contains(a, ReportBlank) || ExitRules.saidSkip.MatchString(a) || ExitRules.saidEvidence.MatchString(a) {
			continue
		}
		bare[i] = true
	}
	if len(bare) == 0 {
		return body, nil
	}
	token, fenced := "", false
	for i, ln := range lines {
		if bare[i] || strings.Contains(ln, ReportBlank) {
			continue
		}
		if token == "" {
			if t := ExitRules.entryURL.FindString(ln); t != "" {
				token = t
			} else if t := ExitRules.entryPath.FindString(ln); t != "" {
				token = t
			}
		}
		fenced = fenced || strings.Contains(ln, "```")
	}
	var add string
	switch {
	case token != "":
		add = " （共用证据：" + token + "）"
	case fenced:
		add = " 「见细节里的命令输出」"
	default:
		return body, nil
	}
	for i := range bare {
		lines[i] = strings.TrimRight(lines[i], " \t") + add
	}
	return strings.Join(lines, "\n"), []string{strconv.Itoa(len(bare)) + " 行原话答了做到但没自带证据，已挂上同一份交回里的证据"}
}
