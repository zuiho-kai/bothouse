package antigravityhook

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInboxHookFlow(t *testing.T) {
	b, err := NewInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(ev string) map[string]any {
		var out bytes.Buffer
		if err := RunInboxHook(ev, strings.NewReader(`{"conversationId":"x"}`), &out, b.Dir); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(out.Bytes(), &m); err != nil {
			t.Fatalf("%s: %q", ev, out.String())
		}
		return m
	}
	if m := run("PreInvocation"); len(m) != 0 {
		t.Fatalf("empty inbox injected %v", m)
	}
	if err := b.Put("第一句"); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("第二句"); err != nil {
		t.Fatal(err)
	}
	steps := run("PreInvocation")["injectSteps"].([]any)
	if len(steps) != 2 || steps[0].(map[string]any)["userMessage"] != "第一句" {
		t.Fatalf("steps %v", steps)
	}
	// A message arriving at the end of the turn keeps it going.
	_ = b.Put("收尾前")
	m := run("Stop")
	if m["decision"] != "continue" || !strings.Contains(m["reason"].(string), "收尾前") {
		t.Fatalf("stop %v", m)
	}
	// #2259: the turn has usually answered already; the reason must say the earlier text goes out
	// in the same message and give a way to end without writing the answer again.
	for _, want := range []string{"拼成同一条消息", "不要再写一遍", "NO_REPLY"} {
		if !strings.Contains(m["reason"].(string), want) {
			t.Fatalf("stop reason lacks %q: %v", want, m["reason"])
		}
	}
	// When the turn's earlier output was itself NO_REPLY (nothing user-visible written),
	// the Stop reason must warn that returning NO_REPLY again will send nothing.
	if !strings.Contains(m["reason"].(string), "前面只回了 NO_REPLY") {
		t.Fatalf("stop reason must clarify NO_REPLY only works when a real reply was written earlier: %v", m["reason"])
	}
	// A scheduled or teammate message may need no answer: only one that does must be answered.
	if !strings.Contains(m["reason"].(string), "新消息需要答复的，必须在这里写出答复") {
		t.Fatalf("stop reason must not demand an answer to every message: %v", m["reason"])
	}
	// Empty at Stop: the turn ends and later messages are refused (queued by core).
	if m := run("Stop"); m["decision"] != "allow" {
		t.Fatalf("stop %v", m)
	}
	if err := b.Put("太晚"); !errors.Is(err, ErrTurnEnding) {
		t.Fatalf("put after end: %v", err)
	}
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("下一轮"); err != nil {
		t.Fatal(err)
	}
	if b.Pending() != 1 {
		t.Fatal("pending")
	}
}

func TestInboxCloseAndDrainReturnsUndeliveredIDs(t *testing.T) {
	b, err := NewInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PutWithID("mt-1", "first"); err != nil {
		t.Fatal(err)
	}
	// Simulate PreInvocation consuming mt-1 before subsequent messages arrive.
	var out bytes.Buffer
	if err := RunInboxHook("PreInvocation", strings.NewReader(`{}`), &out, b.Dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "first") {
		t.Fatalf("expected PreInvocation to consume first message, got %q", out.String())
	}

	if err := b.PutWithID("mt-2", "second"); err != nil {
		t.Fatal(err)
	}
	if err := b.Put("untracked"); err != nil {
		t.Fatal(err)
	}
	if err := b.PutWithID("mt-3", "third"); err != nil {
		t.Fatal(err)
	}

	ids, count, err := b.CloseAndDrain()
	if err != nil {
		t.Fatalf("CloseAndDrain: %v", err)
	}
	if count != 3 {
		t.Fatalf("count = %d, want 3", count)
	}
	if len(ids) != 2 || ids[0] != "mt-2" || ids[1] != "mt-3" {
		t.Fatalf("ids = %v, want [mt-2 mt-3]", ids)
	}
	// Post-close Put must fail and a second CloseAndDrain must be a no-op.
	if err := b.PutWithID("mt-4", "after close"); err == nil {
		t.Fatal("expected PutWithID after CloseAndDrain to fail")
	}
	ids2, count2, err := b.CloseAndDrain()
	if err != nil || count2 != 0 || len(ids2) != 0 {
		t.Fatalf("second CloseAndDrain = (%v, %d, %v), want empty/nil", ids2, count2, err)
	}
}

