package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

// runMCPTap is `bothouse mcp-tap`: the bridge's stdio MCP server, started by the CLIs that mount it
// (scope.MCPServers). It takes no arguments; the calling session comes from CC_PROJECT and
// CC_SESSION_KEY (core/role_env.go), and every tool call goes to the bridge's /tap route, which
// records and runs it (core/api_tap.go). stdout carries the protocol only.
func runMCPTap(args []string) {
	const usage = "Usage: bothouse mcp-tap [--cli <name>] [--desktop]   (started by the agent CLI as an MCP server)"
	cli, desktop, showHelp, err := parseMCPTapArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}
	if showHelp {
		fmt.Println(usage)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sock := resolveSocketPath("")
	project := strings.TrimSpace(os.Getenv("CC_PROJECT"))
	sessionKey := envSessionKey()
	opts := scope.ServeOptions{
		CLI:     cli,
		Desktop: desktop,
		CallContent: func(ctx context.Context, tool string, args json.RawMessage) ([]core.TapContent, error) {
			return mcpTapCallContent(ctx, sock, core.TapRequest{Project: project, SessionKey: sessionKey, Tool: tool, Args: args})
		},
	}
	if err := scope.ServeWithOptions(ctx, os.Stdin, os.Stdout, opts); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "mcp-tap:", err)
		os.Exit(1)
	}
}

func parseMCPTapArgs(args []string) (cli string, desktop, showHelp bool, err error) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-h", "--help", "help":
			return "", false, true, nil
		case "--desktop":
			desktop = true
		case "--no-desktop":
			desktop = false
		case "--computer":
			// the bridge started the installed computer-use driver (#2989); internal mount arg
			core.SetComputerUseEnabled(true)
		case "--cli":
			if i+1 >= len(args) {
				return "", false, false, errors.New("missing --cli value")
			}
			i++
			cli = strings.TrimSpace(args[i])
		default:
			if strings.HasPrefix(args[i], "--cli=") {
				cli = strings.TrimSpace(strings.TrimPrefix(args[i], "--cli="))
			} else {
				return "", false, false, fmt.Errorf("unknown argument: %s", args[i])
			}
		}
	}
	return cli, desktop, false, nil
}

// mcpTapCall sends one tool call to the bridge and waits for its answer. The wait has no time
// limit of its own: the bridge may be asking the user for approval. It ends with ctx.
func mcpTapCall(ctx context.Context, sock string, req core.TapRequest) (string, error) {
	blocks, err := mcpTapCallContent(ctx, sock, req)
	if err != nil {
		return "", err
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			texts = append(texts, b.Text)
		}
	}
	return strings.Join(texts, "\n"), nil
}

func mcpTapCallContent(ctx context.Context, sock string, req core.TapRequest) ([]core.TapContent, error) {
	if req.SessionKey == "" {
		return nil, fmt.Errorf("no session: CC_SESSION_KEY is not set in this MCP server's environment")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("mcp-tap: encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/tap", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("mcp-tap: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialBridge(ctx, sock) },
	}}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("mcp-tap: bridge unreachable (%s): %w", sock, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcp-tap: bridge: %s", strings.TrimSpace(string(data)))
	}
	var res core.TapResponse
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("mcp-tap: decode bridge answer: %w", err)
	}
	if res.IsError {
		return nil, errors.New(res.Text)
	}
	if len(res.Content) > 0 {
		return res.Content, nil
	}
	return []core.TapContent{{Type: "text", Text: res.Text}}, nil
}
