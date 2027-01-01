package main

import "testing"

func TestSessionKeyFromFallsBackToDSHAlias(t *testing.T) {
	env := map[string]string{"CC_SESSION": " discord:1 "}
	if got := sessionKeyFrom(func(k string) string { return env[k] }); got != "discord:1" {
		t.Fatalf("alias: got %q", got)
	}
	env["CC_SESSION_KEY"] = "discord:2"
	if got := sessionKeyFrom(func(k string) string { return env[k] }); got != "discord:2" {
		t.Fatalf("primary wins: got %q", got)
	}
}

// DSH turns scrub CC_SESSION_KEY and, in some shells, CC_SESSION too; the runtime blob still says
// which channel this turn belongs to, so workspace check no longer needs an explicit --session-key.
func TestSessionKeyFromFallsBackToTeamRuntime(t *testing.T) {
	env := map[string]string{"CC_TEAM_RUNTIME": ` {"version":1,"project":"worker","session_key":" discord:100 ","channel":"discord:100"} `}
	if got := sessionKeyFrom(func(k string) string { return env[k] }); got != "discord:100" {
		t.Fatalf("runtime fallback: got %q", got)
	}
	env["CC_SESSION"] = "discord:3"
	if got := sessionKeyFrom(func(k string) string { return env[k] }); got != "discord:3" {
		t.Fatalf("alias still wins over runtime: got %q", got)
	}
	env["CC_SESSION_KEY"] = "discord:4"
	if got := sessionKeyFrom(func(k string) string { return env[k] }); got != "discord:4" {
		t.Fatalf("primary still wins: got %q", got)
	}
}

func TestSessionKeyFromIgnoresUnusableTeamRuntime(t *testing.T) {
	for _, raw := range []string{"", "  ", "not json", `{"project":"worker"}`, `{"session_key":"  "}`} {
		if got := sessionKeyFrom(func(k string) string {
			if k == "CC_TEAM_RUNTIME" {
				return raw
			}
			return ""
		}); got != "" {
			t.Fatalf("raw %q: got %q, want empty", raw, got)
		}
	}
}
