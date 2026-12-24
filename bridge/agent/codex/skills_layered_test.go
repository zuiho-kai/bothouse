package codex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func layeredTestWorkspace(t *testing.T) (workDir, codexHome string) {
	t.Helper()
	base := t.TempDir()
	setTestHome(t, filepath.Join(base, "home"))
	t.Setenv("CODEX_HOME", "")
	workDir = filepath.Join(base, "repo")
	codexHome = filepath.Join(base, "codex-home")
	for _, dir := range []string{workDir, codexHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	skillDir := filepath.Join(workDir, ".codex", "skills", "example")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir example skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\ndescription: Example skill.\n---\n"), 0o644); err != nil {
		t.Fatalf("write example skill: %v", err)
	}
	return workDir, codexHome
}

func writeLayeredCustomIndex(t *testing.T, workDir string) (configPath, indexPath string) {
	t.Helper()
	indexDir := filepath.Join(workDir, "skill-index")
	categoryPath := filepath.Join(indexDir, "categories", "engineering.md")
	if err := os.MkdirAll(filepath.Dir(categoryPath), 0o755); err != nil {
		t.Fatalf("mkdir category dir: %v", err)
	}
	if err := os.WriteFile(categoryPath, []byte("# Engineering\n\nRead the original skill files listed here.\n"), 0o644); err != nil {
		t.Fatalf("write category: %v", err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "skills.json"), []byte("[]\n"), 0o644); err != nil {
		t.Fatalf("write skills metadata: %v", err)
	}
	indexPath = filepath.Join(indexDir, "INDEX.md")
	index := "# Local skill map\n\nUse skills.json for exact skill paths.\n\n| Intent | Read |\n|---|---|\n| Code changes | categories/engineering.md |\n"
	if err := os.WriteFile(indexPath, []byte(index), 0o644); err != nil {
		t.Fatalf("write index: %v", err)
	}
	rel, err := filepath.Rel(workDir, indexPath)
	if err != nil {
		t.Fatalf("relative index path: %v", err)
	}
	return rel, indexPath
}

func startLayeredTestSession(t *testing.T, a *Agent) *codexSession {
	t.Helper()
	session, err := a.startSessionWith(context.Background(), "", false, nil, nil)
	if err != nil {
		t.Fatalf("startSessionWith: %v", err)
	}
	cs, ok := session.(*codexSession)
	if !ok {
		t.Fatalf("session type = %T, want *codexSession", session)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func assertNativeCatalogKept(t *testing.T, cs *codexSession) {
	t.Helper()
	for i, arg := range cs.fenceArgs {
		if arg == "skills.include_instructions=false" {
			t.Fatalf("native catalog disabled at fence arg %d: %v", i, cs.fenceArgs)
		}
	}
	if strings.Contains(cs.promptPreamble, "Layered skill index") {
		t.Fatalf("unexpected layered index preamble:\n%s", cs.promptPreamble)
	}
}

func TestLayeredSkillsSession_ValidCustomIndexDisablesNativeCatalog(t *testing.T) {
	workDir, codexHome := layeredTestWorkspace(t)
	configPath, indexPath := writeLayeredCustomIndex(t, workDir)
	a := &Agent{
		workDir: workDir, codexHome: codexHome, skillsLayered: true,
		skillsLayeredIndex: configPath, activeIdx: -1,
	}

	cs := startLayeredTestSession(t, a)
	if !containsSequence(cs.fenceArgs, []string{"-c", "skills.include_instructions=false"}) {
		t.Fatalf("session args missing native catalog opt-out: %v", cs.fenceArgs)
	}
	if !containsSequence(cs.buildExecArgs("hi", nil), []string{"-c", "skills.include_instructions=false"}) {
		t.Fatalf("exec args missing native catalog opt-out: %v", cs.buildExecArgs("hi", nil))
	}
	for _, want := range []string{
		"Layered skill index",
		indexPath,
		filepath.Dir(indexPath),
		"categories/engineering.md",
		"skills.json",
	} {
		if !strings.Contains(cs.promptPreamble, want) {
			t.Fatalf("preamble missing %q:\n%s", want, cs.promptPreamble)
		}
	}
}

func TestLayeredSkillsSession_NoIndexKeepsNativeCatalog(t *testing.T) {
	workDir, codexHome := layeredTestWorkspace(t)
	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{name: "feature disabled"},
		{name: "enabled without index", enabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{workDir: workDir, codexHome: codexHome, skillsLayered: tc.enabled, activeIdx: -1}
			assertNativeCatalogKept(t, startLayeredTestSession(t, a))
		})
	}
}

func TestLayeredSkillsSession_MissingOrEmptyIndexKeepsNativeCatalog(t *testing.T) {
	workDir, codexHome := layeredTestWorkspace(t)
	emptyPath := filepath.Join(workDir, "empty-index.md")
	if err := os.WriteFile(emptyPath, []byte(" \n"), 0o644); err != nil {
		t.Fatalf("write empty index: %v", err)
	}
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "missing", path: filepath.Join(workDir, "missing-index.md")},
		{name: "empty", path: emptyPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{
				workDir: workDir, codexHome: codexHome, skillsLayered: true,
				skillsLayeredIndex: tc.path, activeIdx: -1,
			}
			assertNativeCatalogKept(t, startLayeredTestSession(t, a))
		})
	}
}

func TestLayeredSkillsConfig_WorkspaceOptionsRoundTrip(t *testing.T) {
	raw := map[string]any{
		"skills_layered":       true,
		"skills_layered_index": "indexes/local.md",
	}
	cfg := layeredSkillsConfigFromOptions(raw)
	if !cfg.Enabled || cfg.IndexPath != "indexes/local.md" {
		t.Fatalf("layeredSkillsConfigFromOptions = %#v", cfg)
	}

	a := &Agent{skillsLayered: true, skillsLayeredIndex: cfg.IndexPath}
	opts := a.WorkspaceAgentOptions()
	if got, _ := opts["skills_layered"].(bool); !got {
		t.Fatalf("WorkspaceAgentOptions missing skills_layered: %#v", opts)
	}
	if got, _ := opts["skills_layered_index"].(string); got != cfg.IndexPath {
		t.Fatalf("WorkspaceAgentOptions skills_layered_index = %q, want %q", got, cfg.IndexPath)
	}
}
