package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/chenhg5/cc-connect/core"
)

func runCheckpoint(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: bothouse checkpoint <create|list|rollback> [flags]")
		os.Exit(2)
	}
	sub := args[0]
	if sub == "-h" || sub == "--help" || sub == "help" {
		fmt.Println("Usage: bothouse checkpoint <create|list|rollback> [flags]")
		fmt.Println("  create   [--repo <dir>] [--session <key>] [--project <name>] [--turn <id>] [--label <text>] [--json]")
		fmt.Println("  list     [--repo <dir>] [--session <key>] [--json]")
		fmt.Println("  rollback --ref <ref> [--repo <dir>] [--session <key>] [--json]")
		return
	}
	rest := args[1:]
	switch sub {
	case "create":
		fs := flag.NewFlagSet("checkpoint create", flag.ExitOnError)
		repo := fs.String("repo", ".", "git repository path")
		session := fs.String("session", "", "session key scope")
		project := fs.String("project", "", "project name")
		turn := fs.String("turn", "", "turn identifier")
		label := fs.String("label", "", "checkpoint label")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		cp, err := core.CreateGitCheckpoint(*repo, core.GitCheckpointOptions{
			SessionKey: *session,
			Project:    *project,
			TurnID:     *turn,
			Label:      *label,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "checkpoint create: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(cp)
			return
		}
		fmt.Printf("created %s (%s, %d files)\n", cp.Ref, cp.Commit[:min(8, len(cp.Commit))], cp.FilesCount)

	case "list":
		fs := flag.NewFlagSet("checkpoint list", flag.ExitOnError)
		repo := fs.String("repo", ".", "git repository path")
		session := fs.String("session", "", "session key scope (empty = all)")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		list, err := core.ListGitCheckpoints(*repo, *session)
		if err != nil {
			fmt.Fprintf(os.Stderr, "checkpoint list: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(list)
			return
		}
		if len(list) == 0 {
			fmt.Println("no checkpoints found")
			return
		}
		for _, cp := range list {
			fmt.Printf("%s  %s  files=%d  %s\n", cp.CreatedAt, cp.Ref, cp.FilesCount, cp.Label)
		}

	case "rollback":
		fs := flag.NewFlagSet("checkpoint rollback", flag.ExitOnError)
		repo := fs.String("repo", ".", "git repository path")
		ref := fs.String("ref", "", "private checkpoint ref (refs/bothouse/checkpoints/...)")
		session := fs.String("session", "", "session key scope for safety snapshot")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		if *ref == "" {
			fmt.Fprintln(os.Stderr, "checkpoint rollback: --ref is required")
			os.Exit(2)
		}
		res, err := core.RollbackGitCheckpoint(*repo, *ref, *session)
		if err != nil {
			fmt.Fprintf(os.Stderr, "checkpoint rollback: %v\n", err)
			os.Exit(1)
		}
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(res)
			return
		}
		fmt.Printf("rolled back to %s (restored=%d, removed=%d)\n", res.TargetRef, res.RestoredFiles, len(res.RemovedFiles))

	default:
		fmt.Fprintf(os.Stderr, "unknown checkpoint subcommand %q (expected create, list, or rollback)\n", sub)
		os.Exit(2)
	}
}
