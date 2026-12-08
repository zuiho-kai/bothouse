package core

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// 2026-12-08: in real swaps timer turns took the 「用户最近说的」 slots and the stop point lost the old
// context's closing question.
func TestHandoffIndexSkipsTimerTurnsAndKeepsClosingQuestion(t *testing.T) {
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.Local)
	var tail []HistoryEntry
	for i := 1; i <= 6; i++ {
		tail = append(tail, HistoryEntry{Role: "user", Content: fmt.Sprintf("用户第%d句：%s", i, strings.Repeat("话", 150)), Timestamp: at})
		tail = append(tail, HistoryEntry{Role: "user", Content: "回看 #2451 交回" + timerSourceNote, Timestamp: at})
		tail = append(tail, HistoryEntry{Role: "assistant", Content: "好", Timestamp: at})
	}
	tail = append(tail, HistoryEntry{Role: "assistant", Timestamp: at,
		Content: "#2456 放行了，十七项单子在上面。\n中间细节" + strings.Repeat("细", 300) + "\n你说「做」我就交。"})
	h := &SessionHandoff{Path: "/old.jsonl", Tail: tail}
	got := formatHandoffIndex("old", "空闲", h, "", "", "abcd1234")

	if strings.Contains(got, timerSourceMark) || strings.Contains(got, "回看 #2451") {
		t.Fatalf("timer turn took a user slot:\n%s", got)
	}
	for i := 2; i <= 6; i++ {
		if !strings.Contains(got, fmt.Sprintf("用户第%d句", i)) {
			t.Fatalf("user line %d missing (want the last %d):\n%s", i, handoffIndexUserTurns, got)
		}
	}
	if strings.Contains(got, "用户第1句") {
		t.Fatalf("more than %d user lines:\n%s", handoffIndexUserTurns, got)
	}
	if !strings.Contains(got, strings.Repeat("话", 150)) {
		t.Fatalf("user line clipped below 150 runes:\n%s", got)
	}
	for _, want := range []string{"#2456 放行了", "你说「做」我就交。", "/old.jsonl", "grep", "不要重新查一遍或再问用户"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, strings.Repeat("细", 250)) {
		t.Fatalf("stop point carries the middle of the reply:\n%s", got)
	}
}

func TestStopPointOneLineReply(t *testing.T) {
	if got := stopPoint("\n  只有一行  \n"); got != "只有一行" {
		t.Fatalf("stopPoint = %q", got)
	}
	if got := stopPoint(" \n"); got != "" {
		t.Fatalf("stopPoint of blank = %q", got)
	}
}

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
