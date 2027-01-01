package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
)

func runTimer(args []string) {
	if len(args) == 0 {
		printTimerUsage()
		return
	}

	switch args[0] {
	case "routes":
		if err := runTimerRoutes(args[1:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "add":
		runTimerAdd(args[1:])
	case "list":
		runTimerList(args[1:])
	case "info":
		runTimerInfo(args[1:])
	case "del", "delete", "rm", "remove":
		runTimerDel(args[1:])
	case "--help", "-h", "help":
		printTimerUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown timer subcommand: %s\n", args[0])
		printTimerUsage()
		os.Exit(1)
	}
}

func runTimerAdd(args []string) {
	var project, sessionKey, delay, atTime, prompt, execCmd, desc, dataDir, sessionMode, model string
	var timeoutMins *int
	var mute, silent, injectIfBusy, handoff, forward, guard bool
	var replyBoard, supplementBoard int
	var supplementHandoff string

	var positional []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project", "-p":
			if i+1 < len(args) {
				i++
				project = args[i]
			}
		case "--session-key", "--session", "-s":
			if i+1 < len(args) {
				i++
				sessionKey = args[i]
			}
		case "--delay", "-d":
			if i+1 < len(args) {
				i++
				delay = args[i]
			}
		case "--at", "-a":
			if i+1 < len(args) {
				i++
				atTime = args[i]
			}
		case "--prompt":
			if i+1 < len(args) {
				i++
				prompt = args[i]
			}
		case "--exec":
			if i+1 < len(args) {
				i++
				execCmd = args[i]
			}
		case "--desc", "--description":
			if i+1 < len(args) {
				i++
				desc = args[i]
			}
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		case "--session-mode":
			if i+1 < len(args) {
				i++
				sessionMode = args[i]
			}
		case "--model":
			if i+1 < len(args) {
				i++
				model = args[i]
			}
		case "--timeout-mins":
			if i+1 < len(args) {
				i++
				v, err := strconv.Atoi(args[i])
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error: invalid --timeout-mins: %v\n", err)
					os.Exit(1)
				}
				timeoutMins = &v
			}
		case "--mute":
			mute = true
		case "--silent":
			silent = true
		case "--inject-if-busy":
			injectIfBusy = true
		case "--handoff":
			handoff = true
		case "--forward":
			forward = true
		case "--guard":
			guard = true
		case "--supplement-to":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "Error: --supplement-to requires board:handoff")
				os.Exit(1)
			}
			i++
			id, h, _ := strings.Cut(args[i], ":")
			board, err := strconv.Atoi(id)
			stamp, stampErr := strconv.ParseInt(h, 10, 64)
			if err != nil || board <= 0 || stampErr != nil || stamp <= 0 {
				fmt.Fprintln(os.Stderr, "Error: invalid --supplement-to target")
				os.Exit(1)
			}
			supplementBoard, supplementHandoff = board, h
		case "--reply-board":
			if i+1 < len(args) {
				i++
				v, err := strconv.Atoi(strings.TrimPrefix(args[i], "#"))
				if err != nil || v <= 0 {
					fmt.Fprintf(os.Stderr, "Error: invalid --reply-board: %s\n", args[i])
					os.Exit(1)
				}
				replyBoard = v
			}
		case "--help", "-h":
			printTimerAddUsage()
			return
		default:
			positional = append(positional, args[i])
		}
	}

	// Fallback to env vars
	if project == "" {
		project = os.Getenv("CC_PROJECT")
	}
	if sessionKey == "" {
		sessionKey = envSessionKey()
	}

	// Positional: <delay_or_time> <prompt...>
	if delay == "" && atTime == "" && len(positional) >= 2 {
		delay = positional[0]
		if prompt == "" && execCmd == "" {
			prompt = strings.Join(positional[1:], " ")
		}
	} else if prompt == "" && execCmd == "" && len(positional) > 0 {
		prompt = strings.Join(positional, " ")
	}

	fireTime := delay
	if atTime != "" {
		fireTime = atTime
	}

	if fireTime == "" || (prompt == "" && execCmd == "") {
		fmt.Fprintln(os.Stderr, "Error: delay/at time and either --prompt or --exec are required")
		printTimerAddUsage()
		os.Exit(1)
	}
	if prompt != "" && execCmd != "" {
		fmt.Fprintln(os.Stderr, "Error: --prompt and --exec are mutually exclusive")
		os.Exit(1)
	}

	sockPath := resolveSocketPath(dataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: bothouse is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	body := map[string]any{
		"project":     project,
		"session_key": sessionKey,
		"delay":       fireTime,
		"prompt":      prompt,
		"exec":        execCmd,
		"description": desc,
		"mute":        mute,
	}
	if silent {
		body["silent"] = true
	}
	if sessionMode != "" {
		body["session_mode"] = sessionMode
	}
	if model != "" {
		body["model"] = model
	}
	if injectIfBusy {
		body["inject_if_busy"] = true
	}
	if handoff {
		body["handoff"] = true
	}
	if forward {
		body["forward"] = true
	}
	if guard {
		body["guard"] = true
	}
	if replyBoard > 0 {
		body["reply_board"] = replyBoard
	}
	// A timer for the caller's own session belongs to the workspace task the caller was started
	// for (as in send.go): the bridge delivers it where that task is when it comes due.
	if supplementBoard > 0 {
		body["supplement_board"] = supplementBoard
		body["task_handoff"] = supplementHandoff
	} else if h := strings.TrimSpace(os.Getenv("CC_HANDOFF")); h != "" && sessionKey == envSessionKey() {
		body["task_handoff"] = h
	}
	if timeoutMins != nil {
		body["timeout_mins"] = *timeoutMins
	}
	payload, _ := json.Marshal(body)

	resp, err := apiPost(sockPath, "/timer/add", payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "Error: %s\n", strings.TrimSpace(string(respBody)))
		os.Exit(1)
	}

	var result map[string]any
	if err := json.Unmarshal(respBody, &result); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid response: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Timer created: %s\n", result["id"])
	fmt.Printf("Fires at: %s\n", result["scheduled_at"])
	if execCmd != "" {
		fmt.Printf("Command: %s\n", result["exec"])
	} else {
		fmt.Printf("Prompt: %s\n", result["prompt"])
	}
}

