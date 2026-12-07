package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2443: ws-up --report writes the judge's per-item verdicts on 「我加的」 next to the handoff; the
// lead's acceptance prompt lists them, and says nothing when the file is absent.
func TestLeadAcceptPromptListsAddedJudge(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "handoff-auto-1207-001000.md")
	if err := os.WriteFile(notes, []byte("# x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := "[report] #2437 背景：x\n做了\n要你做的：没有\n给你的：无\n我加的：机器人名字叫「Claude二号」"
	if got := leadAcceptPrompt(dir, "<#1>", "橘", body, 2437, notes, "", "", "", 0, false, nil); strings.Contains(got, "判官对「我加的」") {
		t.Fatalf("no verdict file, prompt still mentions the judge:\n%s", got)
	}
	side := strings.TrimSuffix(notes, ".md") + ".added-judge.txt"
	if err := os.WriteFile(side, []byte("- 「机器人名字叫「Claude二号」」：不碍事（原话没定名字）\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := leadAcceptPrompt(dir, "<#1>", "橘", body, 2437, notes, "", "", "", 0, false, nil)
	if !strings.Contains(got, "判官对「我加的」逐条结论") || !strings.Contains(got, "不碍事（原话没定名字）") {
		t.Fatalf("verdicts missing from acceptance prompt:\n%s", got)
	}
	if strings.Contains(leadAcceptPrompt(dir, "<#1>", "橘", body, 2437, "https://github.com/x/pull/1", "", "", "", 0, false, nil), "判官") {
		t.Fatal("a link in the notes slot must not be read as a file")
	}
}
