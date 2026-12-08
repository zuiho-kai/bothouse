package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// There is one way to hand work to a workspace and take it back: th (contrib/lead/th). The four
// scripts before it (ws-handoff, ws-up, ws-forward, ws-pass) are only notices naming the th command,
// so nothing under bridge/ may name them again: code, comments, tests, scripts, rules or documents.
// Release notes (docs/release-notes, outside bridge/) keep what they said.
var (
	oldWorkspaceCommand = regexp.MustCompile(`\bws-(handoff|up|forward|pass)\b`)
	// The kinds of file scanned; a file with no extension is scanned too (the scripts of contrib/lead).
	thOnlyExts = map[string]bool{"": true, ".go": true, ".py": true, ".md": true, ".json": true, ".sh": true,
		".toml": true, ".yml": true, ".yaml": true, ".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".txt": true}
	thOnlySkipDirs = map[string]bool{".git": true, "node_modules": true, "dist": true, "__pycache__": true}
	// file (slash path from bridge/) → why it may name an old command
	thOnlyExempt = map[string]string{
		"contrib/lead/ws-handoff":         "the notice",
		"contrib/lead/ws-up":              "the notice",
		"contrib/lead/ws-forward":         "the notice",
		"contrib/lead/ws-pass":            "the notice",
		"contrib/lead/_retired.py":        "what the notices say",
		"contrib/lead/test_retired.py":    "runs the notices",
		"core/rules_text_th_only_test.go": "this test",
	}
)

func oldWorkspaceCommandHits(name, text string) []string {
	var hits []string
	for i, line := range strings.Split(text, "\n") {
		if m := oldWorkspaceCommand.FindString(line); m != "" {
			hits = append(hits, fmt.Sprintf("%s:%d: %s", name, i+1, m))
		}
	}
	return hits
}

func TestBridgeNamesOnlyTh(t *testing.T) {
	var hits []string
	named, scanned := map[string]bool{}, map[string]bool{}
	err := filepath.WalkDir("..", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if thOnlySkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if !thOnlyExts[ext] || !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
			return nil // a built binary
		}
		name := strings.TrimPrefix(filepath.ToSlash(path), "../")
		scanned[ext] = true
		h := oldWorkspaceCommandHits(name, string(b))
		if _, ok := thOnlyExempt[name]; ok {
			named[name] = len(h) > 0
			return nil
		}
		hits = append(hits, h...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{"", ".go", ".py", ".md", ".json", ".sh"} {
		if !scanned[ext] {
			t.Errorf("no file with extension %q was scanned", ext)
		}
	}
	for name := range thOnlyExempt {
		if !named[name] {
			t.Errorf("%s is exempt but is gone or names no old command; drop it from the list", name)
		}
	}
	sort.Strings(hits)
	if len(hits) > 0 {
		t.Fatalf("a retired workspace command is named; say it with th (run `th` for the usage):\n%s", strings.Join(hits, "\n"))
	}
}

// The scan itself: it reports file and line, and does not trip on words that only contain a name.
func TestOldWorkspaceCommandHits(t *testing.T) {
	got := oldWorkspaceCommandHits("x.md", "th back\n跑 `ws-up --ask` 问\nnews-update, ws-passes\n// 用 ws-forward 转")
	want := []string{"x.md:2: ws-up", "x.md:4: ws-forward"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
}
