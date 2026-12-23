package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceRoutingConfigParseAndResolve(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	raw := `
[workspace_routing]
direct_tool_keywords = ["deploy", "browser"]
small_task_tokens = 2500
start_tokens = 1000

[[workspace_routing.lanes]]
name = "fast-cloud"
provider = "cloud-prov"
model = "fast-model"
max_context_tokens = 262144
max_concurrency = 0

[[workspace_routing.lanes]]
name = "local-box"
provider = "local-prov"
model = "local-model"
max_context_tokens = 65536
max_concurrency = 1

[[projects]]
name = "alpha"
[projects.agent]
type = "codex"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "x"

[[projects]]
name = "beta"
[projects.agent]
type = "codex"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "x"
[projects.workspace_routing]
small_task_tokens = 5000
[[projects.workspace_routing.lanes]]
name = "beta-lane"
provider = "beta-prov"
model = "beta-model"

[[projects]]
name = "gamma"
[projects.agent]
type = "codex"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "x"
[projects.workspace_routing]
lanes = []
direct_tool_keywords = []
small_task_tokens = 0
start_tokens = 0
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.WorkspaceRouting.Lanes) != 2 {
		t.Fatalf("global lanes: %+v", cfg.WorkspaceRouting.Lanes)
	}
	alpha := cfg.Projects[0].ResolveWorkspaceRouting(cfg.WorkspaceRouting)
	if len(alpha.Lanes) != 2 || alpha.Lanes[0].Name != "fast-cloud" || alpha.Lanes[1].MaxConcurrency != 1 {
		t.Fatalf("alpha routing: %+v", alpha)
	}
	if alpha.SmallTaskTokens != 2500 || alpha.StartTokens != 1000 || len(alpha.DirectToolKeywords) != 2 {
		t.Fatalf("alpha thresholds: %+v", alpha)
	}

	beta := cfg.Projects[1].ResolveWorkspaceRouting(cfg.WorkspaceRouting)
	if len(beta.Lanes) != 1 || beta.Lanes[0].Name != "beta-lane" || beta.SmallTaskTokens != 5000 || beta.StartTokens != 1000 {
		t.Fatalf("beta routing: %+v", beta)
	}

	// Explicit empty lanes / keywords and 0 thresholds override global settings.
	gamma := cfg.Projects[2].ResolveWorkspaceRouting(cfg.WorkspaceRouting)
	if len(gamma.Lanes) != 0 || len(gamma.DirectToolKeywords) != 0 || gamma.SmallTaskTokens != 0 || gamma.StartTokens != 0 {
		t.Fatalf("gamma explicit zero/empty override failed: %+v", gamma)
	}

	empty := (ProjectConfig{}).ResolveWorkspaceRouting(WorkspaceRoutingConfig{})
	if len(empty.Lanes) != 0 {
		t.Fatalf("unconfigured routing must have no lanes: %+v", empty)
	}
}