func runTimerList(args []string) {
	var project, dataDir string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project", "-p":
			if i+1 < len(args) {
				i++
				project = args[i]
			}
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		}
	}

	if project == "" {
		project = os.Getenv("CC_PROJECT")
	}

	sockPath := resolveSocketPath(dataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: bothouse is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	url := "/timer/list"
	if project != "" {
		url += "?project=" + project
	}

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialBridge(ctx, sockPath)
			},
		},
	}

	resp, err := client.Get("http://unix" + url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "Error: %s\n", strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	var jobs []map[string]any
	if err := json.Unmarshal(body, &jobs); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid response: %v\n", err)
		os.Exit(1)
	}

	if len(jobs) == 0 {
		fmt.Println("No pending timers.")
		return
	}

	fmt.Printf("Pending timers (%d):\n\n", len(jobs))
	for _, j := range jobs {
		id, _ := j["id"].(string)
		scheduledAt, _ := j["scheduled_at"].(string)
		prompt, _ := j["prompt"].(string)
		execCmd, _ := j["exec"].(string)
		desc, _ := j["description"].(string)
		display := desc
		if display == "" {
			if execCmd != "" {
				display = execCmd
			} else {
				display = prompt
			}
			display = truncate(display, 63)
		}
		muteStr := ""
		if m, ok := j["mute"].(bool); ok && m {
			muteStr = " [mute]"
		}
		fmt.Printf("  ⏰ %s  %s  %s%s\n", id, scheduledAt, display, muteStr)
	}
}

