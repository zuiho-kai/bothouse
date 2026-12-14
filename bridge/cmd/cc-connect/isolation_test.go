package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestIsolationCLIWorkflow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("BOTHOUSE_DATA_DIR", dir)
	t.Setenv("CC_DATA_DIR", dir)

	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("language = \"zh\"\ndata_dir = \""+filepath.ToSlash(dir)+"\"\n\n[[projects]]\nname = \"lead-a\"\n\n[projects.agent]\ntype = \"claudecode\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if err := runIsolationTo(&out, &errBuf, []string{"status", "--config", cfgPath, "--json"}); err != nil {
		t.Fatalf("status: %v", err)
	}
	var st isolationCLIState
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("parse status json: %v (%s)", err, out.String())
	}
	if st.Enabled || len(st.Rules) != 0 {
		t.Fatalf("expected default off and empty rules, got %+v", st)
	}

	out.Reset()
	errBuf.Reset()
	if err := runIsolationTo(&out, &errBuf, []string{"set", "discord:9001", "--deny", "role-b,role-c", "--config", cfgPath}); err != nil {
		t.Fatalf("set: %v", err)
	}
	if !strings.Contains(errBuf.String(), "currently off") {
		t.Fatalf("expected hint when enabled is off, got %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if err := runIsolationTo(&out, &errBuf, []string{"enable", "--config", cfgPath}); err != nil {
		t.Fatalf("enable: %v", err)
	}

	out.Reset()
	if err := runIsolationTo(&out, &errBuf, []string{"status", "--config", cfgPath, "--json"}); err != nil {
		t.Fatalf("status after enable: %v", err)
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || len(st.Rules) != 1 || st.Rules[0].Channel != "discord:9001" {
		t.Fatalf("unexpected status after enable: %+v", st)
	}

	out.Reset()
	if err := runIsolationTo(&out, &errBuf, []string{"remove", "discord:9001", "--config", cfgPath, "--json"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := runIsolationTo(&out, &errBuf, []string{"disable", "--config", cfgPath}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	out.Reset()
	if err := runIsolationTo(&out, &errBuf, []string{"status", "--config", cfgPath, "--json"}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Enabled || len(st.Rules) != 0 {
		t.Fatalf("expected disabled and empty after remove+disable, got %+v", st)
	}
}

func TestChannelIsolationConfigLookupViaConfigPackage(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	t.Setenv("CC_CONFIG_PATH", "")
	if err := os.WriteFile(filepath.Join(dir, "channel_isolation.json"), []byte(`{"channels":{"discord:9001":{"deny_bots":["sub-a"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Missing config.toml stays off.
	if core.IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected isolation off when config.toml is missing")
	}

	// Malformed config.toml fails closed and logs parse warning.
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	defer slog.SetDefault(prevLogger)
	if err := os.WriteFile(cfgPath, []byte("[channel_isolation\nbroken ="), 0o600); err != nil {
		t.Fatal(err)
	}
	if !core.IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected malformed config.toml to fail closed")
	}
	if !strings.Contains(logBuf.String(), "failed to parse") {
		t.Fatalf("expected parse warning in slog output, got %q", logBuf.String())
	}

	// Omitted [channel_isolation] defaults to off.
	if err := os.WriteFile(cfgPath, []byte("language = \"zh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if core.IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected omitted [channel_isolation] to stay off")
	}

	// Explicit enabled = true activates isolation.
	if err := os.WriteFile(cfgPath, []byte("[channel_isolation]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !core.IsChatDeniedForBot(dir, "sub-a", "discord:9001", nil) {
		t.Fatal("expected enabled = true to activate isolation")
	}

	// CLI status reports enabled without requiring [[projects]] entries.
	var out, errBuf bytes.Buffer
	if err := runIsolationTo(&out, &errBuf, []string{"status", "--config", cfgPath, "--data-dir", dir, "--json"}); err != nil {
		t.Fatalf("status without projects: %v", err)
	}
	var st isolationCLIState
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled {
		t.Fatalf("expected status enabled=true without [[projects]], got %+v", st)
	}
}
