package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestConfigureDSHAPI(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	dsh := filepath.Join(home, ".dsh")
	t.Setenv("DSH_HOME", dsh)
	t.Setenv("DEEPSEEK_API_KEY", "")
	if got := dshLogin(home); got == "logged_in" {
		t.Fatalf("fresh home already logged in")
	}
	patch := filepath.Join(dsh, "profiles", "acp", "cordis.patch.yml")

	// relay: address and key; dshLogin and the model copy a role makes both see it
	res, err := ConfigureDSHAPI(DSHAPIRequest{Mode: "relay", APIKey: "sk-fake-relay", BaseURL: " https://relay.example.com/anthropic/ "})
	if err != nil || res.Login != "logged_in" || res.BaseURL != "https://relay.example.com/anthropic" {
		t.Fatalf("relay: %+v %v", res, err)
	}
	b, _ := os.ReadFile(patch)
	if !strings.Contains(string(b), "baseURL: https://relay.example.com/anthropic") || !strings.Contains(string(b), "apiKeyEnv: DEEPSEEK_API_KEY") || strings.Contains(string(b), "sk-fake") {
		t.Fatalf("patch: %s", b)
	}
	if refs, _ := dshCredentials(dsh); refs["DEEPSEEK_API_KEY"] != "sk-fake-relay" {
		t.Fatalf("key not stored")
	}
	if p, env, err := dshOwnModelPatch(""); err != nil || env != "DEEPSEEK_API_KEY" || !strings.Contains(p, "relay.example.com") {
		t.Fatalf("own model: %q %q %v", p, env, err)
	}

	// official afterwards: the relay address is gone, the new key replaces the old
	if res, err = ConfigureDSHAPI(DSHAPIRequest{Mode: "official", APIKey: "sk-fake-official"}); err != nil || res.Login != "logged_in" {
		t.Fatalf("official: %+v %v", res, err)
	}
	b, _ = os.ReadFile(patch)
	if strings.Contains(string(b), "baseURL") {
		t.Fatalf("baseURL kept: %s", b)
	}
	if refs, _ := dshCredentials(dsh); refs["DEEPSEEK_API_KEY"] != "sk-fake-official" {
		t.Fatalf("key not replaced")
	}

	for _, bad := range []DSHAPIRequest{
		{Mode: "official"}, {Mode: "relay", APIKey: "k"}, {Mode: "relay", APIKey: "k", BaseURL: "ftp://x"},
		{Mode: "relay", APIKey: "k", BaseURL: "https://u:p@x.com"}, {Mode: "other", APIKey: "k"}, {Mode: "official", APIKey: "a\nb"},
	} {
		if _, err := ConfigureDSHAPI(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
