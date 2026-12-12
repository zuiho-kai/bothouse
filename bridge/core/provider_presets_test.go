package core

import (
	"strings"
	"testing"
)

func TestProviderPresetURLsUseCurrentRepository(t *testing.T) {
	for _, url := range []string{defaultPresetsURL, fallbackPresetsURL} {
		if !strings.Contains(url, "github") || !strings.Contains(url, "zuiho-kai/bothouse") {
			t.Errorf("preset URL does not point at the current GitHub repository: %s", url)
		}
		if !strings.HasSuffix(url, "/bridge/provider-presets.json") {
			t.Errorf("preset URL does not point at the embedded preset file: %s", url)
		}
	}
}

func TestBuiltinProviderPresets(t *testing.T) {
	data, err := loadBuiltinProviderPresets()
	if err != nil {
		t.Fatalf("load builtin presets: %v", err)
	}
	if len(data.Providers) == 0 {
		t.Fatal("builtin presets are empty")
	}
	for _, p := range data.Providers {
		if p.Name == "" || len(p.Agents) == 0 {
			t.Fatalf("builtin preset is incomplete: %+v", p)
		}
	}
}
