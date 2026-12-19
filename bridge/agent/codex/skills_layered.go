package codex

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// layeredSkillsConfig is the per-role opt-in for replacing Codex's always-injected
// skill catalog with a complete deployment-maintained index. Without IndexPath the
// native catalog stays enabled.
type layeredSkillsConfig struct {
	Enabled   bool
	IndexPath string
}

func layeredSkillsConfigFromOptions(opts map[string]any) layeredSkillsConfig {
	enabled, _ := opts["skills_layered"].(bool)
	indexPath, _ := opts["skills_layered_index"].(string)
	return layeredSkillsConfig{Enabled: enabled, IndexPath: strings.TrimSpace(indexPath)}
}

// buildLayeredSkillsPreamble returns the compact discovery instructions to add to
// the first-turn preamble. A missing, unreadable, or empty index is an error so the
// caller keeps Codex's native catalog instead of silently removing skill discovery.
func buildLayeredSkillsPreamble(workDir, customIndexPath string) (string, error) {
	path := strings.TrimSpace(customIndexPath)
	if path == "" {
		return "", errors.New("skills_layered_index is required when skills_layered is enabled")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(workDir, path)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve layered skill index %s: %w", path, err)
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return "", fmt.Errorf("read layered skill index %s: %w", absPath, err)
	}
	index := strings.TrimSpace(string(raw))
	if index == "" {
		return "", fmt.Errorf("layered skill index %s is empty", absPath)
	}
	return renderLayeredSkillsPreamble(index, absPath), nil
}

func renderLayeredSkillsPreamble(index, indexPath string) string {
	intro := fmt.Sprintf(`## Layered skill index

Codex's full native skill catalog is intentionally not injected into this session. Use the compact index below for discovery instead.

- The index below was loaded from %q.
- Resolve relative category, metadata, or skill paths in the index against %q, the index file's directory.
- A skill explicitly named by the user or by instructions still works by exact name; do not require a category lookup for explicit invocation.
- For intent discovery, choose the matching category file below, read it, then read only the original leaf SKILL.md files you decide to use. You may combine multiple category files when a task spans categories.
- Do not copy skills into the project; existing sandbox, approval, and permission boundaries still apply.
`, indexPath, filepath.Dir(indexPath))
	return strings.TrimSpace(intro + "\n" + index)
}
