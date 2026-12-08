package core

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The same rule as rules_text_th_only_test.go, for the text the bridge itself builds: string
// literals in the non-test Go files of core and cmd must not name a retired workspace command
// (ws-handoff / ws-up / ws-forward / ws-pass). Comments may: they are not shipped to anyone.
var goTextRoots = []string{".", "../cmd"}

// "file command" (slash path from bridge/core) → why that file's string literals still name it.
// Each entry is a place the bridge still runs the old script because th lacks a behaviour the caller
// needs, a file name the old script writes, or the one prompt kept on purpose.
var oldWorkspaceCommandGoExempt = map[string]string{
	"reply_task.go ws-forward":                           "runs it for one case: the user's answer to a paused question; th again has no rollback when no workspace takes it and files the words as the lead's",
	"team_pr_events.go ws-handoff":                       "runs --resume: keeps the task's number (a finished task too) and dispatcher and rolls the board back when the handoff fails; th again does not",
	"team_wait_external.go ws-handoff":                   "runs --resume (same reasons, plus exit code 3 stops the retries) and strips the script's own prefix from its error line",
	"team_workspace_one.go ws-handoff":                   "runs --resume with the user's answer (kept verbatim as the user's words; th again files it as the lead's) and --drain (a no-op in the script, no th counterpart)",
	"team_task_review.go ws-handoff":                     "rewrites a bare command name in the review prompt to its full path; the prompt says th now, the entry goes with the script",
	"team_report_ref_gate.go ws-pass":                    "a reference task's attachments go out only through ws-pass (the side-by-side judge); th ok takes no attachment",
	"team_report_ref_gate.go ws-forward":                 "same prompt as the ws-pass line above, kept as one piece",
	"../cmd/cc-connect/send_foreign_media.go ws-handoff": "a file name (ws-handoff-last.json) the script writes, not a command shown to anyone",
}

// oldWorkspaceCommandGoHits parses one Go source and reports each string literal that names an
// old command, as "name:line: command".
func oldWorkspaceCommandGoHits(name string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var hits []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		text, err := strconv.Unquote(lit.Value)
		if err != nil {
			text = lit.Value
		}
		start := fset.Position(lit.Pos()).Line
		lines := []string{text} // an interpreted string sits on one source line whatever \n it holds
		if strings.HasPrefix(lit.Value, "`") {
			lines = strings.Split(text, "\n")
		}
		for i, line := range lines {
			for _, m := range oldWorkspaceCommand.FindAllString(line, -1) {
				if _, ok := oldWorkspaceCommandGoExempt[name+" "+m]; !ok {
					hits = append(hits, fmt.Sprintf("%s:%d: %s", name, start+i, m))
				}
			}
		}
		return true
	})
	return hits, nil
}

func TestGoTextNamesOnlyTh(t *testing.T) {
	var hits []string
	seen := map[string]bool{}
	for _, root := range goTextRoots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			name := filepath.ToSlash(path)
			seen[name] = true
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			h, err := oldWorkspaceCommandGoHits(name, b)
			if err != nil {
				return err
			}
			hits = append(hits, h...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for key := range oldWorkspaceCommandGoExempt {
		if name, _, _ := strings.Cut(key, " "); !seen[name] {
			t.Errorf("exempt file %s is not in the tree any more; drop it from the list", name)
		}
	}
	sort.Strings(hits)
	if len(hits) > 0 {
		t.Fatalf("a string in the bridge names a retired workspace command; say it with th (run `th` for the usage):\n%s", strings.Join(hits, "\n"))
	}
}

// The scan itself: string literals count (raw ones by their own line), comments do not.
func TestOldWorkspaceCommandGoHits(t *testing.T) {
	src := "package x\n\n// ws-handoff in a comment\nvar a = \"run ws-up --ask\" // ws-pass\nvar b = `one\ntwo ws-forward`\nvar c = \"news-update\"\nvar d = \"a\\nb ws-pass\"\n"
	got, err := oldWorkspaceCommandGoHits("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"x.go:4: ws-up", "x.go:6: ws-forward", "x.go:8: ws-pass"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
}
