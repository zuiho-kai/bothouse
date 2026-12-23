package team

import (
	"regexp"
	"strings"
	"unicode"
)

// The user-words checklist tracks one row per requirement in the handoff's 「用户原话逐条：」 block.
// Later additions append new rows and bounces hang under their row as indented 「  - 打回…」 lines.
// Each [report] answers every row with evidence; missing rows, bare claims, or dismissing a bounced
// row as irrelevant bounce the report back.

// SaidRow is one row of the checklist: the user's words and the bounces hung under it.
type SaidRow struct {
	Quote   string
	Bounces []string
}

// SaidRows reads the checklist rows from a handoff (notes "" or no 「用户原话逐条：」: nil).
// Only the first list counts: the one in the handoff's 「交回骨架」.
func SaidRows(notes string) []SaidRow {
	return ActiveExitRules().saidRows(notes)
}

func (r *teamExitRules) saidRows(notes string) []SaidRow {
	var rows []SaidRow
	in := false
	for _, ln := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if !in {
			in = r.saidList.MatchString(ln)
			continue
		}
		t := strings.TrimSpace(ln)
		if m := r.saidRow.FindStringSubmatch(ln); m != nil {
			rows = append(rows, SaidRow{Quote: m[1]})
			continue
		}
		if rows != nil && r.saidBounce.MatchString(ln) {
			rows[len(rows)-1].Bounces = append(rows[len(rows)-1].Bounces, t)
			continue
		}
		break // the list ends at the first line that is neither a row nor a bounce under one
	}
	return rows
}

// saidBefore is the report above its 「用户原话逐条」 list.
func (r *teamExitRules) saidBefore(body string) string {
	var b []string
	for _, ln := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if r.saidList.MatchString(ln) {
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
func (r *teamExitRules) reportSaidAnswers(body string) map[string]string {
	out := map[string]string{}
	in := false
	for _, ln := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if !in {
			in = r.saidList.MatchString(ln)
			continue
		}
		if m := r.saidRow.FindStringSubmatch(ln); m != nil {
			out[saidKey(m[1])] = strings.TrimSpace(m[2])
		}
	}
	return out
}

// saidKey is the normalized quote of an answered row. Quotes elided in the middle (「头……尾」)
// preserve their segments so they can be matched piece by piece.
func saidKey(quote string) string {
	var parts []string
	for _, p := range strings.FieldsFunc(strings.ReplaceAll(quote, "...", "…"), func(r rune) bool { return r == '…' }) {
		if n := saidNorm(p); n != "" {
			parts = append(parts, n)
		}
	}
	return strings.Join(parts, saidCut)
}

const saidCut = "\x00"

// saidCutHead: the piece before the first 「…」 must be at least this long to name a row.
const saidCutHead = 6

// saidCutMatch: q starts with the first piece of a middle-shortened quote and has the others after it, in order.
func saidCutMatch(q, key string) bool {
	parts := strings.Split(key, saidCut)
	if len(parts) < 2 || len([]rune(parts[0])) < saidCutHead || !strings.HasPrefix(q, parts[0]) {
		return false
	}
	q = q[len(parts[0]):]
	for _, p := range parts[1:] {
		i := strings.Index(q, p)
		if i < 0 {
			return false
		}
		q = q[i+len(p):]
	}
	return true
}

// saidBotRe matches a row opening with a bot tag (e.g. 「【bot】收到…」) that was copied onto the
// checklist by mistake; titles with a URL (e.g. 「【title】 https://…」) still count as user rows.
var saidBotRe = regexp.MustCompile(`^\s*【[\p{L}\p{N}]{1,8}】`)

func saidFromBot(quote string) bool {
	return saidBotRe.MatchString(quote) && !strings.Contains(quote, "http")
}

// saidAnswerOf finds the report's answer to one row: the same words, or the row cut short with 「…」
// by the worker (the report's quote is the start of the row).
func saidAnswerOf(answers map[string]string, quote string) (string, bool) {
	q := saidNorm(quote)
	for _, k := range []string{q, saidKey(quote)} {
		if a, ok := answers[k]; ok {
			return a, true
		}
	}
	for k, a := range answers {
		if k != "" && (strings.HasPrefix(q, k) || saidCutMatch(q, k)) {
			return a, true
		}
	}
	return "", false
}

func (r *teamExitRules) saidShort(q string) string {
	runes := []rune(strings.Join(strings.Fields(q), " "))
	if n := r.Said.QuoteRunes; n > 0 && len(runes) > n {
		return "「" + string(runes[:n]) + "…」"
	}
	return "「" + string(runes) + "」"
}

// SaidRowsReportProblems: why a [report] does not answer the handoff's checklist (nil: it does, or
// the handoff has none). A report waiting on something outside (「等外部：」) is not done and not checked.
func SaidRowsReportProblems(notes, body string) []string {
	return ActiveExitRules().saidRowsReportProblems(notes, body)
}

func (r *teamExitRules) saidRowsReportProblems(notes, body string) []string {
	rows := r.saidRows(notes)
	if rows == nil {
		return nil
	}
	if _, _, waiting := WaitExternalOf(body); waiting {
		return nil
	}
	answers := r.reportSaidAnswers(body)
	var missing, bare, ignored []string
	for _, row := range rows {
		a, ok := saidAnswerOf(answers, row.Quote)
		switch {
		case !ok && len(row.Bounces) == 0 && saidFromBot(row.Quote):
		case !ok:
			missing = append(missing, r.saidShort(row.Quote))
		case strings.Contains(a, ReportBlank):
			// still blank: ReportPreflight names it already
		case len(row.Bounces) > 0 && r.saidIrrelevant.MatchString(a):
			ignored = append(ignored, r.saidShort(row.Quote))
		case r.saidSkip.MatchString(a):
		case !r.saidEvidence.MatchString(a):
			bare = append(bare, r.saidShort(row.Quote))
		}
	}
	var problems []string
	sep := r.Said.Sep
	if missing != nil {
		problems = append(problems, strings.ReplaceAll(r.Said.Missing, "{rows}", strings.Join(missing, sep)))
	}
	if ignored != nil {
		problems = append(problems, strings.ReplaceAll(r.Said.BouncedIgnore, "{rows}", strings.Join(ignored, sep)))
	}
	if bare != nil {
		problems = append(problems, strings.ReplaceAll(r.Said.NoEvidence, "{rows}", strings.Join(bare, sep)))
	}
	return append(problems, r.saidNamedProblems(rows, answers, r.saidBefore(body))...)
}
