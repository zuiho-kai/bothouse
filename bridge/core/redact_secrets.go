package core

import "regexp"

// Secret shapes that must not ride into a handoff (minutes, full handoff, the user's last words, the stop
// point, the rolling memory) because those texts are stored on disk and fed to the next context. Matching is by
// shape; a value shorter than the minimum length is left alone so ordinary prose is not touched.
var (
	secretTokenRes = []*regexp.Regexp{
		// Discord bot token: base64(user id) . timestamp . hmac
		regexp.MustCompile(`\b[MNO][A-Za-z0-9_-]{22,27}\.[A-Za-z0-9_-]{6,7}\.[A-Za-z0-9_-]{27,}`),
		// sk-... API keys (OpenAI, Anthropic sk-ant-..., relay keys)
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
		// GitHub tokens
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	}
	secretBearerRe = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{16,}`)
	// KEY=long value, TOKEN=long value, also inside a URL query
	secretAssignRe = regexp.MustCompile(`(?i)\b([A-Za-z_][A-Za-z0-9_]*(?:key|token|secret|passwd|password)[A-Za-z0-9_]*=)(["']?)[^\s"'` + "`" + `]{12,}`)
)

const redactedMark = "[REDACTED]"

// redactSecrets masks credentials in free text bound for a handoff.
func redactSecrets(s string) string {
	if s == "" {
		return s
	}
	for _, re := range secretTokenRes {
		s = re.ReplaceAllString(s, redactedMark)
	}
	s = secretBearerRe.ReplaceAllString(s, "${1}"+redactedMark)
	s = secretAssignRe.ReplaceAllString(s, "${1}${2}"+redactedMark)
	return s
}
