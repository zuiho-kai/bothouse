package scope

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// ProbeTool is the one bridge tool so far: it reports who is calling (project, session,
// channel) and the folder rules the bridge holds for that session.
const ProbeTool = "bothouse_whoami"

// Tool is one tool the bridge's MCP server lists.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Tools are the tools the bridge's MCP server lists.
var Tools = []Tool{{
	Name:        ProbeTool,
	Description: "Show which bothouse project, session and channel this session belongs to, and the folders the bridge has set for it.",
	InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
}}

// CallFunc runs one tool call and returns its text result. The caller (cmd/cc-connect/mcp_tap.go)
// sends it to the bridge, which records every call with its project and channel (core/api_tap.go).
// A tool that needs the user's approval goes through the engine's existing permission flow
// (core/engine_permission.go); this package adds no approval of its own.
type CallFunc func(ctx context.Context, tool string, args json.RawMessage) (string, error)

// mcpProtocolVersion is answered when the client names none (MCP spec revision 2025-06-18);
// otherwise the client's version is echoed.
const mcpProtocolVersion = "2025-06-18"

// JSON-RPC 2.0 error codes.
const (
	rpcParseError     = -32700 // JSON-RPC 2.0 spec section 5.1
	rpcMethodNotFound = -32601 // JSON-RPC 2.0 spec section 5.1
	rpcInvalidParams  = -32602 // JSON-RPC 2.0 spec section 5.1
)

type rpcRequest struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve runs the MCP server over newline-delimited JSON-RPC (the MCP stdio transport) until in
// ends or ctx is done. Notifications get no answer; unknown methods get a method-not-found error.
func Serve(ctx context.Context, in io.Reader, out io.Writer, call CallFunc) error {
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	write := func(r rpcResponse) error {
		mu.Lock()
		defer mu.Unlock()
		if err := enc.Encode(r); err != nil {
			return fmt.Errorf("scope: write mcp response: %w", err)
		}
		return nil
	}
	rd := bufio.NewReader(in)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, readErr := rd.ReadBytes('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("scope: read mcp request: %w", readErr)
		}
		if line = bytes.TrimSpace(line); len(line) > 0 {
			if err := serveLine(ctx, line, call, write); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
}

func serveLine(ctx context.Context, line []byte, call CallFunc, write func(rpcResponse) error) error {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return write(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: rpcParseError, Message: "parse error"}})
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil // notification
	}
	result, rerr := handle(ctx, req, call)
	return write(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr})
}

func handle(ctx context.Context, req rpcRequest, call CallFunc) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		version := mcpProtocolVersion
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.ProtocolVersion != "" {
			version = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": ServerName, "version": "1"},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": Tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "invalid params: " + err.Error()}
		}
		if !knownTool(p.Name) {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown tool: " + p.Name}
		}
		text, err := call(ctx, p.Name, p.Arguments)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResult(text, false), nil
	default:
		return nil, &rpcError{Code: rpcMethodNotFound, Message: "method not found: " + req.Method}
	}
}

func knownTool(name string) bool {
	for _, t := range Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isError,
	}
}
