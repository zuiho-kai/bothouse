package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRestartDrainMarkHonoursDeadline(t *testing.T) {
	dir := t.TempDir()
	if restartDrainActive(dir) {
		t.Fatal("no mark: not draining")
	}
	p := RestartDrainPath(dir)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)), 0o600)
	if !restartDrainActive(dir) {
		t.Fatal("valid mark: draining")
	}
	_ = os.WriteFile(p, []byte(strconv.FormatInt(time.Now().Add(-time.Second).Unix(), 10)), 0o600)
	if restartDrainActive(dir) {
		t.Fatal("expired mark must not hold messages")
	}
	ClearRestartDrain(dir)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("ClearRestartDrain left the mark")
	}
}

func TestTurnJournalHoldAppendsPerChatAndResumesVerbatim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	j, err := OpenTurnJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	base := TurnJournalEntry{Project: "p", SessionKey: "discord:1", InteractiveKey: "discord:1", Trigger: TurnTriggerUser}
	if err := j.Hold(base, []string{"first"}, []string{"m1"}); err != nil {
		t.Fatal(err)
	}
	if err := j.Hold(base, []string{"second"}, []string{"m2"}); err != nil {
		t.Fatal(err)
	}
	if j.Active("discord:1") != "" {
		t.Fatal("a held entry must not become the chat's running turn")
	}
	// The next process inherits it.
	j2, _ := OpenTurnJournal(path)
	in := j2.Inherited()
	if len(in) != 1 || !in[0].Held || len(in[0].HeldMessages) != 2 || len(in[0].QueuedMessageIDs) != 2 {
		t.Fatalf("want one held entry with both messages, got %+v", in)
	}
	now := time.Now()
	plans := planTurnResumes(in, turnResumeEnv{now: now, startTime: now,
		repliedBetween: func(TurnJournalEntry, time.Time, time.Time) bool { return true }})
	if len(plans) != 1 || plans[0].action != turnResumeDeliver {
		t.Fatalf("held entry must be delivered even if the chat got a reply meanwhile: %+v", plans)
	}
	got := buildHeldTurnPrompt(plans[0].entry)
	if got == "" || !strings.Contains(got, "1. first") || !strings.Contains(got, "2. second") {
		t.Fatalf("prompt: %q", got)
	}
	one := buildHeldTurnPrompt(TurnJournalEntry{Held: true, HeldMessages: []string{"only"}})
	if one != "only" {
		t.Fatalf("a single held message is sent unchanged, got %q", one)
	}
}

// #2505: a held teammate message keeps its own sender header, so the batch sent after the restart
// (one timer turn) still says who wrote each part.
func TestHeldMessageKeepsSender(t *testing.T) {
	e := &Engine{injectSender: true}
	got := heldWithSender(e, "【Claude二号】我搞反了", "1579153805545574473", "Claude二号", "discord", "discord:1566735536247537724", "")
	if !strings.HasPrefix(got, `[bothouse sender_id=1579153805545574473 sender_name="Claude二号"`) || !strings.HasSuffix(got, "\n【Claude二号】我搞反了") {
		t.Fatalf("held message lost its sender: %q", got)
	}
	if again := heldWithSender(e, got, "timer", "timer", "discord", "discord:1", ""); again != got {
		t.Fatalf("a message that already names its sender is kept as is: %q", again)
	}
}
