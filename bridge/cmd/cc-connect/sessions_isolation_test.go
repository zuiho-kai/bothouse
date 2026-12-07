package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVisibleSessionsEnforcesChannelIsolationEvenForLead(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BOTHOUSE_DATA_DIR", dir)
	t.Setenv("CC_DATA_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[channel_isolation]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.json"), []byte(`{"lead":"sub-a"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{"channels":{"discord:9001":{"deny_bots":["sub-a"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ws := `{"handoffs":{"discord:9901":[{"chat":"discord:9001","at":"` + now.Add(-15*time.Minute).Format(time.RFC3339) + `","board":101}]}}`
	if err := os.WriteFile(filepath.Join(dir, "team_workspaces.json"), []byte(ws), 0o644); err != nil {
		t.Fatal(err)
	}
	recs := []sessionRecord{
		{Project: "leadb_111", Platform: "discord", GroupUser: "9001", ChatName: "isolated", LastActive: now},
		{Project: "sub-a_222", Platform: "discord", GroupUser: "9001", ChatName: "isolated", LastActive: now},
		{Project: "leadb_111", Platform: "discord", GroupUser: "9901", ChatName: "ws9", LastActive: now},
		{Project: "leadb_111", Platform: "discord", GroupUser: "8001", ChatName: "public", LastActive: now},
	}
	t.Setenv("CC_PROJECT", "sub-a")
	got := visibleSessions(dir, recs)
	if len(got) != 1 || got[0].GroupUser != "8001" {
		t.Fatalf("expected sub-a to see only 8001, got %+v", got)
	}
}
