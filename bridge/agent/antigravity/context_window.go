package antigravity

import "strings"

var _ interface{ ReportedContextWindow() int } = (*antigravitySession)(nil)

// agy reports no context window on its stream-json output, in its log or in
// the conversation database (checked on agy 1.5.x, 2026-12-08). The window is
// therefore taken from the model family. Source for the 1M figures: Google's
// model page https://aistudio.google.com/docs/models (fetched 2026-12-08):
// gemini-4-carbon, gemini-4-neon and gemini-4-hydrogen list "1M tokens".
// Anything not listed (gemini-4-argon: no figure, deprecated; the orchestrator
// rows; the Claude rows agy also offers) stays unknown, so the bridge keeps its
// conservative default for it.
var geminiFamilyWindows = map[string]int{
	"gemini-4-carbon":   1_000_000,
	"gemini-4-neon":     1_000_000,
	"gemini-4-hydrogen": 1_000_000,
}

// contextWindowForModel maps an agy model id such as gemini-4-hydrogen-medium
// to its window, 0 when unknown.
func contextWindowForModel(model string) int {
	model = strings.ToLower(strings.TrimSpace(model))
	for family, window := range geminiFamilyWindows {
		if model == family || strings.HasPrefix(model, family+"-") {
			return window
		}
	}
	return 0
}

// ReportedContextWindow implements core.ContextWindowReporter. The --model in
// the configured cmd wins over the session's model, as it does on the command line.
func (as *antigravitySession) ReportedContextWindow() int {
	model := as.model
	if m := modelFromArgs(as.extraArgs); m != "" {
		model = m
	}
	return contextWindowForModel(model)
}
