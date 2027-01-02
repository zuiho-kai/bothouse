package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleWikiZonesDoc = `---
name: runtime-notes
description: Runtime notes
---

# Runtime Notes

## Rules
<!-- bothouse:human-start -->
- Keep production gateway untouched. (session:sess-alpha)
- Always run isolated tests before deploy.
<!-- bothouse:human-end -->

<!-- bothouse:ai-start -->
- Build cache hit rate reached 94% (session:sess-alpha)
  - Verified on nightly worker
- Timeout threshold set to 30s (session:sess-beta)
<!-- bothouse:ai-end -->
`

func TestWikiZonesParseAndGuard(t *testing.T) {
	zones, err := ParseWikiZones(sampleWikiZonesDoc)
	if err != nil {
		t.Fatalf("ParseWikiZones failed: %v", err)
	}
	var humanCount, aiCount int
	for _, z := range zones {
		if z.Kind == WikiZoneHuman {
			humanCount++
		}
		if z.Kind == WikiZoneAI {
			aiCount++
		}
	}
	if humanCount != 1 || aiCount != 1 {
		t.Fatalf("expected 1 human and 1 ai zone, got human=%d ai=%d", humanCount, aiCount)
	}

	// Updating AI zone is allowed.
	okUpdate := strings.Replace(sampleWikiZonesDoc, "<!-- bothouse:ai-end -->", "- AI appended note\n<!-- bothouse:ai-end -->", 1)
	if err := AssertHumanZonesPreserved(sampleWikiZonesDoc, okUpdate); err != nil {
		t.Fatalf("expected AI zone edit to pass, got: %v", err)
	}

	// Editing inside human zone is rejected.
	badUpdate := strings.Replace(sampleWikiZonesDoc, "Keep production gateway untouched.", "Restart gateway freely.", 1)
	if err := AssertHumanZonesPreserved(sampleWikiZonesDoc, badUpdate); !errors.Is(err, ErrHumanZoneProtected) {
		t.Fatalf("expected ErrHumanZoneProtected, got: %v", err)
	}
}

