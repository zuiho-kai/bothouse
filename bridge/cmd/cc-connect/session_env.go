package main

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
)

// envSessionKey returns the calling turn's session key. The bridge sets CC_SESSION_KEY and, for DSH,
// the alias CC_SESSION: DSH scrubs every variable whose name contains KEY/TOKEN/SECRET/PASSWORD from
// its shell, so inside a DSH role only CC_SESSION survives (agent/dsh dshSessionEnv).
func envSessionKey() string { return sessionKeyFrom(os.Getenv) }

// sessionKeyFrom resolves the turn's channel. CC_SESSION_KEY and its DSH alias CC_SESSION win;
// when both are missing (a sandboxed shell that scrubs every name containing KEY, and an agent that
// never got the alias), the bridge's own CC_TEAM_RUNTIME blob still carries session_key — reading it
// keeps `bothouse workspace check` working without an explicit --session-key.
func sessionKeyFrom(getenv func(string) string) string {
	if key := strings.TrimSpace(getenv("CC_SESSION_KEY")); key != "" {
		return key
	}
	if key := strings.TrimSpace(getenv("CC_SESSION")); key != "" {
		return key
	}
	return sessionKeyFromTeamRuntime(getenv("CC_TEAM_RUNTIME"))
}

func sessionKeyFromTeamRuntime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var scope struct {
		SessionKey string `json:"session_key"`
	}
	if err := json.Unmarshal([]byte(raw), &scope); err != nil {
		slog.Warn("session env: failed to parse CC_TEAM_RUNTIME", "error", err)
		return ""
	}
	return strings.TrimSpace(scope.SessionKey)
}
