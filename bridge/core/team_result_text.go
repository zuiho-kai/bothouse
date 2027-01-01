package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// publicResultMaxRunes is the same user-facing evidence cap parseFollowEvidence applies to a
// result statement (team_follow_evidence.go): one or two plain sentences, never a transcript.
// A longer statement is not truncated into a fragment; the caller asks for a short public-safe
// result instead.
const publicResultMaxRunes = 160

// stageAcceptanceMaxRunes allows a concise multi-sentence summary on an already-accepted stage
// report instead of applying the single-clause follow-evidence cap whole-line. Downstream
// linked-report budgeting still enforces the platform message ceiling.
const stageAcceptanceMaxRunes = 360

var (
	// Accepted stage summaries are not stripped of inline code before delivery, so ordinary
	// ASCII-leading relative file/branch names are safe while actual credentials (including
	// backtick-wrapped values and Chinese/English value connectors), URIs, emails, drive/home
	// paths, double slashes, and parent traversals are refused whole.
	stageAcceptanceURI     = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*:/|(?:^|[^a-z0-9._-])~[a-z0-9._-]*/|//`)
	stageAcceptancePrivate = regexp.MustCompile(`(?i:(?:^|[^a-z0-9])(?:sk-[a-z0-9][a-z0-9_-]{3,}|gh[pousr]_[a-z0-9]{4,}|github_pat_[a-z0-9_]{4,}|glpat-[a-z0-9_-]{4,}|xox[baprs]-[a-z0-9-]{4,}|(?:sk|pk|rk)_(?:live|test)_[a-z0-9]{4,}|whsec_[a-z0-9]{4,}|hf_[a-z0-9]{8,}|npm_[a-z0-9]{8,}|pypi-[a-z0-9_-]{8,}|-----begin [a-z0-9 ]*private key-----))|(?:^|[^A-Za-z0-9])(?:(?:AKIA|ASIA)[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{16,}|eyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,})(?:$|[^A-Za-z0-9_-])`)
	// Every token around an "@" must be a commit reference: dir/branch@hash or dir/branch @ hash,
	// either side optionally in backticks. The "/" is required: name@hash alone has the shape of
	// an address or a login, whatever the part after "@" looks like.
	stageAcceptanceAt          = regexp.MustCompile("[\\w./+-]*`? ?@ ?`?[\\w.@-]*")
	stageAcceptanceCommitRef   = regexp.MustCompile("^\\w[\\w.+-]*/(?:[\\w./+-]*\\w)?`?(?:@| @ )`?[0-9a-fA-F]{7,40}\\.*$")
	stageAcceptanceSecretLabel = regexp.MustCompile(`(?i)(?:(?:(?:api[_ -]?|access[_ -]?|private[_ -]?|signing[_ -]?|auth[_ -]?)key|token|secret|pass(?:word|phrase|wd)|bearer|cookie|authorization|credential|jwt)(?:(?:[_-][a-z0-9_-]+)+|(?:key|id|val(?:ue)?|hash|str(?:ing)?|secret|token|pass(?:word)?))?|密钥|密码|口令|令牌|私钥|凭据|验证码)`)
	stageAcceptanceSecretValue = regexp.MustCompile("(?i)^(?:\\s*(?:[:=：＝]|等于|为|是)\\s*(?:`[^`]+`|[\"'“‘][^\"'”’]+[\"'”’]|[^\\s，。；、,.;!！?？`\"'”’]+)|\\s+(?:is|was)\\s+(?:`[^`]+`|[\"'“‘][^\"'”’]+[\"'”’])|\\s*(?:`[^`]+`|[\"'“‘][^\"'”’]+[\"'”’]))")
	stageAcceptanceEnglishVerb = regexp.MustCompile(`(?i)^\s+(?:is|was)(\s+)`)
	stageTokenStatus           = regexp.MustCompile(`(?i)^\s*[:：]\s*(?:expired|invalid|missing)(?:$|[\s，。；、,.;!！?？)）])`)
	stageEnglishStatusWord     = regexp.MustCompile(`(?i)^\s+(?:expired|invalid|missing)(?:$|[\s，。；、,.;!！?？)）])`)
	stageBareSafeSourcePath    = regexp.MustCompile(`^(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+\.(?:go|ts|tsx|js|jsx|py|rs|md|json|ya?ml|toml|sql|sh|css|html|txt)$`)
	stageBareVersion           = regexp.MustCompile(`^v\d+(?:\.\d+){1,2}$`)
	stageBareHyphenAdjective   = regexp.MustCompile(`^[a-z]{2,}-[a-z]{2,}$`)
)

