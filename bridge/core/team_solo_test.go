package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTeamStatus(t *testing.T, dir, project string, updated time.Time) {
	t.Helper()
	b, err := json.Marshal(teamFile{Project: project, Name: project, Updated: updated})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, project+teamStatusFileExt), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A fresh install has one configured member: the team-mode rules (workspaces, ws-handoff, task
// board, vent) are not injected. Two configured members keep them even when the peer has no live
// status file; an unknown count keeps them as before.
func TestTeamModeRulesSkippedForSoloMember(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{name: "solo", team: &teamState{dir: dir, name: "solo", seen: map[string]*teamSession{}}}
	rules := teamModeRulesFor(DefaultDispatchMode)

	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); !strings.Contains(got, rules) {
		t.Fatal("unknown member count must keep the team rules")
	}
	SetTeamMembers(e, 1)
	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); strings.Contains(got, rules) {
		t.Fatalf("single member must get no team rules, got %q", got[:min(len(got), 80)])
	}
	SetTeamMembers(e, 2)
	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); !strings.Contains(got, rules) {
		t.Fatal("two configured members must keep the team rules, live status file or not")
	}
}

// addTeamPeer is e.SetTeam(t.TempDir(), name, inject) plus one live peer and a configured count of two.
func addTeamPeer(t *testing.T, e *Engine, name string, inject bool) {
	t.Helper()
	dir := t.TempDir()
	e.SetTeam(dir, name, inject)
	writeTeamStatus(t, dir, "peer", time.Now())
	SetTeamMembers(e, 2)
}