func TestWikiMemoryForgetDryRunAndConfirm(t *testing.T) {
	root := t.TempDir()
	pagePath := filepath.Join(root, "ops", "runtime-notes.md")
	if err := os.MkdirAll(filepath.Dir(pagePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pagePath, []byte(sampleWikiZonesDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run must preview matches & protected skips without mutating disk.
	preview, err := ForgetSessionMemory(root, "sess-alpha", true)
	if err != nil {
		t.Fatalf("dry-run forget failed: %v", err)
	}
	if preview.Applied {
		t.Fatalf("expected Applied=false for dry-run")
	}
	if len(preview.MatchedEntries) != 1 {
		t.Fatalf("expected 1 matched AI entry, got %d: %+v", len(preview.MatchedEntries), preview.MatchedEntries)
	}
	if len(preview.ProtectedSkips) != 1 {
		t.Fatalf("expected 1 protected human-zone skip, got %d", len(preview.ProtectedSkips))
	}
	raw, _ := os.ReadFile(pagePath)
	if string(raw) != sampleWikiZonesDoc {
		t.Fatalf("dry-run mutated file on disk")
	}

	// Confirmed apply removes only AI-zone session entry + child line, preserves human zone & other sessions.
	applied, err := ForgetSessionMemory(root, "sess-alpha", false)
	if err != nil {
		t.Fatalf("confirmed forget failed: %v", err)
	}
	if !applied.Applied || applied.RemovedLines < 2 {
		t.Fatalf("expected applied removal of entry+child, got %+v", applied)
	}
	afterRaw, _ := os.ReadFile(pagePath)
	after := string(afterRaw)
	if strings.Contains(after, "Build cache hit rate") || strings.Contains(after, "Verified on nightly worker") {
		t.Fatalf("expected sess-alpha AI block removed, got:\n%s", after)
	}
	if !strings.Contains(after, "Keep production gateway untouched.") {
		t.Fatalf("human zone entry was unexpectedly removed")
	}
	if !strings.Contains(after, "Timeout threshold set to 30s") {
		t.Fatalf("unrelated session entry was unexpectedly removed")
	}
}

func TestWikiPendingQueueConflictAndApproval(t *testing.T) {
	root := t.TempDir()
	pagePath := filepath.Join(root, "ops", "runtime-notes.md")
	if err := os.MkdirAll(filepath.Dir(pagePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pagePath, []byte(sampleWikiZonesDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Enqueueing a human-zone violation must fail immediately.
	tampered := strings.Replace(sampleWikiZonesDoc, "Keep production gateway untouched.", "Tampered.", 1)
	if _, err := EnqueueWikiPending(root, WikiPendingEnqueueInput{
		Page:            "ops/runtime-notes.md",
		Source:          "bg-worker",
		Summary:         "bad edit",
		ProposedContent: tampered,
	}); !errors.Is(err, ErrHumanZoneProtected) {
		t.Fatalf("expected ErrHumanZoneProtected on enqueue, got: %v", err)
	}

	// Enqueue valid AI-zone update; disk must remain unchanged until approval.
	validProposal := strings.Replace(sampleWikiZonesDoc, "<!-- bothouse:ai-end -->", "- Queued summary\n<!-- bothouse:ai-end -->", 1)
	p, err := EnqueueWikiPending(root, WikiPendingEnqueueInput{
		Page:            "ops/runtime-notes.md",
		Source:          "bg-worker",
		Summary:         "add queued summary",
		ProposedContent: validProposal,
	})
	if err != nil {
		t.Fatalf("enqueue valid proposal failed: %v", err)
	}
	if p.Status != WikiPendingStatusPending {
		t.Fatalf("expected status pending, got %s", p.Status)
	}
	raw, _ := os.ReadFile(pagePath)
	if strings.Contains(string(raw), "Queued summary") {
		t.Fatalf("enqueue should not write directly to target wiki page")
	}

	// Concurrent edit on disk causes Approve to reject with ErrWikiPendingConflict.
	concurrent := strings.Replace(sampleWikiZonesDoc, "<!-- bothouse:human-end -->", "- Manual human addition\n<!-- bothouse:human-end -->", 1)
	if err := os.WriteFile(pagePath, []byte(concurrent), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApproveWikiPending(root, p.ID, "try approve"); !errors.Is(err, ErrWikiPendingConflict) {
		t.Fatalf("expected ErrWikiPendingConflict on stale base hash, got: %v", err)
	}

	// Reject stale item.
	rej, err := RejectWikiPending(root, p.ID, "stale")
	if err != nil || rej.Status != WikiPendingStatusRejected {
		t.Fatalf("reject failed: %v %+v", err, rej)
	}

	// Enqueue fresh proposal against current disk state and approve.
	freshContent := strings.Replace(concurrent, "<!-- bothouse:ai-end -->", "- Approved queued summary\n<!-- bothouse:ai-end -->", 1)
	p2, err := EnqueueWikiPending(root, WikiPendingEnqueueInput{
		Page:            "ops/runtime-notes.md",
		Source:          "bg-worker",
		Summary:         "fresh queued summary",
		ProposedContent: freshContent,
	})
	if err != nil {
		t.Fatalf("enqueue fresh proposal failed: %v", err)
	}
	app, err := ApproveWikiPending(root, p2.ID, "looks good")
	if err != nil || app.Status != WikiPendingStatusApproved {
		t.Fatalf("approve fresh proposal failed: %v %+v", err, app)
	}
	afterRaw, _ := os.ReadFile(pagePath)
	after := string(afterRaw)
	if !strings.Contains(after, "Approved queued summary") || !strings.Contains(after, "Manual human addition") {
		t.Fatalf("approved write missing expected content:\n%s", after)
	}
}
