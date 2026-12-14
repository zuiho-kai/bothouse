package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A misspelled request field ("langauge") used to be dropped silently: the apply ran with the
// default and printed ok: true, so the caller never learned its setting was ignored.
func TestSetupApplyRejectsUnknownField(t *testing.T) {
	srv := fakeDiscordAPI(t, 1<<18, "900")
	dir := t.TempDir()
	cfg := filepath.Join(dir, "sub", "config.toml")
	req := filepath.Join(t.TempDir(), "req.json")
	_ = os.WriteFile(req, []byte(`{"langauge":"zh","discord":{"guild_id":"900"},"roles":[{"token":"`+testBotToken+`","agent_type":"claudecode"}]}`), 0o600)
	cmd := helper(t, "setup", []string{"CONEST_DISCORD_API_BASE=" + srv.URL, "HOME=" + dir, "ANTHROPIC_API_KEY=test-key"}, "apply", "--json", req, "--config", cfg, "--dry-run")
	out, err := cmd.Output()
	if err == nil {
		t.Fatalf("unknown field accepted (exit 0):\n%s", out)
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if jerr := json.Unmarshal(out, &res); jerr != nil {
		t.Fatalf("output is not JSON: %v\n%s", jerr, out)
	}
	if res.OK || !strings.Contains(res.Error, "langauge") {
		t.Fatalf("want ok=false naming the field, got %+v", res)
	}
}
