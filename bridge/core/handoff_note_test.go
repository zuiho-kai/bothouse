package core

import (
	"strings"
	"testing"
	"time"
)

// handoffNoteEngine: 1M window, 300k limit, so the warning line is 255k.
func handoffNoteEngine(t *testing.T, tokens map[string]int) (*Engine, *handoffStubAgent) {
	t.Helper()
	a := &handoffStubAgent{handoffs: map[string]*SessionHandoff{}}
	for id, n := range tokens {
		a.handoffs[id] = &SessionHandoff{LastActivity: time.Now().Add(-time.Minute), ContextTokens: n}
	}
	e := NewEngine("proj", a, []Platform{&stubPlatformEngine{n: "x"}}, "", LangChinese)
	t.Cleanup(func() { _ = e.Stop() })
	e.dataDir = t.TempDir()
	e.SetColdCacheFresh(true, time.Hour, 80000, 300000)
	for id := range tokens {
		e.ctxWindows.Store(id, 1000000)
	}
	return e, a
}

func noteTurn(e *Engine, s *Session) string {
	out := e.withTurnBlocksRef(s, "x:chan", "hi", "u", "", "hi", false, nil)
	s.SettleHandoff(true)
	return out
}

func TestHandoffNotePromptOnceAtWarningLine(t *testing.T) {
	e, a := handoffNoteEngine(t, map[string]int{"ctx": 200000})
	s := &Session{AgentSessionID: "ctx"}

	// under 85% of the limit: no prompt
	if n := e.freshOnContextSize(a, s, ""); n != "" {
		t.Fatalf("notice %q", n)
	}
	if out := noteTurn(e, s); strings.Contains(out, "handoff note") {
		t.Fatalf("prompted under the warning line:\n%s", out)
	}
	// at the warning line, still under the limit: asked once
	a.handoffs["ctx"].ContextTokens = 260000
	if n := e.freshOnContextSize(a, s, ""); n != "" || s.GetAgentSessionID() != "ctx" {
		t.Fatalf("replaced under the limit: %q", n)
	}
	out := noteTurn(e, s)
	if !strings.Contains(out, "handoff note --done") || !strings.Contains(out, "600") {
		t.Fatalf("no prompt at the warning line:\n%s", out)
	}
	for i := 0; i < 2; i++ {
		e.freshOnContextSize(a, s, "")
		if out := noteTurn(e, s); strings.Contains(out, "handoff note") {
			t.Fatalf("prompted again on turn %d:\n%s", i+2, out)
		}
	}
}

func TestHandoffNoteCarriedVerbatim(t *testing.T) {
	e, a := handoffNoteEngine(t, map[string]int{"ctx": 260000})
	note := HandoffNote{
		Done:    "修好 gate 的重复注入，测试 TestGateOnce 过了",
		Next:    "开 PR，base develop",
		Branch:  "~/work/bh-x 分支 fix-gate",
		Commits: "abc1234",
		Gotchas: "别用 go test ./...，要 -tags no_web",
	}
	if _, err := WriteHandoffNote(e.dataDir, e.name, "ctx", note); err != nil {
		t.Fatal(err)
	}
	s := &Session{AgentSessionID: "ctx"}
	a.handoffs["ctx"].ContextTokens = 310000
	if n := e.freshOnContextSize(a, s, ""); n == "" {
		t.Fatal("not replaced over the limit")
	}
	b := e.handoffBlock(s, "")
	for _, want := range []string{"旧会话自己写的交接留言", note.Done, note.Next, note.Branch, note.Commits, note.Gotchas} {
		if !strings.Contains(b, want) {
			t.Fatalf("missing %q in:\n%s", want, b)
		}
	}
}

func TestHandoffNoteNoneNoBlock(t *testing.T) {
	e, a := handoffNoteEngine(t, map[string]int{"ctx": 310000})
	s := &Session{AgentSessionID: "ctx"}
	if n := e.freshOnContextSize(a, s, ""); n == "" {
		t.Fatal("not replaced over the limit")
	}
	if b := e.handoffBlock(s, ""); b == "" || strings.Contains(b, "交接留言") {
		t.Fatalf("note section without a note:\n%s", b)
	}
}

func TestHandoffNoteOnlyForNextSwap(t *testing.T) {
	e, a := handoffNoteEngine(t, map[string]int{"one": 310000, "two": 310000})
	if _, err := WriteHandoffNote(e.dataDir, e.name, "one", HandoffNote{Next: "旧留言"}); err != nil {
		t.Fatal(err)
	}
	s := &Session{AgentSessionID: "one"}
	e.freshOnContextSize(a, s, "")
	if b := e.handoffBlock(s, ""); !strings.Contains(b, "旧留言") {
		t.Fatalf("first swap lost the note:\n%s", b)
	}
	// the fresh context ("two") wrote none: its swap must not reuse the old one
	s.SetAgentSessionID("two", a.Name())
	e.freshOnContextSize(a, s, "")
	if b := e.handoffBlock(s, ""); b == "" || strings.Contains(b, "旧留言") {
		t.Fatalf("old note reused:\n%s", b)
	}
}

func TestWriteHandoffNoteCapsFields(t *testing.T) {
	dir := t.TempDir()
	cut, err := WriteHandoffNote(dir, "p", "id", HandoffNote{Done: strings.Repeat("字", 700), Next: "短"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cut) != 1 || cut[0] != "done" {
		t.Fatalf("cut = %v", cut)
	}
	n := readHandoffNote(dir, "p", "id")
	if n == nil || len([]rune(n.Done)) != HandoffNoteFieldRunes || n.Next != "短" {
		t.Fatalf("note = %+v", n)
	}
	if _, err := WriteHandoffNote(dir, "p", "id", HandoffNote{}); err == nil {
		t.Fatal("empty note accepted")
	}
}
