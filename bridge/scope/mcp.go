package scope

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

// ProbeTool is the bridge's probe tool: it reports who is calling (project, session, channel) and
// the folder rules the bridge holds for that session.
const ProbeTool = core.TapProbeTool

// Tool is one tool the bridge's MCP server lists.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Tools are the tools the bridge's MCP server lists in the current process mode.
func Tools() []Tool {
	return ToolsFor("", core.IsDesktop())
}

// ToolsFor returns the tools listed to cli under desktop mode.
func ToolsFor(cli string, desktop bool) []Tool {
	var out []Tool
	for _, t := range core.TapToolsFor(cli, desktop) {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, Tool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// HasTools reports whether the bridge has an available tool that is not a probe.
func HasTools() bool {
	return core.HasTapToolsFor("", core.IsDesktop())
}

// CallFunc runs one tool call and returns its text result. The caller (cmd/cc-connect/mcp_tap.go)
// sends the tool name and its arguments to the bridge, which records the call, asks for the user's
// approval when the tool needs it, and runs the tool (core/api_tap.go).
type CallFunc func(ctx context.Context, tool string, args json.RawMessage) (string, error)

// CallContentFunc runs one tool call and returns structured MCP content blocks.
type CallContentFunc func(ctx context.Context, tool string, args json.RawMessage) ([]core.TapContent, error)

// ServeOptions configures ServeWithOptions.
type ServeOptions struct {
	CLI         string
	Desktop     bool
	CallContent CallContentFunc
}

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
// Each tools/call runs on its own goroutine, so a call that waits for the user's approval does not
// hold up the next request; Serve returns after the calls in flight have answered.
func Serve(ctx context.Context, in io.Reader, out io.Writer, call CallFunc) error {
	return ServeWithOptions(ctx, in, out, ServeOptions{
		Desktop: core.IsDesktop(),
		CallContent: func(ctx context.Context, tool string, args json.RawMessage) ([]core.TapContent, error) {
			text, err := call(ctx, tool, args)
			if err != nil {
				return nil, err
			}
			return []core.TapContent{{Type: "text", Text: text}}, nil
		},
	})
}

// ServeWithOptions runs the MCP server over newline-delimited JSON-RPC with explicit CLI and
// desktop filtering and content-block responses.
func ServeWithOptions(ctx context.Context, in io.Reader, out io.Writer, opts ServeOptions) error {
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
	var calls sync.WaitGroup
	defer calls.Wait()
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
			if err := serveLine(ctx, line, opts, write, &calls); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
}

func serveLine(ctx context.Context, line []byte, opts ServeOptions, write func(rpcResponse) error, calls *sync.WaitGroup) error {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return write(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: rpcParseError, Message: "parse error"}})
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		return nil // notification
	}
	if req.Method == "tools/call" {
		calls.Add(1)
		go func() {
			defer calls.Done()
			result, rerr := handle(ctx, req, opts)
			_ = write(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr})
		}()
		return nil
	}
	result, rerr := handle(ctx, req, opts)
	return write(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr})
}

func handle(ctx context.Context, req rpcRequest, opts ServeOptions) (any, *rpcError) {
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
		return map[string]any{"tools": ToolsFor(opts.CLI, opts.Desktop)}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "invalid params: " + err.Error()}
		}
		if !knownToolFor(p.Name, opts.CLI, opts.Desktop) {
			return nil, &rpcError{Code: rpcInvalidParams, Message: "unknown tool: " + p.Name}
		}
		blocks, err := opts.CallContent(ctx, p.Name, p.Arguments)
		if err != nil {
			return toolResult(err.Error(), true), nil
		}
		return toolResultContent(blocks), nil
	default:
		return nil, &rpcError{Code: rpcMethodNotFound, Message: "method not found: " + req.Method}
	}
}

func knownToolFor(name, cli string, desktop bool) bool {
	for _, t := range ToolsFor(cli, desktop) {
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

func toolResultContent(blocks []core.TapContent) map[string]any {
	if len(blocks) == 0 {
		return toolResult("", false)
	}
	content := make([]any, 0, len(blocks))
	for _, b := range blocks {
		item := map[string]any{"type": b.Type}
		switch b.Type {
		case "text":
			item["text"] = b.Text
		case "image":
			item["data"] = b.Data
			item["mimeType"] = b.MimeType
		default:
			if b.Text != "" {
				item["text"] = b.Text
			}
		}
		content = append(content, item)
	}
	return map[string]any{
		"content": content,
		"isError": false,
	}
}
