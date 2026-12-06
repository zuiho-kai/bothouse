package team

import (
	"strings"
	"unicode"
)

// The user-words checklist (用户原话清单, user 12-01 16:25 「把那个原画做成产品，就是以后打回也就是在原画后面加」):
// one list per task, in the handoff's 「交回骨架」 under 「用户原话逐条：」, one row per thing the user
// said. ws-handoff writes the rows, ws-forward appends the user's later words as new rows and hangs
// every bounce under the row it is about (an indented 「  - 打回…」 line). A [report] answers every
// row again each round: a row left out, a 「做到」 without evidence, or a bounced row called 无关
// sends it back (12-01 forum sample: round six renamed away three titles round five had, and its
// rows still said 做到 with nothing to look at).

// SaidRow is one row of the checklist: the user's words and the bounces hung under it.
type SaidRow struct {
	Quote   string
	Bounces []string
}

// SaidRows reads the checklist rows from a handoff (notes "" or no 「用户原话逐条：」: nil).
// Only the first list counts: the one in the handoff's 「交回骨架」.
func SaidRows(notes string) []SaidRow {
	var rows []SaidRow
	in := false
	for _, ln := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if !in {
			in = ExitRules.saidList.MatchString(ln)
			continue
		}
		t := strings.TrimSpace(ln)
		if m := ExitRules.saidRow.FindStringSubmatch(ln); m != nil {
			rows = append(rows, SaidRow{Quote: m[1]})
			continue
		}
		if rows != nil && ExitRules.saidBounce.MatchString(ln) {
			rows[len(rows)-1].Bounces = append(rows[len(rows)-1].Bounces, t)
			continue
		}
		break // the list ends at the first line that is neither a row nor a bounce under one
	}
	return rows
}

// saidBefore is the report above its 「用户原话逐条」 list.
func saidBefore(body string) string {
	var b []string
	for _, ln := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if ExitRules.saidList.MatchString(ln) {
			break
		}
		b = append(b, ln)
	}
	return strings.Join(b, "\n")
}

// saidNorm keeps letters and digits only, lower-cased: rows are matched on the words, not on
// spacing or punctuation the worker may have changed while copying.
func saidNorm(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// reportSaidAnswers lists the answered rows of a report's 「用户原话逐条」: normalized quote → answer.
func reportSaidAnswers(body string) map[string]string {
	out := map[string]string{}
	in := false
	for _, ln := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if !in {
			in = ExitRules.saidList.MatchString(ln)
			continue
		}
		if m := ExitRules.saidRow.FindStringSubmatch(ln); m != nil {
			out[saidNorm(m[1])] = strings.TrimSpace(m[2])
		}
	}
	return out
}

// saidAnswerOf finds the report's answer to one row: the same words, or the row cut short with 「…」
// by the worker (the report's quote is the start of the row).
func saidAnswerOf(answers map[string]string, quote string) (string, bool) {
	q := saidNorm(quote)
	if a, ok := answers[q]; ok {
		return a, true
	}
	for k, a := range answers {
		if k != "" && strings.HasPrefix(q, k) {
			return a, true
		}
	}
	return "", false
}

func saidShort(q string) string {
	r := []rune(strings.Join(strings.Fields(q), " "))
	if n := ExitRules.Said.QuoteRunes; n > 0 && len(r) > n {
		return "「" + string(r[:n]) + "…」"
	}
	return "「" + string(r) + "」"
}

// SaidRowsReportProblems: why a [report] does not answer the handoff's checklist (nil: it does, or
// the handoff has none). A report waiting on something outside (「等外部：」) is not done and not checked.
func SaidRowsReportProblems(notes, body string) []string {
	rows := SaidRows(notes)
	if rows == nil {
		return nil
	}
	if _, _, waiting := WaitExternalOf(body); waiting {
		return nil
	}
	answers := reportSaidAnswers(body)
	var missing, bare, ignored []string
	for _, r := range rows {
		a, ok := saidAnswerOf(answers, r.Quote)
		switch {
		case !ok:
			missing = append(missing, saidShort(r.Quote))
		case strings.Contains(a, ReportBlank):
			// still blank: ReportPreflight names it already
		case len(r.Bounces) > 0 && ExitRules.saidIrrelevant.MatchString(a):
			ignored = append(ignored, saidShort(r.Quote))
		case ExitRules.saidSkip.MatchString(a):
		case !ExitRules.saidEvidence.MatchString(a):
			bare = append(bare, saidShort(r.Quote))
		}
	}
	var problems []string
	sep := ExitRules.Said.Sep
	if missing != nil {
		problems = append(problems, strings.ReplaceAll(ExitRules.Said.Missing, "{rows}", strings.Join(missing, sep)))
	}
	if ignored != nil {
		problems = append(problems, strings.ReplaceAll(ExitRules.Said.BouncedIgnore, "{rows}", strings.Join(ignored, sep)))
	}
	if bare != nil {
		problems = append(problems, strings.ReplaceAll(ExitRules.Said.NoEvidence, "{rows}", strings.Join(bare, sep)))
	}
	return append(problems, saidNamedProblems(rows, answers, saidBefore(body))...)
}
