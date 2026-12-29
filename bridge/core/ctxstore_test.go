package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHandoffIndexKeepsDialogueAndStoresFull(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 11, 4, 11, 0, 0, 0, time.Local)
	h := &SessionHandoff{Path: "/x.jsonl", CompactSummary: strings.Repeat("摘要", 500), Tail: []HistoryEntry{
		{Role: "user", Content: "先把注入改成目录", Timestamp: at},
		{Role: "assistant", Content: "好，我改了推送服务。\n细节很长" + strings.Repeat("长", 800), Timestamp: at},
	}}
	tasks := "#1008 注入目录化 · 总目标：首轮降到一千字 · 停点：进行中"
	full := formatHandoff("old", "x", h, tasks)
	cid := StashCtx(dir, full)
	got := formatHandoffIndex("old", "x", h, handoffIndexParts{Dialogue: handoffDialogue(h.Tail, time.Time{}, handoffDialogueTokens), Tasks: tasks}, cid)
	for _, want := range []string{"先把注入改成目录", "好，我改了推送服务。", "#1008 注入目录化 · 停点：进行中", "[#" + cid + "]", handoffEnd} {
		if !strings.Contains(got, want) {
			t.Fatalf("index missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, strings.Repeat("长", 800)) {
		t.Fatalf("reply cut in the index:\n%s", got)
	}
	if strings.Contains(got, "摘要摘要") || strings.Contains(got, "总目标：首轮") {
		t.Fatalf("index carries what the full handoff holds:\n%s", got)
	}
	if !strings.HasPrefix(got, handoffHead) {
		t.Fatal("index must start with handoffHead so stripStaleBlocks drops it later")
	}
	body, err := ReadCtx(dir, "[#"+cid+"]")
	if err != nil || body != full {
		t.Fatalf("ReadCtx = %v, full stored: %v", err, body == full)
	}
	if _, err := ReadCtx(dir, "zz"); err == nil {
		t.Fatal("bad id must fail")
	}
}

func TestStashCtxWithScopesAndMultiScopeAccess(t *testing.T) {
	dir := t.TempDir()
	installTestIsolationLookup(t, func(string) (bool, bool) { return true, true })
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{
		"channels": {
			"discord:9001": {"deny_bots": ["sub-a"]},
			"discord:9002": {"deny_bots": ["sub-b"]}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Single restricted scope.
	idA := StashCtxWithScopes(dir, "secret A body", []string{"discord:9001"})
	if idA == "" {
		t.Fatal("StashCtxWithScopes failed for single scope")
	}
	if _, err := ReadCtxForCaller(dir, idA, "sub-a"); err == nil {
		t.Fatal("expected sub-a to be denied for scope A")
	}
	if got, err := ReadCtxForCaller(dir, idA, "sub-b"); err != nil || got != "secret A body" {
		t.Fatalf("expected sub-b to read scope A, got %q err=%v", got, err)
	}

	// Re-stashing identical body with a second restricted scope merges scopes monotonically.
	idAB := StashCtxWithScopes(dir, "secret A body", []string{"discord:9002"})
	if idAB != idA {
		t.Fatalf("expected same content-addressed id %q, got %q", idA, idAB)
	}
	// Public re-stash must not clear previously recorded scopes.
	if idPub := StashCtxWithScopes(dir, "secret A body", nil); idPub != idA {
		t.Fatalf("expected same id %q on public re-stash, got %q", idA, idPub)
	}
	chats, wildcard := ReadCtxScopes(dir, idA)
	if wildcard || !slices.Equal(chats, []string{"discord:9001", "discord:9002"}) {
		t.Fatalf("expected merged scopes [discord:9001 discord:9002], got chats=%v wildcard=%v", chats, wildcard)
	}
	if _, err := ReadCtxForCaller(dir, idA, "sub-a"); err == nil {
		t.Fatal("expected sub-a to remain denied after scope merge")
	}
	if _, err := ReadCtxForCaller(dir, idA, "sub-b"); err == nil {
		t.Fatal("expected sub-b to be denied after scope merge")
	}
	if got, err := ReadCtxForCaller(dir, idA, "lead-b"); err != nil || got != "secret A body" {
		t.Fatalf("expected lead-b to read merged multi-scope ctx, got %q err=%v", got, err)
	}

	// Fail closed: if writing .scope fails, do not publish an unprotected .md body.
	failBody := "fail closed isolated body"
	failID := ctxID(failBody)
	if err := os.MkdirAll(filepath.Join(CtxStoreDir(dir), failID+".scope"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := StashCtxWithScopes(dir, failBody, []string{"discord:9001"}); got != "" {
		t.Fatalf("expected fail-closed empty id when scope sidecar cannot be written, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(CtxStoreDir(dir), failID+".md")); !os.IsNotExist(err) {
		t.Fatalf("expected body file not to be written when scope write fails, stat err=%v", err)
	}
}
