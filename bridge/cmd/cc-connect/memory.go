package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func runMemory(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println("Usage: cc-connect memory <forget|pending|check-zones> [options]")
		fmt.Println("  forget --session <id> [--wiki <dir>] [--dry-run | --confirm] [--json]")
		fmt.Println("  pending <list|enqueue|approve|reject> [--wiki <dir>] [--json]")
		fmt.Println("  check-zones --file <path>")
		return
	}
	switch args[0] {
	case "forget":
		runMemoryForget(args[1:])
	case "pending":
		runMemoryPending(args[1:])
	case "check-zones":
		runMemoryCheckZones(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown memory subcommand: %s\n", args[0])
		os.Exit(1)
	}
}

func defaultMemoryWikiDir(flagVal string) string {
	if v := strings.TrimSpace(flagVal); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("BOTHOUSE_WIKI_DIR")); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "wiki")
	}
	return "."
}

func runMemoryForget(args []string) {
	fs := flag.NewFlagSet("memory forget", flag.ExitOnError)
	wikiDir := fs.String("wiki", "", "Wiki directory (defaults to $BOTHOUSE_WIKI_DIR or ~/wiki)")
	sessionID := fs.String("session", "", "Session ID whose AI-derived memory entries should be forgotten")
	dryRun := fs.Bool("dry-run", true, "Preview affected entries without modifying disk")
	confirm := fs.Bool("confirm", false, "Explicitly confirm removing matched AI-zone entries")
	asJSON := fs.Bool("json", false, "Output JSON")
	_ = fs.Parse(args)

	if strings.TrimSpace(*sessionID) == "" {
		fmt.Fprintln(os.Stderr, "error: --session is required")
		os.Exit(1)
	}
	effectiveDryRun := true
	if *confirm {
		effectiveDryRun = false
	} else if !*dryRun {
		fmt.Fprintln(os.Stderr, "error: pass --confirm explicitly to mutate wiki files (or omit for --dry-run)")
		os.Exit(1)
	}

	res, err := core.ForgetSessionMemory(defaultMemoryWikiDir(*wikiDir), *sessionID, effectiveDryRun)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return
	}
	mode := "DRY-RUN"
	if res.Applied {
		mode = "APPLIED"
	}
	fmt.Printf("[%s] session=%s files=%d matched=%d protected_skips=%d removed_lines=%d\n",
		mode, res.SessionID, len(res.AffectedFiles), len(res.MatchedEntries), len(res.ProtectedSkips), res.RemovedLines)
	for _, m := range res.MatchedEntries {
		fmt.Printf("  - %s:%d %s\n", m.Page, m.LineNumber, m.Line)
	}
	for _, s := range res.ProtectedSkips {
		fmt.Printf("  ! PROTECTED %s:%d %s\n", s.Page, s.LineNumber, s.Line)
	}
}

func runMemoryPending(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: cc-connect memory pending <list|enqueue|approve|reject>")
		os.Exit(1)
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("memory pending list", flag.ExitOnError)
		wikiDir := fs.String("wiki", "", "Wiki directory")
		status := fs.String("status", "pending", "Filter status (pending|approved|rejected|all)")
		asJSON := fs.Bool("json", false, "Output JSON")
		_ = fs.Parse(rest)
		items, err := core.ListWikiPending(defaultMemoryWikiDir(*wikiDir), *status)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(items)
			return
		}
		for _, it := range items {
			fmt.Printf("%s  [%s]  %s  (%s)\n", it.ID, it.Status, it.Page, it.Summary)
		}
	case "enqueue":
		fs := flag.NewFlagSet("memory pending enqueue", flag.ExitOnError)
		wikiDir := fs.String("wiki", "", "Wiki directory")
		page := fs.String("page", "", "Relative wiki markdown page path")
		file := fs.String("file", "", "Path to file holding proposed content")
		source := fs.String("source", "cli", "Proposal source")
		summary := fs.String("summary", "", "Short summary")
		_ = fs.Parse(rest)
		raw, err := os.ReadFile(*file)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error reading proposed file: %v\n", err)
			os.Exit(1)
		}
		item, err := core.EnqueueWikiPending(defaultMemoryWikiDir(*wikiDir), core.WikiPendingEnqueueInput{
			Page:            *page,
			Source:          *source,
			Summary:         *summary,
			ProposedContent: string(raw),
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Queued %s for %s\n", item.ID, item.Page)
	case "approve":
		fs := flag.NewFlagSet("memory pending approve", flag.ExitOnError)
		wikiDir := fs.String("wiki", "", "Wiki directory")
		note := fs.String("note", "", "Approval note")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "error: proposal id required")
			os.Exit(1)
		}
		item, err := core.ApproveWikiPending(defaultMemoryWikiDir(*wikiDir), fs.Arg(0), *note)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Approved %s -> %s\n", item.ID, item.Page)
	case "reject":
		fs := flag.NewFlagSet("memory pending reject", flag.ExitOnError)
		wikiDir := fs.String("wiki", "", "Wiki directory")
		note := fs.String("note", "", "Rejection reason")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "error: proposal id required")
			os.Exit(1)
		}
		item, err := core.RejectWikiPending(defaultMemoryWikiDir(*wikiDir), fs.Arg(0), *note)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Rejected %s (%s)\n", item.ID, item.Page)
	default:
		fmt.Fprintf(os.Stderr, "unknown pending subcommand: %s\n", sub)
		os.Exit(1)
	}
}

func runMemoryCheckZones(args []string) {
	fs := flag.NewFlagSet("memory check-zones", flag.ExitOnError)
	file := fs.String("file", "", "Markdown file to inspect")
	_ = fs.Parse(args)
	if strings.TrimSpace(*file) == "" {
		fmt.Fprintln(os.Stderr, "error: --file is required")
		os.Exit(1)
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	zones, err := core.ParseWikiZones(string(raw))
	if err != nil {
		fmt.Fprintf(os.Stderr, "zone syntax error: %v\n", err)
		os.Exit(1)
	}
	for _, z := range zones {
		fmt.Printf("%s: lines %d-%d\n", z.Kind, z.StartLine+1, z.EndLine)
	}
}
