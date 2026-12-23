package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// The settings page sets who verifies each review tier; the values round-trip through config.toml.
func TestGlobalSettingsReviewRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("language = \"zh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := ConfigPath
	ConfigPath = path
	t.Cleanup(func() { ConfigPath = old })
	simple, complex := " deep ", "gge"
	if err := SaveGlobalSettings(GlobalSettingsUpdate{ReviewSimpleRole: &simple, ReviewComplexRole: &complex}); err != nil {
		t.Fatal(err)
	}
	g := GetGlobalSettings()
	if g["review_simple_role"] != "deep" || g["review_complex_role"] != "gge" {
		t.Fatalf("settings = %v", g)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[team_review]") {
		t.Fatalf("config.toml lacks [team_review]:\n%s", b)
	}
	empty := ""
	if err := SaveGlobalSettings(GlobalSettingsUpdate{ReviewSimpleRole: &empty}); err != nil {
		t.Fatal(err)
	}
	if g := GetGlobalSettings(); g["review_simple_role"] != "" || g["review_complex_role"] != "gge" {
		t.Fatalf("clearing one tier: %v", g)
	}
}

// Each tier can pick a model (user 2026-11-04 13:20「DSH 设置简单/复杂档可直接选模型」).
func TestGlobalSettingsReviewModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("language = \"zh\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := ConfigPath
	ConfigPath = path
	t.Cleanup(func() { ConfigPath = old })
	role, simple, complex := "deep", " deepseek-v4-flash ", "gpt-6.1-sol"
	if err := SaveGlobalSettings(GlobalSettingsUpdate{ReviewSimpleRole: &role, ReviewSimpleModel: &simple, ReviewComplexModel: &complex}); err != nil {
		t.Fatal(err)
	}
	g := GetGlobalSettings()
	if g["review_simple_model"] != "deepseek-v4-flash" || g["review_complex_model"] != "gpt-6.1-sol" || g["review_simple_role"] != "deep" {
		t.Fatalf("settings = %v", g)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "simple_model") {
		t.Fatalf("config.toml lacks simple_model:\n%s", b)
	}
}

func TestTeamReviewAcceptModelsTOML(t *testing.T) {
	var unset Config
	if _, err := toml.Decode("", &unset); err != nil {
		t.Fatalf("decode unset: %v", err)
	}
	if len(unset.TeamReview.AcceptModels) != 0 {
		t.Fatalf("unset accept_models = %v, want empty", unset.TeamReview.AcceptModels)
	}

	var configured Config
	if _, err := toml.Decode("[team_review]\naccept_models = [\"model-a\", \"model-b\"]\n", &configured); err != nil {
		t.Fatalf("decode configured: %v", err)
	}
	want := []string{"model-a", "model-b"}
	if !slices.Equal(configured.TeamReview.AcceptModels, want) {
		t.Fatalf("configured accept_models = %v, want %v", configured.TeamReview.AcceptModels, want)
	}
}
