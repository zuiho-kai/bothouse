package core

import (
	"path/filepath"
	"testing"
)

func TestSyncGateTeam_PreservesMetadataAndSkipsUnchanged(t *testing.T) {
	wizardGateTestEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, gateTeamFile)
	initial := map[string]any{
		"workspace": "chan-1",
		"lead": map[string]any{
			"name":    "Alpha",
			"aliases": []string{"alpha"},
			"wt":      "/tmp/wt-alpha",
		},
		"subs": map[string]any{
			"dsh-ext1": map[string]any{
				"name":      "External",
				"aliases":   []string{"ext1"},
				"id":        "ext1",
				"workspace": filepath.Join(dir, "roles", "ext1"),
				"kind":      "dsh",
			},
		},
	}
	if err := writeJSONFile(path, initial, 0o644); err != nil {
		t.Fatal(err)
	}

	snap := WizardSnapshot{
		Projects: []WizardExistingProject{
			{
				Name:        "alpha",
				DisplayName: "Alpha",
				WorkDir:     "/tmp/alpha",
				GateURL:     "http://127.0.0.1:9930/decide",
			},
			{
				Name:        "beta",
				DisplayName: "Beta",
				WorkDir:     "/tmp/beta",
				GateURL:     "http://127.0.0.1:9930/decide?bot=beta",
			},
		},
	}

	changed, err := SyncGateTeam(dir, snap, "alpha")
	if err != nil || !changed {
		t.Fatalf("first SyncGateTeam = (%v, %v), want (true, nil)", changed, err)
	}

	var got map[string]any
	if !readJSONFile(path, &got) {
		t.Fatal("gate-team.json unreadable after SyncGateTeam")
	}
	if got["workspace"] != "chan-1" {
		t.Fatalf("top-level workspace = %v, want chan-1", got["workspace"])
	}
	lead, _ := got["lead"].(map[string]any)
	if lead["wt"] != "/tmp/wt-alpha" || lead["workspace"] != "/tmp/alpha" {
		t.Fatalf("lead = %+v", lead)
	}
	if _, hasKind := lead["kind"]; hasKind {
		t.Fatalf("lead unexpectedly inherited kind: %+v", lead)
	}
	subs, _ := got["subs"].(map[string]any)
	if !isDSHEntry(subs["dsh-ext1"]) {
		t.Fatalf("DSH entry missing from subs: %+v", subs)
	}

	changed, err = SyncGateTeam(dir, snap, "alpha")
	if err != nil || changed {
		t.Fatalf("second SyncGateTeam = (%v, %v), want (false, nil)", changed, err)
	}
}

func TestAdoptPendingMessages_ApproveAllPolicy(t *testing.T) {
	recycled := &interactiveState{
		approveAll:      true,
		pendingMessages: []queuedMessage{{content: "from-recycled"}},
	}
	target := &interactiveState{}
	adoptPendingMessages(recycled, target, false)
	if target.approveAll {
		t.Fatal("preserveApproveAll=false should not copy approveAll")
	}
	if len(target.pendingMessages) != 1 || len(recycled.pendingMessages) != 0 {
		t.Fatalf("unexpected pendingMessages after recycle: target=%d src=%d", len(target.pendingMessages), len(recycled.pendingMessages))
	}

	placeholder := &interactiveState{
		approveAll:      true,
		pendingMessages: []queuedMessage{{content: "from-placeholder"}},
	}
	adoptPendingMessages(placeholder, target, true)
	if !target.approveAll {
		t.Fatal("preserveApproveAll=true should copy approveAll")
	}
	if len(target.pendingMessages) != 2 || len(placeholder.pendingMessages) != 0 {
		t.Fatalf("unexpected pendingMessages after placeholder: target=%d src=%d", len(target.pendingMessages), len(placeholder.pendingMessages))
	}
}

func TestWatchOwnsNilPlatformMatchesRegisteredPlatform(t *testing.T) {
	e, _, raw := exitFixture(t, nil)
	p := &watchOwnerPlatform{&historyTestPlatform{exitTestPlatform: raw}}
	e.platforms = []Platform{p}
	if !e.watchOwns(nil, "<@123456789>") {
		t.Fatal("watchOwns(nil, matching mention) = false, want true")
	}
	if e.watchOwns(nil, "<@999999999>") {
		t.Fatal("watchOwns(nil, non-matching mention) = true, want false")
	}
}

func TestSyncGateTeam_PreservesMetadataAcrossLeadRenameAndPromotion(t *testing.T) {
	wizardGateTestEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, gateTeamFile)
	prev := map[string]any{
		"lead": map[string]any{
			"name":      "OldLead",
			"aliases":   []string{"alpha"},
			"wt":        "/fixture/branch-alpha",
			"specialty": "review",
		},
		"subs": map[string]any{
			"beta": map[string]any{
				"name":      "OldSub",
				"aliases":   []string{"beta"},
				"wt":        "/fixture/branch-beta",
				"specialty": "frontend",
			},
		},
	}
	if err := writeJSONFile(path, prev, 0o644); err != nil {
		t.Fatal(err)
	}

	// Rename lead without an id: preserved fields must survive via alias matching.
	snap := WizardSnapshot{
		Projects: []WizardExistingProject{
			{Name: "alpha", DisplayName: "NewLead", GateURL: "http://127.0.0.1:9930/decide", WorkDir: "/fixture/work-alpha"},
			{Name: "beta", DisplayName: "OldSub", GateURL: "http://127.0.0.1:9930/decide?bot=beta", WorkDir: "/fixture/work-beta"},
		},
	}
	changed, err := SyncGateTeam(dir, snap, "alpha")
	if err != nil || !changed {
		t.Fatalf("rename SyncGateTeam = (%v, %v), want (true, nil)", changed, err)
	}
	var got map[string]any
	if !readJSONFile(path, &got) {
		t.Fatal("missing gate-team.json after rename")
	}
	lead, _ := got["lead"].(map[string]any)
	if lead["name"] != "NewLead" || lead["wt"] != "/fixture/branch-alpha" || lead["specialty"] != "review" {
		t.Fatalf("renamed lead lost preserved metadata: %+v", lead)
	}

	// Promote beta to lead with a new display name and demote alpha to sub.
	promoSnap := WizardSnapshot{
		Projects: []WizardExistingProject{
			{Name: "alpha", DisplayName: "NewLead", GateURL: "http://127.0.0.1:9930/decide?bot=alpha", WorkDir: "/fixture/work-alpha"},
			{Name: "beta", DisplayName: "PromotedLead", GateURL: "http://127.0.0.1:9930/decide", WorkDir: "/fixture/work-beta"},
		},
	}
	changed, err = SyncGateTeam(dir, promoSnap, "beta")
	if err != nil || !changed {
		t.Fatalf("promotion SyncGateTeam = (%v, %v), want (true, nil)", changed, err)
	}
	got = nil
	if !readJSONFile(path, &got) {
		t.Fatal("missing gate-team.json after promotion")
	}
	lead, _ = got["lead"].(map[string]any)
	if lead["name"] != "PromotedLead" || lead["wt"] != "/fixture/branch-beta" || lead["specialty"] != "frontend" {
		t.Fatalf("promoted lead lost preserved metadata: %+v", lead)
	}
	subs, _ := got["subs"].(map[string]any)
	alphaSub, _ := subs["alpha"].(map[string]any)
	if alphaSub["wt"] != "/fixture/branch-alpha" || alphaSub["specialty"] != "review" {
		t.Fatalf("demoted sub lost preserved metadata: %+v", alphaSub)
	}
}
