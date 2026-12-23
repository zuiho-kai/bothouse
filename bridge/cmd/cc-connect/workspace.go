package main

// Team mode D: `bothouse workspace new|list` — the lead or a working role adds 「工作区n+1」
// to its chat channel, or lists the chat channel's workspaces. CC_SESSION_KEY says which channel.

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

func runWorkspace(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printWorkspaceUsage()
		return
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("workspace "+sub, flag.ExitOnError)
	session := fs.String("session-key", envSessionKey(), "chat or workspace channel (default: $CC_SESSION_KEY)")
	dataDir := fs.String("data-dir", "", "data directory (default: $CC_DATA_DIR or ~/.bothouse)")
	jsonOut := fs.Bool("json", false, "print raw JSON")
	action := fs.String("action", "", "check: take, resume or return")
	project := fs.String("project", os.Getenv("CC_PROJECT"), "current project")
	handoff := fs.String("handoff", os.Getenv("CC_HANDOFF"), "current claim identity")
	chat := fs.String("chat", "", "park: the chat channel that handed the task off; refused unless it owns the workspace")
	before := fs.String("before", "", "park: RFC 3339 time the task was bound; parks that chat's newest handoff at or before it")
	stop := fs.Bool("stop", false, "park: also stop the turn running in the workspace when it is freed (the user stopped the task)")
	owner := fs.String("owner", "", "claim: who the task goes to (platform user/bot id), mentioned if the ten-minute check finds no progress")
	title := fs.String("title", "", "claim: the task's short name, shown in that nudge")
	boardID := fs.Int("board", 0, "claim: the task-board item handed off; the bridge records the task's state against it")
	kind := fs.String("kind", "report", "exit: report (final), batch (keep working), or failed")
	to := fs.String("to", "", "transition: closed, paused, returned or failed")
	why := fs.String("why", "", "transition: the reason recorded with it")
	reopen := fs.Bool("reopen", false, "transition: take a closed task back for rework (closed → paused)")
	archive := fs.Bool("archive", false, "transition: audited retirement of an obsolete or superseded task (closed only, requires --why)")
	crossChannel := fs.String("cross-channel", "", "transition: explicit authorization reason for cross-channel archive")
	file := fs.String("file", "", "exit: the report draft (its first line 「[report] #id 背景：…」); - reads stdin")
	_ = parseWorkspaceFlags(fs, rest)
	if *session == "" && sub != "transition" {
		workspaceFail(fmt.Errorf("no channel: run this inside a bothouse agent session or pass --session-key discord:<channel id>"))
	}
	sock := resolveSocketPath(*dataDir)
	switch sub {
	case "check":
		body, _ := json.Marshal(core.TeamWorkspaceCheckRequest{Board: *boardID, Action: *action, Project: *project, SessionKey: *session, Handoff: *handoff})
		resp, err := apiPost(sock, "/team/workspace/check", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		var result core.TeamWorkspaceCheckResult
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			workspaceFail(err)
		}
		if *jsonOut {
			printModelJSON(result)
		} else {
			fmt.Println(result.Message)
		}
		if resp.StatusCode != http.StatusOK || !result.Allowed {
			os.Exit(1)
		}
	case "new":
		body, _ := json.Marshal(map[string]string{"session_key": *session})
		resp, err := apiPost(sock, "/team/workspace/new", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		var r core.TeamWorkspaceNewResult
		_ = json.Unmarshal(data, &r)
		if *jsonOut {
			printModelJSON(r)
			return
		}
		fmt.Printf("%s\t%s\n", r.Workspace.ID, r.Workspace.Name)
	case "claim":
		if fs.NArg() < 1 {
			workspaceFail(fmt.Errorf("usage: bothouse workspace claim <workspace channel id>"))
		}
		body, _ := json.Marshal(map[string]any{"session_key": *session, "workspace_id": fs.Arg(0), "owner": *owner, "title": *title, "board": *boardID, "project": *project})
		resp, err := apiPost(sock, "/team/workspace/claim", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		fmt.Println(strings.TrimSpace(string(data)))
	case "park":
		// Optional <workspace id>; without it the session (CC_SESSION_KEY) is the workspace.
		req := map[string]any{"session_key": *session, "chat": *chat, "before": *before, "stop": *stop}
		if fs.NArg() > 0 {
			req["workspace_id"] = fs.Arg(0)
		}
		body, _ := json.Marshal(req)
		resp, err := apiPost(sock, "/team/workspace/park", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		var r core.TeamWorkspaceParkResult
		_ = json.Unmarshal(data, &r)
		if *jsonOut {
			printModelJSON(r)
			return
		}
		if r.Freed {
			fmt.Printf("%s\tfreed\n", r.Workspace)
		} else {
			fmt.Printf("%s\tkept (other tasks in work)\n", r.Workspace)
		}
	case "delete":
		// #1904: take an idle workspace out for good. Optional <workspace id>; without it the
		// session is the workspace. In use: exit 1 with the reason (--json: the API's answer).
		req := map[string]any{"session_key": *session}
		if fs.NArg() > 0 {
			req["workspace_id"] = fs.Arg(0)
		}
		body, _ := json.Marshal(req)
		resp, err := apiPost(sock, "/team/workspace/delete", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		var r core.TeamWorkspaceDeleteResult
		if json.Unmarshal(data, &r) != nil || (resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict) {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		if *jsonOut {
			printModelJSON(r)
		} else if r.Deleted {
			fmt.Printf("%s\tdeleted\n", r.Workspace)
		} else {
			fmt.Fprintf(os.Stderr, "Error: %s (%s)\n", r.Error, r.Reason)
		}
		if !r.Deleted {
			os.Exit(1)
		}
	case "exit":
		// #699 C: the only handback. th back runs it.
		var raw []byte
		var err error
		switch *file {
		case "":
			workspaceFail(fmt.Errorf("usage: bothouse workspace exit --file <report draft> [--kind report|batch|failed]"))
		case "-":
			raw, err = io.ReadAll(os.Stdin)
		default:
			raw, err = os.ReadFile(*file)
		}
		if err != nil {
			workspaceFail(err)
		}
		body, _ := json.Marshal(map[string]any{"session_key": *session, "project": *project, "handoff": *handoff, "kind": *kind, "text": string(raw)})
		resp, err := apiPost(sock, "/team/workspace/exit", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		var r core.WorkspaceExitResult
		_ = json.Unmarshal(data, &r)
		if *jsonOut {
			printModelJSON(r)
			return
		}
		fmt.Printf("%s\thanded back #%d (%s)\n", r.Workspace, r.Board, r.State)
	case "transition":
		// #699 D: board.py's done / reject / wait change the task's state here; a bridge that is not
		// running is an error (the board does not record a state of its own).
		if *boardID <= 0 || *to == "" {
			workspaceFail(fmt.Errorf("usage: bothouse workspace transition --board <id> --to closed|paused|returned|failed [--why <reason>] [--archive] [--cross-channel <reason>]"))
		}
		body, _ := json.Marshal(map[string]any{"id": *boardID, "to": *to, "why": *why, "reopen": *reopen, "archive": *archive, "cross_channel_why": *crossChannel, "by": "board:" + *project, "project": *project, "session_key": *session, "handoff": *handoff})
		resp, err := apiPost(sock, "/team/task/transition", body)
		if err != nil {
			workspaceFail(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			workspaceFail(fmt.Errorf("%s", strings.TrimSpace(string(data))))
		}
		fmt.Println(strings.TrimSpace(string(data)))
	case "list":
		var r core.TeamWorkspaceListResult
		if err := modelAPIGet(sock, "/team/workspace/list?"+url.Values{"session_key": {*session}}.Encode(), &r); err != nil {
			workspaceFail(err)
		}
		if *jsonOut {
			printModelJSON(r)
			return
		}
		fmt.Printf("chat %s\n", r.Parent)
		if r.Hint != "" {
			fmt.Println(r.Hint)
		}
		for _, w := range r.Workspaces {
			fmt.Printf("%s\t%s\n", w.ID, w.Name)
		}
		if len(r.Pool) > 0 {
			fmt.Println("pool")
			for _, w := range r.Pool {
				fmt.Printf("%s\t%s\towner=%s\topen=%d\tparked=%d\n", w.ID, w.Name, w.Owner, w.Open, w.Parked)
			}
		}
	default:
		printWorkspaceUsage()
		os.Exit(1)
	}
}

func parseWorkspaceFlags(fs *flag.FlagSet, args []string) error {
	var positional []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		rest := fs.Args()
		consumed := len(args) - len(rest)
		if consumed > 0 && args[consumed-1] == "--" {
			positional = append(positional, rest...)
			break
		}
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
	return fs.Parse(append([]string{"--"}, positional...))
}

func printWorkspaceUsage() {
	fmt.Println(`Usage: bothouse workspace <new|list|claim|park|delete|exit|transition|check> [<workspace id>] [--session-key discord:<channel id>] [--json]

  check  --board <id> --action take|resume|return --json
         read-only current task, board, review and remaining work snapshot.
         Identity defaults to CC_PROJECT, CC_SESSION_KEY and CC_HANDOFF.
         Denied actions print the snapshot and exit 1. Allowed actions exit 0.

  new    create 「工作区(max+1)」 in the category's shared pool for this chat channel
  list   list this chat channel's workspaces and the category's shared pool
  claim  record this chat channel as the one handing off to <workspace id> (also resumes a paused task);
         [--owner <id>] [--title <short name>]: who the task goes to and what it is, for the
         ten-minute check; [--board <item id>]: the task-board item, whose state the bridge
         records (dispatched → working → paused), refused when that task is closed (no progress: nudge first, pause after one more quiet window).
         A configured project name is resolved to its ready platform user ID; without one,
         the claim fails. Options may appear before or after the workspace ID.
  park   pause one task of <workspace id> (default: this workspace); with no other task in
         work there the workspace goes back to the pool and its sessions are reset;
         --stop: the pause comes from outside the workspace, so its running turn is stopped
         before the workspace is given back;
         --chat <chat key> [--before <RFC 3339>]: only that chat channel's task, refused
         when the workspace belongs to another chat channel now
  delete take an idle <workspace id> out for good (platforms whose channels the bridge removes:
         the web channels of DSH); refused with the reason while a task is in work there or a
         paused task waits to continue there
  exit   hand this workspace's task back: --file <report draft> (- = stdin), [--kind failed];
         the task's state moves to returned (or failed) and the report goes to the chat channel.
         The only handback: a [report] written in a reply is not read (th back runs this)
  transition  --board <id> --to closed|paused|returned|failed [--why] [--archive]: board.py's done,
         archive, reject and wait; a task with no state record is left as is (known=false)

Enabled by default for the primary role on supported channels, including compatible cloud_web gateways.
team_workspaces = false turns it off.`)
}

func workspaceFail(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	os.Exit(1)
}
