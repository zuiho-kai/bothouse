package claudecode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const apiRequestLine = `{"type":"api-request","sessionId":"s","params":{"model":"claude-opus-5-5","output_config":{"effort":"medium"}}}`

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return path
}

func TestTranscriptReasoningEffort_NewestRequestWins(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"user","message":{"role":"user","content":"hi"}}`,
		`{"type":"api-request","params":{"output_config":{"effort":"low"}}}`,
		`{"type":"assistant","message":{"role":"assistant"}}`,
		`{"type":"api-request","params":{"output_config":{"effort":"medium"}}}`,
	)
	if got := transcriptReasoningEffort(path); got != "medium" {
		t.Fatalf("effort = %q, want medium", got)
	}
}

func TestTranscriptReasoningEffort_IgnoresNonRequestLines(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"api-request","params":{"output_config":{"effort":"high"}}}`,
		`{"type":"other","params":{"output_config":{"effort":"low"}}}`,
		`{"type":"assistant","message":{"role":"assistant"}}`,
	)
	if got := transcriptReasoningEffort(path); got != "high" {
		t.Fatalf("effort = %q, want high", got)
	}
}

func TestTranscriptReasoningEffort_EmptyWhenRequestHasNoEffort(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"api-request","params":{"output_config":{}}}`,
	)
	if got := transcriptReasoningEffort(path); got != "" {
		t.Fatalf("effort = %q, want empty", got)
	}
}

func TestTranscriptReasoningEffort_MissingFile(t *testing.T) {
	if got := transcriptReasoningEffort(filepath.Join(t.TempDir(), "missing.jsonl")); got != "" {
		t.Fatalf("effort = %q, want empty", got)
	}
}

// A single huge line after the request forces the backwards reader to carry a
// partial line into the previous chunk before it can see the request.
func TestTranscriptReasoningEffort_AcrossChunks(t *testing.T) {
	path := writeTranscript(t,
		`{"type":"api-request","params":{"output_config":{"effort":"medium"}}}`,
		`{"type":"assistant","message":"`+strings.Repeat("x", transcriptChunkSize+128)+`"}`,
	)
	if got := transcriptReasoningEffort(path); got != "medium" {
		t.Fatalf("effort = %q, want medium", got)
	}
}

func TestClaudeSessionEffectiveReasoningEffort(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	workDir := filepath.Join(home, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectKey(workDir))
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "sid.jsonl"), []byte(apiRequestLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cs := &claudeSession{workDir: workDir}
	cs.sessionID.Store("sid")
	if got := cs.GetEffectiveReasoningEffort(); got != "medium" {
		t.Fatalf("session effective effort = %q, want medium", got)
	}
}
