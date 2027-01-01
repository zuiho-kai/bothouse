package main

// `bothouse report pass|reject --id <board>`: end a workspace [report] the bridge holds for the
// chat lead (core/team_report_accept.go). th ok calls pass, th no calls reject.

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// reportVerdictCommand returns 0 when done, 3 when no report of that item is held, 1 otherwise.
func reportVerdictCommand(action string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	id := fs.Int("id", 0, "task-board item id of the held [report]")
	verdict := fs.String("verdict", "", "pass: item by item, which expectation is met and the evidence")
	reason := fs.String("reason", "", "reject: why it goes back")
	carried := fs.Bool("with-files", false, "pass: the caller sends the deliverables with this pass itself")
	privateDocuments := fs.Bool("private-documents", false, "pass: request confirmed delivery for direct chat documents")
	noVideo := fs.Bool("no-video", false, "pass: explicitly declare this task delivers no video")
	scopeChecked := fs.Bool("scope-checked", false, "pass: explicitly declare all assigned expectations were verified")
	unverified := fs.String("unverified", "", "pass: out-of-scope items disclosed as unverified")
	fixCommit := fs.String("fix-commit", "", "pass: expected review-fix commit SHA for swap verification")
	closure := fs.String("closure", "", "independent goal decision as JSON (result, next_action, required, stages, remaining)")
	var sums []string
	var paths []string
	fs.Func("carries", "pass: a file the caller sends with this pass; the report does not post its own copy (repeatable)", func(path string) error {
		b, err := os.ReadFile(path)
		if err == nil {
			paths = append(paths, path)
			sums = append(sums, fmt.Sprintf("%x", sha256.Sum256(b)))
		}
		return err
	})
	dataDir := fs.String("data-dir", "", "data directory (default: $CC_DATA_DIR or ~/.bothouse)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *id <= 0 {
		fmt.Fprintf(stderr, "usage: bothouse report %s --id <board item> [--verdict ...|--reason ...] [--no-video] [--scope-checked] [--unverified ...]\n", action)
		return 2
	}
	text := *verdict
	outOfScope := ""
	if action == "reject" {
		text = *reason
	} else {
		outOfScope = strings.TrimSpace(*unverified)
	}
	if !*privateDocuments {
		paths = nil
	}
	var decision map[string]any
	if *closure != "" {
		if err := json.Unmarshal([]byte(*closure), &decision); err != nil || decision == nil {
			fmt.Fprintln(stderr, "invalid --closure JSON")
			return 2
		}
	}
	body, _ := json.Marshal(map[string]any{
		"closure":        decision,
		"session":        os.Getenv("CC_SESSION_KEY"),
		"document_paths": paths,
		"board":          *id,
		"action":         action,
		"verdict":        text,
		"carried":        *carried,
		"carried_sums":   sums,
		"no_video":       action == "pass" && *noVideo,
		"scope_checked":  action == "pass" && *scopeChecked,
		"unverified":     outOfScope,
		"fix_commit":     func() string { if action == "pass" { return strings.TrimSpace(*fixCommit) }; return "" }(),
		"by":             os.Getenv("CC_PROJECT"),
	})
	resp, err := apiPost(resolveSocketPath(*dataDir), "/team/report/verdict", body)
	if err != nil {
		fmt.Fprintf(stderr, "report %s: %v\n", action, err)
		return 1
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		if *privateDocuments {
			var result struct {
				Delivered bool `json:"documents_delivered"`
			}
			if err := json.Unmarshal(data, &result); err != nil {
				fmt.Fprintf(stderr, "report pass: unreadable receipt: %v\n", err)
				return 1
			}
			if result.Delivered {
				fmt.Fprintln(stdout, "documents_delivered")
				return 0
			}
		}
		if action == "pass" {
			fmt.Fprintf(stdout, "#%d 的汇报已放行，贴到聊天频道\n", *id)
		} else {
			fmt.Fprintf(stdout, "#%d 的汇报已打回，不贴\n", *id)
		}
		return 0
	case http.StatusNotFound:
		fmt.Fprintf(stderr, "report %s: #%d 没有等主角色验收的文字汇报\n", action, *id)
		return 3
	default:
		fmt.Fprintf(stderr, "report %s: %s\n", action, strings.TrimSpace(string(data)))
		return 1
	}
}
