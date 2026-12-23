package team

import (
	"strconv"
	"strings"
)

// UserTextProblems and FoldUserText apply the same plain-language and sentence-limit rules used
// for workspace reports to direct user-facing summaries written by a lead role.

// userTextExempt: a line the sentence fold leaves alone: a decision/extra/give label, a list item,
// a quote, a path or link line.
func (r *teamExitRules) userTextExempt(l string) bool {
	t := strings.TrimSpace(l)
	return r.todo.MatchString(l) || r.added.MatchString(l) || r.give.MatchString(l) ||
		strings.HasPrefix(t, ">") || giveListPrefixRe.MatchString(t) || r.isGiveItemLine(t)
}

// cutSentences splits text after its first max sentences: kept, rest.
func (r *teamExitRules) cutSentences(text string, max int) (kept, rest string) {
	n, start := 0, 0
	for _, loc := range r.sentenceEnd.FindAllStringIndex(text, -1) {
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
	r := ActiveExitRules()
	max := r.Length.MaxSentences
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
		if r.sentenceCount(joined) > max {
			kept, rest := r.cutSentences(joined, max)
			out = append(out, strings.TrimRight(kept, " \t\n"))
			if restTrim := strings.TrimSpace(rest); restTrim != "" {
				moved = append(moved, restTrim)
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
		if r.isDetailStart(l) {
			flush()
			tail = lines[i:]
			break
		}
		if t == "" || r.userTextExempt(l) {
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
	r := ActiveExitRules()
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
		if r.isDetailStart(l) {
			break
		}
		shown = append(shown, l)
		if r.todo.MatchString(l) || r.added.MatchString(l) || r.give.MatchString(l) {
			if n := r.sentenceCount(l); r.Length.MaxSentences > 0 && n > r.Length.MaxSentences {
				problems = append(problems, strings.NewReplacer("{part}", strings.SplitN(t, "：", 2)[0], "{n}", strconv.Itoa(n),
					"{max}", strconv.Itoa(r.Length.MaxSentences)).Replace(r.Length.Msg))
			}
		}
	}
	visible = strings.Join(shown, "\n")
	return append(r.jargonProblems(visible), problems...)
}
