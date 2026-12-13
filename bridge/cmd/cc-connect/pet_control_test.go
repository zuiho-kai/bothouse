package main

import (
	"encoding/json"
	"testing"
)

// 一个角色一只桌宠 (#549): the page's size control names a role, the pet host names an instance;
// the mapping is the relay's deterministic layout, so the page never learns instance ids.
func TestPetForRoleMatchesLayout(t *testing.T) {
	bound := map[string]string{"bridge:deep": "", "bridge:cj": "pack"}
	if got := petForRole(bound, "bridge:cj"); got != "main" { // first by key sort keeps main
		t.Fatalf("cj = %q, want main", got)
	}
	if got := petForRole(bound, "bridge:deep"); got != petInstanceID("bridge:deep") {
		t.Fatalf("deep = %q, want %q", got, petInstanceID("bridge:deep"))
	}
	if got := petForRole(bound, "bridge:nobody"); got != "" {
		t.Fatalf("unbound = %q, want empty", got)
	}
	one := map[string]string{"bridge:deep": ""}
	if got := petForRole(one, "bridge:deep"); got != "main" {
		t.Fatalf("single bound role = %q, want main", got)
	}
}

// The size of one role's pet comes from the pet host's merged config, whichever entry holds it.
func TestPetConfigSize(t *testing.T) {
	var merged petMergedConfig
	raw := `{"main":{"pets":[{"id":"main","size":462}]},"bh-bridge-deep":{"pets":[{"id":"bh-bridge-deep","size":260}]}}`
	if err := json.Unmarshal([]byte(raw), &merged); err != nil {
		t.Fatal(err)
	}
	if got := petConfigSize(merged, "main"); got != 462 {
		t.Fatalf("main size = %d, want 462", got)
	}
	if got := petConfigSize(merged, "bh-bridge-deep"); got != 260 {
		t.Fatalf("kind size = %d, want 260", got)
	}
	if got := petConfigSize(merged, "ghost"); got != 0 {
		t.Fatalf("unknown pet = %d, want 0", got)
	}
}
