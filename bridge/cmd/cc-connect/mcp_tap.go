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
	const usage = "Usage: bothouse mcp-tap   (started by the agent CLI as an MCP server; no arguments)"
	if len(args) > 0 {
		if args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
			fmt.Println(usage)
			return
		}
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sock := resolveSocketPath("")
	project := strings.TrimSpace(os.Getenv("CC_PROJECT"))
	sessionKey := envSessionKey()
	call := func(ctx context.Context, tool string, args json.RawMessage) (string, error) {
		return mcpTapCall(ctx, sock, core.TapRequest{Project: project, SessionKey: sessionKey, Tool: tool, Args: args})
	}
	if err := scope.Serve(ctx, os.Stdin, os.Stdout, call); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "mcp-tap:", err)
		os.Exit(1)
	}
}

// mcpTapCall sends one tool call to the bridge and waits for its answer. The wait has no time
// limit of its own: the bridge may be asking the user for approval. It ends with ctx.
func mcpTapCall(ctx context.Context, sock string, req core.TapRequest) (string, error) {
	if req.SessionKey == "" {
		return "", fmt.Errorf("no session: CC_SESSION_KEY is not set in this MCP server's environment")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("mcp-tap: encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/tap", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("mcp-tap: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialBridge(ctx, sock) },
	}}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("mcp-tap: bridge unreachable (%s): %w", sock, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("mcp-tap: bridge: %s", strings.TrimSpace(string(data)))
	}
	var res core.TapResponse
	if err := json.Unmarshal(data, &res); err != nil {
		return "", fmt.Errorf("mcp-tap: decode bridge answer: %w", err)
	}
	if res.IsError {
		return "", errors.New(res.Text)
	}
	return res.Text, nil
}