// isChineseWhether distinguishes status questions like "令牌是否过期" from assignments
// starting with "是", while still refusing "是否为", "是否是", "是否等于", separators, quotes,
// or credential-shaped tokens after "是否".
func isChineseWhether(rest string) bool {
	trimmed := strings.TrimLeftFunc(rest, unicode.IsSpace)
	if !strings.HasPrefix(trimmed, "是否") {
		return false
	}
	after := strings.TrimLeftFunc(strings.TrimPrefix(trimmed, "是否"), unicode.IsSpace)
	for _, prefix := range []string{"等于", "为", "是", ":", "：", "=", "＝", "`", "\"", "'", "“", "‘"} {
		if strings.HasPrefix(after, prefix) {
			return false
		}
	}
	return !looksLikeBareCredentialValue(" " + after)
}

// looksLikeBareCredentialValue flags whitespace-separated ASCII tokens that contain
// credential traits (digits, credential symbols, or uppercase letters after index 0),
// while allowing ordinary English noun phrases, safe relative source paths, and semver versions.
func looksLikeBareCredentialValue(rest string) bool {
	if rest == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(rest)
	if !unicode.IsSpace(first) {
		return false
	}
	trimmed := strings.TrimLeftFunc(rest, unicode.IsSpace)
	end := 0
	for end < len(trimmed) {
		b := trimmed[end]
		if ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9') || b == '_' || b == '.' || b == '/' || b == '+' || b == '=' || b == '-' {
			end++
			continue
		}
		break
	}
	tok := strings.TrimRight(trimmed[:end], ".,;:!?")
	if len(tok) < 4 {
		return false
	}
	boundary := end == len(trimmed)
	if !boundary {
		next, _ := utf8.DecodeRuneInString(trimmed[end:])
		boundary = unicode.IsSpace(next) || strings.ContainsRune(".,;!?，。；、！？)）」』】”’》", next)
	}
	if boundary && (stageBareVersion.MatchString(tok) || stageBareHyphenAdjective.MatchString(tok) || (!strings.Contains(tok, "..") && stageBareSafeSourcePath.MatchString(tok))) {
		return false
	}
	for i := 0; i < len(tok); i++ {
		b := tok[i]
		if ('0' <= b && b <= '9') || b == '_' || b == '.' || b == '/' || b == '+' || b == '=' || b == '-' || (i > 0 && 'A' <= b && b <= 'Z') {
			return true
		}
	}
	return false
}

func isStageBacktickIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

func hasStageAddressOrMention(text string) bool {
	for _, at := range stageAcceptanceAt.FindAllStringIndex(text, -1) {
		token := text[at[0]:at[1]]
		next, _ := utf8.DecodeRuneInString(text[at[1]:])
		// "hash.<letter>" goes on into a non-ASCII domain name.
		if !stageAcceptanceCommitRef.MatchString(token) || strings.HasSuffix(token, ".") && unicode.IsLetter(next) {
			return true
		}
	}
	return false
}

// foldStageText maps full-width and small-form ASCII look-alikes to ASCII and drops characters that
// have no visible form, so a check sees the text a reader sees. It is for checking only; the conclusion itself is never rewritten.
func foldStageText(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector):
			return -1
		case r >= '！' && r <= '～':
			return r - '！' + '!'
		case r == '﹫':
			return '@'
		case r == '∕' || r == '⁄' || r == '⧸' || r == '╱':
			return '/'
		case r == '﹨':
			return '\\'
		}
		return r
	}, text)
}

// hasStageCredentialValue detects labeled credential values while keeping standalone
// nouns (including backtick-wrapped labels like `令牌` 和 `密钥`), Chinese "是否" status
// questions, and ordinary English noun phrases usable.
func hasStageCredentialValue(text string) bool {
	type span struct{ start, end int }
	var spans []span
	for i := 0; i < len(text); i++ {
		if text[i] != '`' {
			continue
		}
		j := strings.IndexByte(text[i+1:], '`')
		if j < 0 {
			break
		}
		spans = append(spans, span{start: i, end: i + 1 + j + 1})
		i = i + 1 + j
	}
	for _, m := range stageAcceptanceSecretLabel.FindAllStringIndex(text, -1) {
		label := text[m[0]:m[1]]
		rest := text[m[1]:]
		for _, sp := range spans {
			if (m[0] == sp.start+1 && m[1] == sp.end-1) || (m[1] == sp.end-1 && m[0] > sp.start+1 && isStageBacktickIdentifier(text[sp.start+1:sp.end-1])) {
				rest = text[sp.end:]
				break
			}
			if m[0] >= sp.start && m[1] <= sp.end {
				rest = text[m[1] : sp.end-1]
				break
			}
		}
		if isChineseWhether(rest) {
			continue
		}
		if strings.EqualFold(label, "token") && stageTokenStatus.MatchString(rest) {
			continue
		}
		if stageAcceptanceSecretValue.MatchString(rest) || looksLikeBareCredentialValue(rest) {
			return true
		}
		if verb := stageAcceptanceEnglishVerb.FindStringSubmatchIndex(rest); verb != nil {
			afterVerb := rest[verb[2]:]
			if !stageEnglishStatusWord.MatchString(afterVerb) && looksLikeBareCredentialValue(afterVerb) {
				return true
			}
		}
	}
	return false
}

