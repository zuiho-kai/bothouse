package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The stored full handoff (fetched with ctx) keeps more of the dialogue than the old 1500-rune tail.
func TestFullHandoffDialogueBudget(t *testing.T) {
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)
	var tail []HistoryEntry
	for i := 0; i < 40; i++ {
		tail = append(tail, HistoryEntry{Role: "assistant", Content: fmt.Sprintf("第%d条%s", i, strings.Repeat("答", 100)), Timestamp: at})
	}
	h := &SessionHandoff{CompactSummary: strings.Repeat("摘", 5000), Tail: tail}
	full := formatHandoff("old", "x", h, "")
	if !strings.Contains(full, strings.Repeat("摘", handoffSummaryRunes-10)) {
		t.Fatal("summary cut below handoffSummaryRunes")
	}
	i := strings.Index(full, "## 之后的对话")
	if i < 0 {
		t.Fatalf("no dialogue:\n%s", full)
	}
	n := len([]rune(full[i:]))
	if n <= 1500 || n > handoffDialogueRunes+200 {
		t.Fatalf("dialogue %d runes, want (1500, %d]", n, handoffDialogueRunes+200)
	}
}
