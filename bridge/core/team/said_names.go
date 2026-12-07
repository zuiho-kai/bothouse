package team

import (
	"regexp"
	"strings"
)

// Named objects in a checklist row (#2410): a report that answers a row 「做到」 with a path but
// never mentions the product, issue or scene the user named in that row (12-05: #2397 and #2401
// asked about Antigravity and the report said 「没装、没核」; #2399 never built the 「后端没有
// mythos」 scene) passed the row check, which only looks that the row is answered and has evidence.
// This check pulls the named objects out of the user's words by program and sends the report back
// naming the one missing from its answer. No model.

var (
	saidMentionRe = regexp.MustCompile(`<@[^>]*>|@\S+`)
	saidIssueRe   = regexp.MustCompile(`#\d{2,}`)
	saidQuotedRe  = regexp.MustCompile(`“([^”]{2,8})”|"([^"]{2,8})"|『([^』]{2,8})』|《([^》]{2,8})》`)
	saidWordRe    = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[-_.][A-Za-z0-9]+)*`)
	saidLinkRe    = regexp.MustCompile(`https?://\S+|(?:~|\.{0,2})/[\w.~-]+/\S+`)
	saidSameRe    = regexp.MustCompile(`同上|同一句|同一件|同一处|与上|和上|跟上|重复|同前`)
)

// saidPlainWords are ordinary English and dev words that are not a name when the user writes them.
var saidPlainWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`code test tests testing bug bugs json http https true false null none with from that this
		what when then just like also only some have will would should could into over more most very than them they your
		claude windows mac macos linux bothouse house error must post topic exit status reply replying
		bash shell curl python node npm git github issue issues file files log logs app apps api url link page chat bot
		agent agents model models cli ok okay yes please thanks hello okay`) {
		saidPlainWords[w] = true
	}
}

const saidNamedMax = 4

// saidShortRunes: a row this short or shorter is one pointed ask, so a plain English name in it counts.
const saidShortRunes = 60

// saidNamed is one named object. strict: the row's own answer must say it (an issue number, a word
// in quotation marks, a hyphenated or digit name such as anti-gravity, gpt5). Not strict (a plain
// English name such as mythos, gemini): the report saying it anywhere before the checklist is enough,
// because answers often name the thing in the evidence lines instead of the row.
type saidNamed struct {
	Text   string
	Strict bool
}

// SaidNamedObjects lists what the user named in one checklist row: issue numbers (#2609), words
// in quotation marks, and English names (Antigravity, anti-gravity, mythos, gpt5). Greetings, mood
// words and Chinese phrases are not names. At most saidNamedMax, in the order said.
func SaidNamedObjects(quote string) []string {
	var out []string
	for _, o := range saidNamedOf(quote) {
		out = append(out, o.Text)
	}
	return out
}

func saidNamedOf(quote string) []saidNamed {
	if t := strings.TrimSpace(quote); strings.HasPrefix(t, "[") || strings.HasPrefix(t, "【") || strings.HasPrefix(t, "（") || strings.Contains(t, "原样）") {
		return nil // quoted from someone else, not the user's own words
	}
	q := saidLinkRe.ReplaceAllString(saidMentionRe.ReplaceAllString(quote, " "), " ")
	var out []saidNamed
	seen := map[string]bool{}
	add := func(s string, strict bool) {
		s = strings.TrimSpace(s)
		k := saidNorm(s)
		if k == "" || seen[k] || len(out) >= saidNamedMax {
			return
		}
		seen[k] = true
		out = append(out, saidNamed{s, strict})
	}
	type hit struct {
		at     int
		s      string
		strict bool
	}
	var hits []hit
	for _, m := range saidIssueRe.FindAllStringIndex(q, -1) {
		hits = append(hits, hit{m[0], q[m[0]:m[1]], true})
	}
	for _, m := range saidQuotedRe.FindAllStringSubmatchIndex(q, -1) {
		for g := 1; g < len(m)/2; g++ {
			if m[2*g] >= 0 {
				hits = append(hits, hit{m[0], q[m[2*g]:m[2*g+1]], true})
			}
		}
	}
	short := len([]rune(q)) <= saidShortRunes
	for _, m := range saidWordRe.FindAllStringIndex(q, -1) {
		w := q[m[0]:m[1]]
		k := saidNorm(w)
		hasDigit := strings.ContainsAny(w, "0123456789")
		if hasDigit && len(k) >= 7 { // hash, error code
			continue
		}
		if !short && !strings.Contains(w, "-") && !hasDigit {
			continue // a plain name in a long paste is not a pointed ask
		}
		if strings.ContainsAny(w, "_.") || w == strings.ToUpper(w) && !hasDigit && len(w) > 1 || saidPlainWords[k] || (len(k) < 4 && !(hasDigit && len(k) >= 2)) {
			continue
		}
		hits = append(hits, hit{m[0], w, strings.ContainsAny(w, "-") || hasDigit})
	}
	for i := 1; i < len(hits); i++ { // order said (few hits: insertion sort)
		for j := i; j > 0 && hits[j].at < hits[j-1].at; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	for _, h := range hits {
		add(h.s, h.strict)
	}
	return out
}

// saidNamedProblems: for each row answered with a real answer (not 无关/没做/still blank), the
// named objects of the user's words that the answer does not mention. Rows are matched like
// SaidRowsReportProblems does; a missing row is reported there, not here.
func saidNamedProblems(rows []SaidRow, answers map[string]string, before string) []string {
	bn := saidNorm(before)
	var parts []string
	for _, r := range rows {
		a, ok := saidAnswerOf(answers, r.Quote)
		if !ok || strings.Contains(a, ReportBlank) || ExitRules.saidSkip.MatchString(a) || saidSameRe.MatchString(a) {
			continue
		}
		an := saidNorm(a)
		var miss []string
		for _, o := range saidNamedOf(r.Quote) {
			if !saidMentions(an, saidNorm(o.Text)) && (o.Strict || !saidMentions(bn, saidNorm(o.Text))) {
				miss = append(miss, o.Text)
			}
		}
		if miss != nil {
			parts = append(parts, saidShort(r.Quote)+"缺："+strings.Join(miss, "、"))
		}
	}
	if parts == nil {
		return nil
	}
	return []string{strings.ReplaceAll(ExitRules.Said.NamedMissing, "{rows}", strings.Join(parts, ExitRules.Said.Sep))}
}

// saidMentions: the answer (normalized) says the object, or the first half of it (at least 3
// letters, so 「dsh」 covers 「dshcli」 and a short form covers a long name).
func saidMentions(answer, obj string) bool {
	if d := strings.TrimLeft(strings.TrimPrefix(obj, "pr"), "#"); d != "" && strings.Trim(d, "0123456789") == "" {
		return strings.Contains(answer, d)
	}
	if strings.Contains(answer, obj) {
		return true
	}
	r := []rune(obj)
	n := (len(r) + 1) / 2
	if n < 3 || strings.HasPrefix(obj, "#") {
		return false
	}
	return strings.Contains(answer, string(r[:n]))
}
