package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The rule and playbook text shipped to models names one way to hand work to a workspace and take
// it back: th (contrib/lead/th). The older ws-handoff / ws-up / ws-forward / ws-pass scripts are
// being retired, so that text must not teach them again. The files are read from the source tree,
// the way toolFS does (agent_tools_test.go). Go string constants are not scanned here yet.
var (
	oldWorkspaceCommand = regexp.MustCompile(`\bws-(handoff|up|forward|pass)\b`)
	shippedRuleText     = []string{
		"../contrib/lead/PLAYBOOK*.md",
		"../contrib/lead/DEPT_MANAGER*.md",
		"team_rules/*.md",
		"../contrib/hooks/rules/*.md",
		"../contrib/tools/rules/*",
	}
	// file (slash path as globbed) → why it may still name an old command. Empty: nothing is exempt.
	oldWorkspaceCommandExempt = map[string]string{}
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

func TestShippedRuleTextNamesOnlyTh(t *testing.T) {
	var hits []string
	for _, pat := range shippedRuleText {
		files, err := filepath.Glob(pat)
		if err != nil || len(files) == 0 {
			t.Fatalf("no files for %s: %v", pat, err)
		}
		for _, f := range files {
			name := filepath.ToSlash(f)
			if _, ok := oldWorkspaceCommandExempt[name]; ok {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			hits = append(hits, oldWorkspaceCommandHits(name, string(b))...)
		}
	}
	if len(hits) > 0 {
		t.Fatalf("rule text shipped to models names a retired workspace command; say it with th (run `th` for the usage):\n%s", strings.Join(hits, "\n"))
	}
}

// The scan itself: it reports file and line, and does not trip on words that only contain a name.
func TestOldWorkspaceCommandHits(t *testing.T) {
	got := oldWorkspaceCommandHits("x.md", "th back\n跑 `ws-up --ask` 问\nnews-update, ws-passes\n用 ws-forward 转")
	want := []string{"x.md:2: ws-up", "x.md:4: ws-forward"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
}
