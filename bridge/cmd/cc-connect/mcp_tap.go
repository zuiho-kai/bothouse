package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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
// records it (core/api_tap.go). stdout carries the protocol only.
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
	call := func(ctx context.Context, tool string, _ json.RawMessage) (string, error) {
		return mcpTapCall(sock, core.TapRequest{Project: project, SessionKey: sessionKey, Tool: tool})
	}
	if err := scope.Serve(ctx, os.Stdin, os.Stdout, call); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "mcp-tap:", err)
		os.Exit(1)
	}
}

func mcpTapCall(sock string, req core.TapRequest) (string, error) {
	if req.SessionKey == "" {
		return "", fmt.Errorf("no session: CC_SESSION_KEY is not set in this MCP server's environment")
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("mcp-tap: encode request: %w", err)
	}
	resp, err := apiPost(sock, "/tap", body)
	if err != nil {
		return "", fmt.Errorf("mcp-tap: bridge unreachable (%s): %w", sock, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("mcp-tap: bridge: %s", strings.TrimSpace(string(data)))
	}
	var res core.TapResult
	if err := json.Unmarshal(data, &res); err != nil {
		return "", fmt.Errorf("mcp-tap: decode bridge answer: %w", err)
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	return string(out), nil
}
