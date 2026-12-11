package codex

// #2751 channel folder (core/channel_folder.go): Codex loads project hooks only from the cwd's
// .codex/hooks.json, but user-level hooks from $CODEX_HOME/hooks.json whatever the cwd. A Codex
// member working in a channel's folder therefore gets a CODEX_HOME of its own,
// <role>/.cc-connect/channel-codex-home: every entry of its usual home is linked (login,
// sessions, skills, so a conversation resumes and nothing is copied), config.toml is a copy
// (hook trust written for this home stays here), and hooks.json is the usual user hooks plus
// the role's own .codex/hooks.json. The hook commands carry the role by absolute path
// (--role <dir>), so they behave the same from any cwd.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/internal/codexhome"
)

// channelHomeFor: the CODEX_HOME a member in a channel folder runs with: its own one when its
// role has bothouse hooks, else current (the account's, unchanged). base "" = the default home.
func channelHomeFor(roleDir, base, current string) (string, error) {
	want, err := bothouseCodexHookCommands(roleDir)
	if err != nil {
		return current, err
	}
	if len(want) == 0 {
		return current, nil
	}
	if strings.TrimSpace(base) == "" {
		base = codexhome.Dir()
	}
	return channelCodexHome(roleDir, base)
}

func channelCodexHome(roleDir, base string) (string, error) {
	home := filepath.Join(roleDir, ".cc-connect", "channel-codex-home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	if base != "" {
		entries, err := os.ReadDir(base)
		if err != nil && !os.IsNotExist(err) {
			return "", fmt.Errorf("read codex home %s: %w", base, err)
		}
		for _, e := range entries {
			name := e.Name()
			if name == "hooks.json" || name == "config.toml" {
				continue
			}
			link, target := filepath.Join(home, name), filepath.Join(base, name)
			if fi, err := os.Lstat(link); err == nil {
				if cur, _ := os.Readlink(link); fi.Mode()&os.ModeSymlink == 0 || cur == target {
					continue // already this account's, or a file Codex wrote here itself
				}
				_ = os.Remove(link) // a link into the previous account's home
			}
			if err := os.Symlink(target, link); err != nil {
				return "", fmt.Errorf("link %s into the channel codex home: %w", name, err)
			}
		}
		cfg := filepath.Join(home, "config.toml")
		if _, err := os.Stat(cfg); os.IsNotExist(err) {
			if b, err := os.ReadFile(filepath.Join(base, "config.toml")); err == nil {
				if err := os.WriteFile(cfg, b, 0o600); err != nil {
					return "", err
				}
			}
		}
	}
	merged, err := mergeCodexHooks(filepath.Join(base, "hooks.json"), filepath.Join(roleDir, ".codex", "hooks.json"))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(home, "hooks.json"), merged, 0o600); err != nil {
		return "", err
	}
	return home, nil
}

// mergeCodexHooks: the "hooks" event lists of the files, concatenated in order (a missing file
// adds nothing); other top-level keys come from the first file that has them.
func mergeCodexHooks(paths ...string) ([]byte, error) {
	out := map[string]any{}
	events := map[string][]any{}
	var order []string
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("%s is not valid JSON: %w", p, err)
		}
		for k, v := range doc {
			if k == "hooks" {
				m, _ := v.(map[string]any)
				for ev, list := range m {
					items, _ := list.([]any)
					if _, seen := events[ev]; !seen {
						order = append(order, ev)
					}
					events[ev] = append(events[ev], items...)
				}
				continue
			}
			if _, ok := out[k]; !ok {
				out[k] = v
			}
		}
	}
	hooks := map[string]any{}
	for _, ev := range order {
		hooks[ev] = events[ev]
	}
	out["hooks"] = hooks
	return json.MarshalIndent(out, "", "  ")
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}