func TestInboxWithGlobMetacharactersInDir(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "project[dev]")
	b, err := NewInbox(parent)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PutWithID("mt-1", "first"); err != nil {
		t.Fatal(err)
	}
	if got := b.Pending(); got != 1 {
		t.Fatalf("Pending() = %d, want 1", got)
	}

	var out bytes.Buffer
	if err := RunInboxHook("PreInvocation", strings.NewReader(`{}`), &out, b.Dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "first") {
		t.Fatalf("expected PreInvocation to consume first message, got %q", out.String())
	}

	if err := b.PutWithID("mt-2", "second"); err != nil {
		t.Fatal(err)
	}
	if err := b.PutWithID("mt-3", "third"); err != nil {
		t.Fatal(err)
	}
	if got := b.Pending(); got != 2 {
		t.Fatalf("Pending() = %d, want 2", got)
	}

	ids, count, err := b.CloseAndDrain()
	if err != nil {
		t.Fatalf("CloseAndDrain: %v", err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
	if len(ids) != 2 || ids[0] != "mt-2" || ids[1] != "mt-3" {
		t.Fatalf("ids = %v, want [mt-2 mt-3]", ids)
	}
}

func TestInboxCloseAndDrainPreservesDirOnReadError(t *testing.T) {
	b, err := NewInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PutWithID("mt-keep", "unread"); err != nil {
		t.Fatal(err)
	}

	readErr := errors.New("injected read dir error")
	origReadDir := readInboxDir
	readInboxDir = func(string) ([]os.DirEntry, error) {
		return nil, readErr
	}
	t.Cleanup(func() { readInboxDir = origReadDir })

	ids, count, err := b.CloseAndDrain()
	if !errors.Is(err, readErr) {
		t.Fatalf("CloseAndDrain err = %v, want %v", err, readErr)
	}
	if count != 0 || len(ids) != 0 {
		t.Fatalf("CloseAndDrain = (%v, %d), want empty/0 on read error", ids, count)
	}

	readInboxDir = origReadDir
	if _, statErr := os.Stat(b.Dir); statErr != nil {
		t.Fatalf("expected inbox dir to remain on read error, stat err: %v", statErr)
	}
	if got := b.Pending(); got != 1 {
		t.Fatalf("Pending() after failed drain = %d, want 1", got)
	}

	ids2, count2, err := b.CloseAndDrain()
	if err != nil {
		t.Fatalf("retry CloseAndDrain: %v", err)
	}
	if count2 != 1 || len(ids2) != 1 || ids2[0] != "mt-keep" {
		t.Fatalf("retry CloseAndDrain = (%v, %d), want [mt-keep], 1", ids2, count2)
	}
}

func TestInboxHookNoDir(t *testing.T) {
	var out bytes.Buffer
	_ = RunInboxHook("Stop", strings.NewReader("{}"), &out, "")
	if strings.TrimSpace(out.String()) != `{"decision":"allow"}` {
		t.Fatal(out.String())
	}
}

func TestLockDirExclusive(t *testing.T) {
	dir := t.TempDir()
	unlock1, err := lockDir(dir)
	if err != nil {
		t.Fatalf("first lockDir: %v", err)
	}
	acquired := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		unlock2, err := lockDir(dir)
		if err != nil {
			errCh <- err
			return
		}
		close(acquired)
		unlock2()
		errCh <- nil
	}()
	select {
	case <-acquired:
		t.Fatal("second lockDir acquired while first lock was held")
	case err := <-errCh:
		t.Fatalf("second lockDir returned early: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	unlock1()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("second lockDir after unlock: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second lockDir did not acquire after first unlock")
	}
}
