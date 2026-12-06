package team

import (
	"strconv"
	"strings"
)

// The text a lead writes to the user with an attachment (ws-pass <附件> "<话>") reaches the chat as
// written; only a workspace [report] went through JudgeExit before (#2410: the user still got
// reports he could not read, 「看不懂」). UserTextProblems and FoldUserText hold that text to the
// same rules as the part of a report for the user: no board/PR number, path or English identifier
// or table (JargonProblems), at most Length.MaxSentences sentences per paragraph (the rest moves
// under 「细节：」 like FoldReportDraft does), the same sentence limit on 「要你做的」/「我加的」/
// 「给你的」 lines, which are never moved out of sight.

// userTextExempt: a line the sentence fold leaves alone: a decision/extra/give label, a list item,
// a quote, a path or link line.
func userTextExempt(l string) bool {
	t := strings.TrimSpace(l)
	return ExitRules.todo.MatchString(l) || ExitRules.added.MatchString(l) || ExitRules.give.MatchString(l) ||
		strings.HasPrefix(t, ">") || giveListPrefixRe.MatchString(t) || isGiveItemLine(t)
}

// cutSentences splits text after its first max sentences: kept, rest.
func cutSentences(text string, max int) (kept, rest string) {
	n, start := 0, 0
	for _, loc := range ExitRules.sentenceEnd.FindAllStringIndex(text, -1) {
		if n++; n == max {
			start = loc[1]
			return text[:start], text[start:]
		}
	}
	return text, ""
}

// FoldUserText moves the sentences past the limit of every paragraph of text into the 「细节：」
// tail and returns one note per fold. Fenced code, quotes, list items, label lines and an existing
// 「细节」 part are left as they are.
func FoldUserText(text string) (string, []string) {
	max := ExitRules.Length.MaxSentences
	if max <= 0 {
		return text, nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out, moved, tail []string
	var para []string
	fence := false
	flush := func() {
		if len(para) == 0 {
			return
		}
		joined := strings.Join(para, "\n")
		if sentenceCount(joined) > max {
			kept, rest := cutSentences(joined, max)
			out = append(out, strings.TrimRight(kept, " \t\n"))
			if r := strings.TrimSpace(rest); r != "" {
				moved = append(moved, r)
			}
		} else {
			out = append(out, para...)
		}
		para = nil
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			flush()
			fence = !fence
			out = append(out, l)
			continue
		}
		if fence {
			out = append(out, l)
			continue
		}
		if isDetailStart(l) {
			flush()
			tail = lines[i:]
			break
		}
		if t == "" || userTextExempt(l) {
			flush()
			out = append(out, l)
			continue
		}
		para = append(para, l)
	}
	flush()
	if len(moved) == 0 {
		return text, nil
	}
	body := strings.TrimRight(strings.Join(out, "\n"), "\n")
	note := "有 " + strconv.Itoa(len(moved)) + " 段超过每段 " + strconv.Itoa(max) + " 句，多的句子已挪进「细节：」，正文只留前 " + strconv.Itoa(max) + " 句"
	if len(tail) > 0 {
		return body + "\n" + tail[0] + "\n" + strings.Join(moved, "\n") + "\n" + strings.Join(tail[1:], "\n"), []string{note}
	}
	return body + "\n细节：\n" + strings.Join(moved, "\n"), []string{note}
}

// UserTextProblems: why text for the user goes back to its writer; nil: it may go. Run it on the
// text FoldUserText returned.
func UserTextProblems(text string) []string {
	visible := text
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var shown []string
	var problems []string
	fence := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if isDetailStart(l) {
			break
		}
		shown = append(shown, l)
		if ExitRules.todo.MatchString(l) || ExitRules.added.MatchString(l) || ExitRules.give.MatchString(l) {
			if n := sentenceCount(l); ExitRules.Length.MaxSentences > 0 && n > ExitRules.Length.MaxSentences {
				problems = append(problems, strings.NewReplacer("{part}", strings.SplitN(t, "：", 2)[0], "{n}", strconv.Itoa(n),
					"{max}", strconv.Itoa(ExitRules.Length.MaxSentences)).Replace(ExitRules.Length.Msg))
			}
		}
	}
	visible = strings.Join(shown, "\n")
	return append(JargonProblems(visible), problems...)
}
