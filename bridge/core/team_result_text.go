package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// publicResultMaxRunes is the same user-facing evidence cap parseFollowEvidence applies to a
// result statement (team_follow_evidence.go): one or two plain sentences, never a transcript.
// A longer statement is not truncated into a fragment; the caller asks for a short public-safe
// result instead.
const publicResultMaxRunes = 160

// publicResultText turns one original workspace/report sentence into text safe to repeat in a
// chat channel. Anything that may be a path, link, mention, secret, code span or tool line is
// refused whole, so a qualifier is never stripped away to leave a misleading fragment.
func publicResultText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || followPrivate.MatchString(text) || milestoneLocalPath.MatchString(text) || stageInternal.MatchString(text) || strings.ContainsAny(text, "`/$@\\") {
		return ""
	}
	text = strings.TrimSpace(RedactDiagnosticSecrets(text))
	if text == "" || followPrivate.MatchString(text) {
		return ""
	}
	if utf8.RuneCountInString(text) > publicResultMaxRunes {
		return ""
	}
	return quietText(text)
}

// resultSentence gives a copied result sentence its ending back; workspaceFacts splits the
// sentence punctuation off while matching the fact.
func resultSentence(text string) string {
	text = strings.TrimRight(strings.TrimSpace(text), " \t，,；;、")
	if text == "" {
		return ""
	}
	last, _ := utf8.DecodeLastRuneInString(text)
	if strings.ContainsRune("。.!！？?", last) {
		return text
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return text + "。"
		}
	}
	return text + "."
}

func needsResultPieceSpace(left, right string) bool {
	last, _ := utf8.DecodeLastRuneInString(left)
	first, _ := utf8.DecodeRuneInString(right)
	return strings.ContainsRune(".!?。！？", last) && first < utf8.RuneSelf && (unicode.IsLetter(first) || unicode.IsDigit(first))
}

// joinResultPieces concatenates result/status sentences without producing the English
// ".The" form the fixed milestone strings had when several facts were batched.
func joinResultPieces(parts []string) string {
	var out strings.Builder
	previous := ""
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if previous != "" && needsResultPieceSpace(previous, part) {
			out.WriteByte(' ')
		}
		out.WriteString(part)
		previous = part
	}
	return out.String()
}

// reportResultSummary reuses the existing report summary: for a four-part report the
// 【做了什么】 part, for a thin report its first conclusion line. It never falls back to
// the background section, which would put context before the result.
func reportResultSummary(headline string) string {
	full := spaceExitLines(headline)
	for _, line := range strings.Split(full, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "【做了什么】") {
			return strings.TrimSpace(strings.TrimPrefix(line, "【做了什么】"))
		}
	}
	if strings.Contains(full, "【背景】") {
		return ""
	}
	for _, line := range strings.Split(full, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, exitPrefix) {
			return line
		}
	}
	return ""
}

func reportResultText(report *pendingReport) string {
	return publicResultText(reportResultSummary(report.Headline))
}

// Split only at sentence endings; dots inside versions or decimals stay in the sentence.
func resultSentences(text string) []string {
	var sentences []string
	start := 0
	for at, ch := range text {
		end := at + utf8.RuneLen(ch)
		if !strings.ContainsRune("。.!！？?\n", ch) {
			continue
		}
		if ch == '.' && end < len(text) {
			next, _ := utf8.DecodeRuneInString(text[end:])
			if !unicode.IsSpace(next) {
				continue
			}
		}
		sentences = append(sentences, strings.TrimSpace(text[start:end]))
		start = end
	}
	if tail := strings.TrimSpace(text[start:]); tail != "" {
		sentences = append(sentences, tail)
	}
	return sentences
}

// Both delivery surfaces use complete sentences, with exact repeated conclusions omitted
// from the remaining work. Matching whole sentences keeps qualifiers intact.
func stageAcceptanceText(lang *I18n, report *pendingReport) string {
	result := reportResultText(report)
	if result == "" {
		result = lang.T(MsgStageNeedPublicResult)
	}
	text := resultSentence(result) + "\n" + lang.T(MsgStageAccepted)
	seen := map[string]bool{}
	for _, sentence := range resultSentences(result) {
		seen[resultSentence(sentence)] = true
	}
	var remaining []string
	for _, sentence := range resultSentences(report.Closure.Remaining) {
		if sentence = resultSentence(sentence); sentence != "" && !seen[sentence] {
			remaining = append(remaining, sentence)
		}
	}
	if len(remaining) > 0 {
		text += "\n" + lang.Tf(MsgStageRemaining, joinResultPieces(remaining))
	}
	return text
}
