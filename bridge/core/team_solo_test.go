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

// A fresh install has one member: the team-mode rules (workspaces, ws-handoff, task board, vent) are
// not injected. With a second live member they are, as before.
func TestTeamModeRulesSkippedForSoloMember(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{name: "solo", team: &teamState{dir: dir, name: "solo", seen: map[string]*teamSession{}}}
	rules := teamModeRulesFor(DefaultDispatchMode)
	writeTeamStatus(t, dir, "solo", time.Now())

	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); got != "" {
		t.Fatalf("single member must get no team rules, got %q", got[:min(len(got), 80)])
	}

	writeTeamStatus(t, dir, "other", time.Now().Add(-time.Hour)) // a gone member does not count
	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); got != "" {
		t.Fatal("a stale peer file must not make a team")
	}

	writeTeamStatus(t, dir, "other", time.Now())
	if got := e.contextRules(rules, "", nil, nativePromptAgent{nil}); !strings.Contains(got, rules) {
		t.Fatal("two live members must keep the team rules")
	}
}

// addTeamPeer is e.SetTeam(t.TempDir(), name, inject) plus one live peer, so the engine is a team of two.
func addTeamPeer(t *testing.T, e *Engine, name string, inject bool) {
	t.Helper()
	dir := t.TempDir()
	e.SetTeam(dir, name, inject)
	writeTeamStatus(t, dir, "peer", time.Now())
}
