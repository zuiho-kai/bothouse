package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// 来源：MCP 2025-06-18 协议握手版本（与 scope/mcp.go mcpProtocolVersion 一致）。
	stdioMCPProtocolVersion = "2025-06-18"
	// 来源：复用 gate_proc.go gateStopWait 兜底等待时长，关闭 stdin 后给子进程宽限退出再强杀。
	stdioMCPDefaultCloseGrace = 3 * time.Second
)

// MCPContent is one content block returned by a stdio MCP tool call.
type MCPContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// MCPToolResult is the decoded response from a stdio MCP tools/call invocation.
type MCPToolResult struct {
	Content           []MCPContent   `json:"content"`
	StructuredContent map[string]any `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError,omitempty"`
	Text              string         `json:"-"`
}

type stdioMCPConfig struct {
	Label         string
	Bin           string
	Args          []string
	Env           []string
	HideWindow    bool
	InitTimeout   time.Duration
	CloseGrace    time.Duration
	ClientVersion string
}

type stdioRPCResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// stdioMCPClient holds one persistent newline-delimited JSON-RPC stdio session with an MCP server.
type stdioMCPClient struct {
	label      string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	closeGrace time.Duration
	writeMu    sync.Mutex
	pendingMu  sync.Mutex
	pending    map[int64]chan stdioRPCResponse
	nextID     atomic.Int64
	done       chan struct{}
	exited     chan struct{}
	closeOnce  sync.Once
}

func startStdioMCPClient(ctx context.Context, cfg stdioMCPConfig) (*stdioMCPClient, error) {
	label := cfg.Label
	if label == "" {
		label = "mcp"
	}
	grace := cfg.CloseGrace
	if grace <= 0 {
		grace = stdioMCPDefaultCloseGrace
	}
	clientVer := cfg.ClientVersion
	if clientVer == "" {
		clientVer = CurrentVersion
	}

	cmd := exec.Command(cfg.Bin, cfg.Args...)
	if len(cfg.Env) > 0 {
		cmd.Env = cfg.Env
	}
	if cfg.HideWindow {
		hideWindow(cmd)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start %s: %w", label, err)
	}

	c := &stdioMCPClient{
		label:      label,
		cmd:        cmd,
		stdin:      stdin,
		closeGrace: grace,
		pending:    make(map[int64]chan stdioRPCResponse),
		done:       make(chan struct{}),
		exited:     make(chan struct{}),
	}
	go c.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		close(c.exited)
		c.failPending()
	}()

	initCtx := ctx
	var cancel context.CancelFunc
	if cfg.InitTimeout > 0 {
		initCtx, cancel = context.WithTimeout(ctx, cfg.InitTimeout)
		defer cancel()
	}
	if _, err := c.rpc(initCtx, "initialize", map[string]any{
		"protocolVersion": stdioMCPProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "bothouse", "version": clientVer},
	}); err != nil {
		c.close()
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return nil, fmt.Errorf("%s initialize: %w: %s", label, err, msg)
		}
		return nil, fmt.Errorf("%s initialize: %w", label, err)
	}
	_ = c.notify("notifications/initialized")
	return c, nil
}

func (c *stdioMCPClient) alive() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	case <-c.exited:
		return false
	default:
		return true
	}
}

func (c *stdioMCPClient) failPending() {
	c.pendingMu.Lock()
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()
}

func (c *stdioMCPClient) close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() {
		close(c.done)
		c.writeMu.Lock()
		_ = c.stdin.Close()
		c.writeMu.Unlock()
		select {
		case <-c.exited:
		case <-time.After(c.closeGrace):
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			<-c.exited
		}
		c.failPending()
	})
}

func (c *stdioMCPClient) readLoop(r io.Reader) {
	defer c.failPending()
	rd := bufio.NewReader(r)
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var resp stdioRPCResponse
				if json.Unmarshal(trimmed, &resp) == nil && len(resp.ID) > 0 {
					var id int64
					if json.Unmarshal(resp.ID, &id) == nil {
						c.pendingMu.Lock()
						ch := c.pending[id]
						delete(c.pending, id)
						c.pendingMu.Unlock()
						if ch != nil {
							ch <- resp
						}
					}
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *stdioMCPClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

func (c *stdioMCPClient) notify(method string) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	})
}

func (c *stdioMCPClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan stdioRPCResponse, 1)
	c.pendingMu.Lock()
	if !c.alive() {
		c.pendingMu.Unlock()
		return nil, fmt.Errorf("%s connection closed", c.label)
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	if err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%s exited before answering", c.label)
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("%s error (%d): %s", c.label, resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	case <-c.done:
		return nil, fmt.Errorf("%s connection closed", c.label)
	case <-c.exited:
		return nil, fmt.Errorf("%s exited", c.label)
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *stdioMCPClient) callTool(ctx context.Context, tool string, args any) (MCPToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.rpc(ctx, "tools/call", map[string]any{
		"name":      tool,
		"arguments": args,
	})
	if err != nil {
		return MCPToolResult{}, err
	}
	var res MCPToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return MCPToolResult{}, fmt.Errorf("decode %s tool result: %w", c.label, err)
	}
	var texts []string
	for _, block := range res.Content {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			texts = append(texts, block.Text)
		}
	}
	res.Text = strings.Join(texts, "\n")
	return res, nil
}