func runTimerDel(args []string) {
	var dataDir string
	var id string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		case "--help", "-h", "-help":
			printTimerUsage()
			return
		default:
			id = args[i]
		}
	}

	if id == "" {
		fmt.Fprintln(os.Stderr, "Error: timer ID is required")
		os.Exit(1)
	}

	sockPath := resolveSocketPath(dataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: bothouse is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	payload, _ := json.Marshal(map[string]string{"id": id})
	resp, err := apiPost(sockPath, "/timer/del", payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "Error: %s\n", strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	fmt.Printf("Timer %s cancelled.\n", id)
}

func runTimerInfo(args []string) {
	var dataDir, id string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		default:
			id = args[i]
		}
	}

	if id == "" {
		fmt.Fprintln(os.Stderr, "Error: timer ID is required")
		fmt.Fprintln(os.Stderr, "Usage: bothouse timer info <id>")
		os.Exit(1)
	}

	sockPath := resolveSocketPath(dataDir)
	if _, err := os.Stat(sockPath); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Error: bothouse is not running (socket not found: %s)\n", sockPath)
		os.Exit(1)
	}

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialBridge(ctx, sockPath)
			},
		},
	}

	resp, err := client.Get("http://unix/timer/info?id=" + id)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		fmt.Fprintf(os.Stderr, "Error: timer '%s' not found\n", id)
		os.Exit(1)
	}
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "Error: %s\n", strings.TrimSpace(string(body)))
		os.Exit(1)
	}

	var prettyJSON bytes.Buffer
	if err := json.Indent(&prettyJSON, body, "", "  "); err != nil {
		fmt.Fprintf(os.Stderr, "Error: invalid JSON response: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(prettyJSON.String())
}

func printTimerUsage() {
	fmt.Println(`Usage: bothouse timer <command> [options]

Commands:
  add       Create a one-shot timer
  list      List pending timers
  routes    Get or replace independent timer routes (local admin)
  info <id> Show detailed info of a timer
  del <id>  Cancel a timer

Run 'bothouse timer <command> --help' for details.`)
}

func printTimerAddUsage() {
	fmt.Println(`Usage: bothouse timer add [options] <delay> <prompt>

Create a one-shot timer (fires once after the specified delay).

Options:
  -p, --project <name>       Target project (auto-detected from CC_PROJECT env)
  -s, --session-key <key>    Target session (auto-detected from CC_SESSION_KEY env)
  -d, --delay <duration>     Delay from now (e.g. 30m, 2h, 1h30m)
  -a, --at <time>            Absolute ISO time (e.g. 2026-05-16T09:00, local timezone)
      --prompt <text>        Task prompt (runs through agent)
      --exec <command>       Shell command (runs directly, mutually exclusive with --prompt)
      --desc <text>          Short description
      --session-mode <mode>  reuse (default) or new-per-run
      --model <id>           Model this run starts on, whatever the chat is on (needs --session-mode new-per-run)
      --timeout-mins <n>     Max minutes to wait per run (0 = no limit; default 30)
      --mute                 Suppress all messages (start + result)
      --silent               Suppress timer start notification (result still sent)
      --inject-if-busy       If the session is mid-turn, add the prompt to that turn instead of queuing
      --handoff              Wake-up for a handed-over task (th give): the turn opens the automatic progress card
      --forward              One-shot notice the lead forwards into a workspace (th say): a delivery, not a status poll
      --guard                Task board's handback guard (board.py): wakes the lead once if a workspace is late
      --reply-board <id>     The turn's posts report on task-board item <id>: a reply to them reaches that work
      --data-dir <path>      Data directory (default: ~/.bothouse)
  -h, --help                 Show this help

Examples:
  bothouse timer add --delay 2h --prompt "Check PR status"
  bothouse timer add --delay 30m --exec "df -h" --desc "Disk check"
  bothouse timer add --at "2026-05-16T09:00" --prompt "Morning standup reminder"
  bothouse timer add 2h Check PR status`)
}