func isStageRelIdent(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9') || b == '_' || b == '.' || b == '-'
}

// hasUnsafeStagePathOrURI rejects URIs, drive/home-relative prefixes, double slashes, parent
// directory traversal and absolute paths. A slash between two words is a separator, as in
// "A / B" or "甲/乙", and a slash after an ASCII identifier continues a relative path.
//
// Quotes, brackets, emphasis and other decoration do not change what a path is, so the text is
// judged as written and again with only its words and plain punctuation. An underscore may be
// emphasis, so neither reading takes it for part of a name.
func hasUnsafeStagePathOrURI(text string) bool {
	return unsafeStagePathOrURI(strings.ReplaceAll(text, "_", "")) || unsafeStagePathOrURI(plainStageText(text))
}

// plainStageText drops every character that is not a letter, digit, space, sentence punctuation or
// part of a path's own syntax. It is for checking only.
func plainStageText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsSpace(r) || strings.ContainsRune("/.-:~,;!?，。；：、！？…", r) {
			return r
		}
		return -1
	}, strings.ReplaceAll(text, "~~", ""))
}

func unsafeStagePathOrURI(text string) bool {
	if stageAcceptanceURI.MatchString(text) {
		return true
	}
	for i := 0; i < len(text); i++ {
		if text[i] != '/' {
			continue
		}
		start, end := i, i+1
		for start > 0 && (isStageRelIdent(text[start-1]) || text[start-1] == '/') {
			start--
		}
		for end < len(text) && (isStageRelIdent(text[end]) || text[end] == '/') {
			end++
		}
		if slices.Contains(strings.Split(text[start:end], "/"), "..") {
			return true
		}
		if start == i && startsStagePath(text[:i], text[i+1:]) {
			return true
		}
	}
	return false
}

var (
	// A word that introduces a location right before the slash. It decides the same way whatever
	// script the directory name is in.
	stagePathLead = regexp.MustCompile(`(?:[在于到至从]|[写存放移]入|放进|保存|存放|放置|落盘|位置|路径|目录|文件)$`)
	// Top-level directories of macOS, Linux and containers, a file extension, or a nested
	// lowercase path mark what follows the slash as a path.
	stagePathRoot = regexp.MustCompile(`^(?i:users|volumes|private|library|applications|system|home|root|tmp|var|etc|opt|usr|srv|mnt|media|data|dev|proc|sys|run|bin|sbin|lib|lib64|boot|cores|network|nix|app|workspace|workspaces)(?:/|$|[^\w.-])`)
	stagePathFile = regexp.MustCompile(`^[^\s，。；、,;()（）\x60]*\.[A-Za-z]\w{0,9}(?:$|[^\w])`)
	stagePathDeep = regexp.MustCompile(`^[a-z0-9_.-]+/[a-z0-9_.-]`)
)

// startsStagePath reports whether the slash between before and after starts an absolute path
// rather than separating two words, code spans or brackets. before never ends in an ASCII
// identifier.
func startsStagePath(before, after string) bool {
	next, _ := utf8.DecodeRuneInString(after)
	if after == "" || unicode.IsSpace(next) {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(before)
	closed := last == ')' || last == ']' || strings.ContainsRune("」』】”’》", last) || last == '`' && strings.Count(before, "`")%2 == 0
	if !unicode.IsLetter(last) && !unicode.IsDigit(last) && !closed {
		return true
	}
	if stagePathLead.MatchString(before) || stagePathRoot.MatchString(after) || stagePathFile.MatchString(after) {
		return true
	}
	// Later slashes of one run continue its list; only the first can start a path of its own.
	run := before[strings.LastIndexFunc(before, unicode.IsSpace)+1:]
	return !strings.Contains(run, "/") && stagePathDeep.MatchString(after)
}

func hasStageCredential(seen string) bool {
	return stageAcceptancePrivate.MatchString(seen) || hasStageCredentialValue(seen) || RedactDiagnosticSecrets(seen) != seen
}

// publicResultText turns one original workspace/report sentence into text safe to repeat in a
// chat channel. Anything that may be a path, link, mention, secret, code span or tool line is
// refused whole, so a qualifier is never stripped away to leave a misleading fragment.
func publicResultText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	seen := foldStageText(text)
	if followPrivate.MatchString(seen) || hasStageCredential(seen) || milestoneLocalPath.MatchString(seen) || stageInternal.MatchString(seen) || strings.ContainsAny(seen, "`/$@\\") {
		return ""
	}
	if utf8.RuneCountInString(text) > publicResultMaxRunes {
		return ""
	}
	return quietText(text)
}

