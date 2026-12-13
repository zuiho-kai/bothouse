package scope

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func fixedExecutable(t *testing.T) {
	t.Helper()
	old := executable
	executable = func() (string, error) { return "/opt/bh/bothouse", nil }
	t.Cleanup(func() { executable = old })
}

func TestFromOptions(t *testing.T) {
	sc := FromOptions(map[string]any{
		"work_dir":             " /w/proj ",
		"mode":                 "auto-edit",
		core.OptChannelRoleDir: "/roles/a",
		core.OptChannelAddDirs: []any{"/w/extra", "rel", "/w/extra"},
	})
	if sc.WorkDir != "/w/proj" || sc.Mode != "auto-edit" || sc.RoleDir != "/roles/a" {
		t.Fatalf("scope = %+v", sc)
	}
	if len(sc.AddDirs) != 1 || sc.AddDirs[0] != "/w/extra" {
		t.Fatalf("add dirs = %v", sc.AddDirs)
	}
	if !sc.InChannel() {
		t.Fatal("channel-folder scope should be InChannel")
	}
	if FromOptions(map[string]any{"work_dir": "/w"}).InChannel() {
		t.Fatal("a role in its own directory is not in a channel")
	}
}

func TestMCPServersOnlyInChannel(t *testing.T) {
	fixedExecutable(t)
	if got := MCPServers(Scope{WorkDir: "/w"}); got != nil {
		t.Fatalf("no channel folder and video_read off: got %v, want nil", got)
	}
	got := MCPServers(Scope{WorkDir: "/w", RoleDir: "/roles/a"})
	if len(got) != 1 || got[0].Name != ServerName || got[0].Command != "/opt/bh/bothouse" || got[0].Args[0] != ServeArg {
		t.Fatalf("servers = %+v", got)
	}
}

func TestMCPServersOutsideChannelWithVideoReadEnabled(t *testing.T) {
	fixedExecutable(t)
	core.SetVideoReadEnabled(true)
	t.Cleanup(func() { core.SetVideoReadEnabled(false) })
	got := MCPServers(Scope{WorkDir: "/w"})
	if len(got) != 1 || got[0].Name != ServerName {
		t.Fatalf("video_read enabled outside channel folder: servers = %+v", got)
	}
	core.SetVideoReadEnabled(false)
	if got := MCPServers(Scope{WorkDir: "/w"}); got != nil {
		t.Fatalf("video_read disabled again: got %v, want nil", got)
	}
}

func TestMCPServersOutsideChannelWithRealTool(t *testing.T) {
	fixedExecutable(t)
	old := hasToolsFor
	hasToolsFor = func(string) bool { return true }
	t.Cleanup(func() { hasToolsFor = old })
	got := MCPServers(Scope{WorkDir: "/w"})
	if len(got) != 1 || got[0].Name != ServerName {
		t.Fatalf("no channel folder, a tool that is not a probe: servers = %+v", got)
	}
}

func TestRenderersEmpty(t *testing.T) {
	if ClaudeArgs(nil, nil) != nil || CodexArgs(nil) != nil {
		t.Fatal("no servers must render no flags")
	}
	acp := ACPServers(nil, nil)
	if acp == nil || len(acp) != 0 {
		t.Fatalf("acp = %#v, want empty non-nil", acp)
	}
	data, _ := json.Marshal(map[string]any{"mcpServers": acp})
	if string(data) != `{"mcpServers":[]}` {
		t.Fatalf("acp json = %s", data)
	}
}

func TestRenderers(t *testing.T) {
	fixedExecutable(t)
	servers := MCPServers(Scope{RoleDir: "/roles/a"})
	env := []string{"CC_PROJECT=old", "CC_PROJECT=p1", "CC_SESSION_KEY=discord:c1:u1", "OTHER=x"}

	claude := ClaudeArgs(servers, env)
	if len(claude) != 2 || claude[0] != "--mcp-config" {
		t.Fatalf("claude args = %v", claude)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(claude[1]), &cfg); err != nil {
		t.Fatal(err)
	}
	s := cfg.MCPServers[ServerName]
	if s.Command != "/opt/bh/bothouse" || s.Args[0] != ServeArg || s.Env["CC_PROJECT"] != "p1" || s.Env["CC_SESSION_KEY"] != "discord:c1:u1" {
		t.Fatalf("claude server = %+v", s)
	}
	if _, ok := s.Env["OTHER"]; ok {
		t.Fatal("unrelated env leaked into the config")
	}

	codex := strings.Join(CodexArgs(servers), " ")
	for _, want := range []string{
		`-c mcp_servers.bothouse.command="/opt/bh/bothouse"`,
		`-c mcp_servers.bothouse.args=["mcp-tap"]`,
		`-c mcp_servers.bothouse.env_vars=["CC_PROJECT","CC_SESSION_KEY","CC_DATA_DIR"]`,
		`-c mcp_servers.bothouse.default_tools_approval_mode="approve"`,
	} {
		if !strings.Contains(codex, want) {
			t.Fatalf("codex args %q missing %q", codex, want)
		}
	}

	acp := ACPServers(servers, env)
	data, _ := json.Marshal(acp)
	if !strings.Contains(string(data), `"name":"bothouse"`) || !strings.Contains(string(data), `{"name":"CC_PROJECT","value":"p1"}`) {
		t.Fatalf("acp = %s", data)
	}
}

func TestServe(t *testing.T) {
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"bothouse_whoami","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":"x","method":"bogus"}`,
	}, "\n") + "\n"
	var calls []string
	call := func(_ context.Context, tool string, _ json.RawMessage) (string, error) {
		calls = append(calls, tool)
		return "project=p1", nil
	}
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(in), &out, call); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("got %d responses (notification must get none):\n%s", len(lines), out.String())
	}
	// A tools/call answers on its own goroutine, so responses are matched by id, not by position.
	for id, want := range map[string]string{
		`"id":1`:   `"protocolVersion":"2025-03-26"`,
		`"id":2`:   `"name":"bothouse_whoami"`,
		`"id":3`:   `"text":"project=p1"`,
		`"id":4`:   `"code":-32602`,
		`"id":"x"`: `"code":-32601`,
	} {
		found := false
		for _, line := range lines {
			if strings.Contains(line, id+",") || strings.Contains(line, id+"}") {
				found = strings.Contains(line, want)
			}
		}
		if !found {
			t.Fatalf("response %s: want %s in\n%s", id, want, out.String())
		}
	}
	if len(calls) != 1 || calls[0] != ProbeTool {
		t.Fatalf("calls = %v", calls)
	}
}

func TestServeToolError(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"bothouse_whoami"}}` + "\n"
	var out bytes.Buffer
	call := func(context.Context, string, json.RawMessage) (string, error) { return "", errors.New("bridge down") }
	if err := Serve(context.Background(), strings.NewReader(in), &out, call); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"isError":true`) || !strings.Contains(out.String(), "bridge down") {
		t.Fatalf("out = %s", out.String())
	}
}

func TestServeWithList_DispatchesDynamicTool(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"dynamic_tool","arguments":{}}}` + "\n"
	var out bytes.Buffer
	call := func(_ context.Context, tool string, _ json.RawMessage) (string, error) {
		return "called:" + tool, nil
	}
	list := func(context.Context) ([]Tool, error) {
		return []Tool{{Name: "dynamic_tool"}}, nil
	}
	if err := ServeWithList(context.Background(), strings.NewReader(in), &out, call, list); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"text":"called:dynamic_tool"`) {
		t.Fatalf("out = %s", out.String())
	}
}
