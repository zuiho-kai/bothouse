package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// A test bridge's own role carries CC_PROJECT/CC_SESSION_KEY with its temp CC_DATA_DIR; a project named like a live
// one (the wizard default "claude-code") must not make `bothouse about` refuse (#2353). The same variables without a
// test data dir are still refused.
func TestTestEnvLeak_OwnTestBridgeRoleVarsPass(t *testing.T) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" || underTempDir(u.HomeDir) {
		t.Skip("needs a real account home")
	}
	live := filepath.Join(u.HomeDir, ".bothouse", "config.toml")
	b, err := os.ReadFile(live)
	if err != nil || !strings.Contains(string(b), `name = "claude-code"`) {
		t.Skip("live config without a claude-code project")
	}
	iso := t.TempDir()
	t.Setenv("HOME", filepath.Join(iso, "home"))
	t.Setenv("CC_PROJECT", "claude-code")
	t.Setenv("CC_SESSION_KEY", "cloud_web:dsh:1")
	cfg := filepath.Join(iso, "home", ".bothouse", "config.toml")

	t.Setenv("CC_DATA_DIR", filepath.Join(iso, "home", ".bothouse"))
	if why := testEnvLeak(cfg, []string{"about"}); why != "" {
		t.Fatalf("test bridge's own role refused: %s", why)
	}
	t.Setenv("CC_DATA_DIR", "")
	if why := testEnvLeak(cfg, []string{"about"}); !strings.Contains(why, "CC_PROJECT=claude-code") {
		t.Fatalf("leaked live channel variables not refused, got %q", why)
	}
	t.Setenv("CC_SESSION_KEY", "")
	t.Setenv("CC_SESSION", "")
	t.Setenv("CC_TEAM_RUNTIME", `{"version":1,"project":"worker","session_key":"cloud_web:dsh:1"}`)
	if why := testEnvLeak(cfg, []string{"about"}); !strings.Contains(why, "CC_PROJECT=claude-code") {
		t.Fatalf("leaked live channel via CC_TEAM_RUNTIME not refused, got %q", why)
	}
}