// stageRefusal is why a stage conclusion cannot be repeated in a chat channel. It never carries
// the refused text.
type stageRefusal struct {
	key  MsgKey
	args []any
}

func (refusal *stageRefusal) text(lang *I18n) string {
	return lang.Tf(MsgStageConclusionRefused, lang.Tf(refusal.key, refusal.args...))
}

// acceptedStageResultText validates the conclusion of a stage report, or says why it cannot be
// repeated in a chat channel. Unlike workspaceFacts chatter lines, report headlines are never
// passed through stripCodePreservingNewlines, so inline backticks and relative branch/file paths
// cannot hide stripped qualifiers. An unsafe or overly long conclusion is refused whole.
func acceptedStageResultText(text string) (string, *stageRefusal) {
	text = strings.Join(strings.Fields(text), " ")
	seen := foldStageText(text)
	switch count := utf8.RuneCountInString(text); {
	case text == "":
		return "", &stageRefusal{key: MsgStageConclusionEmpty}
	case hasStageCredential(seen):
		return "", &stageRefusal{key: MsgStageConclusionCredential}
	case hasStageAddressOrMention(seen):
		return "", &stageRefusal{key: MsgStageConclusionAddress}
	case hasUnsafeStagePathOrURI(seen) || strings.Contains(seen, "\\"):
		return "", &stageRefusal{key: MsgStageConclusionPath}
	case strings.Contains(seen, "$"):
		return "", &stageRefusal{key: MsgStageConclusionVariable}
	case stageInternal.MatchString(seen):
		return "", &stageRefusal{key: MsgStageConclusionToolLine}
	case count > stageAcceptanceMaxRunes:
		return "", &stageRefusal{key: MsgStageConclusionTooLong, args: []any{count, stageAcceptanceMaxRunes}}
	}
	return quietText(text), nil
}

// stageConclusion is the one conclusion both delivery surfaces show: the reviewer's own wording
// when the pass carries one, else the report's.
func stageConclusion(report *pendingReport) (string, *stageRefusal) {
	text := report.Closure.Conclusion
	if strings.TrimSpace(text) == "" {
		text = reportResultSummary(report.Headline)
	}
	return acceptedStageResultText(text)
}

// postsStageConclusion: a stage pass of this report posts its conclusion. A whole-task review
// and a step supplement only record the pass.
func postsStageConclusion(report *pendingReport, decision *goalDecision) bool {
	return decision.Result == "stage" && !report.Whole && report.StageReport == ""
}

// awaitsStageConclusion: the pass is signed, but its conclusion cannot be posted. Passes signed
// before releases were checked can be in this state; the review stays open for the conclusion only.
func awaitsStageConclusion(report *pendingReport) bool {
	if report.Closure == nil || report.Closure.Reviewer == "" || report.delivered() || !postsStageConclusion(report, &report.Closure.goalDecision) {
		return false
	}
	_, refusal := stageConclusion(report)
	return refusal != nil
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
// from the remaining work. Matching whole sentences keeps qualifiers intact. result is empty
// only for an inbox record that never had a public conclusion.
func stageAcceptanceText(lang *I18n, result, remainingWork string) string {
	text := lang.T(MsgStageAccepted)
	if result != "" {
		text = resultSentence(result) + "\n" + text
	}
	seen := map[string]bool{}
	for _, sentence := range resultSentences(result) {
		seen[resultSentence(sentence)] = true
	}
	var remaining []string
	for _, sentence := range resultSentences(remainingWork) {
		if sentence = resultSentence(sentence); sentence != "" && !seen[sentence] {
			remaining = append(remaining, sentence)
		}
	}
	if len(remaining) > 0 {
		text += "\n" + lang.Tf(MsgStageRemaining, joinResultPieces(remaining))
	}
	return text
}
