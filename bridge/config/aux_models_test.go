package config

import (
	"testing"

	"github.com/BurntSushi/toml"
)

func TestAuxModelsResolve(t *testing.T) {
	t.Setenv("TEST_AUX_KEY", "sk-from-env")
	t.Setenv("TEST_DIGEST_KEY", "sk-digest-env")

	raw := `
[aux_models]
base_url = "https://api.example.com/v1"
model = "default-fast"
api_key_env = "TEST_AUX_KEY"

[aux_models.digest]
model = "digest-model"
api_key_env = "TEST_DIGEST_KEY"

[aux_models.judge]
base_url = "https://judge.example.com/v1"
model = "judge-model"
api_key = "sk-inline"

[aux_models.tasks.custom]
model = "custom-model"
`
	var cfg Config
	if _, err := toml.Decode(raw, &cfg); err != nil {
		t.Fatalf("decode toml: %v", err)
	}

	b, m, k := cfg.AuxModels.Resolve("digest")
	if b != "https://api.example.com/v1" || m != "digest-model" || k != "sk-digest-env" {
		t.Fatalf("digest resolved = (%q, %q, %q)", b, m, k)
	}

	b, m, k = cfg.AuxModels.Resolve("judge")
	if b != "https://judge.example.com/v1" || m != "judge-model" || k != "sk-inline" {
		t.Fatalf("judge resolved = (%q, %q, %q)", b, m, k)
	}

	b, m, k = cfg.AuxModels.Resolve("custom")
	if b != "https://api.example.com/v1" || m != "custom-model" || k != "sk-from-env" {
		t.Fatalf("custom resolved = (%q, %q, %q)", b, m, k)
	}

	var empty Config
	if b, m, k := empty.AuxModels.Resolve("digest"); b != "" || m != "" || k != "" {
		t.Fatalf("empty config should resolve neutral empty endpoint, got (%q, %q, %q)", b, m, k)
	}
}
