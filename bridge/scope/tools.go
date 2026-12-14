package scope

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

const (
	// ServerName is the MCP server name the bridge's tools appear under in every CLI.
	ServerName = "bothouse"
	// ServeArg is the bridge subcommand that runs the stdio MCP server (cmd/cc-connect/mcp_tap.go).
	ServeArg = "mcp-tap"
)

// callerEnv are the variables the bridge server needs from the session: who is calling
// (CC_PROJECT, CC_SESSION_KEY, core/role_env.go) and where the bridge socket is (CC_DATA_DIR).
var callerEnv = []string{"CC_PROJECT", "CC_SESSION_KEY", "CC_DATA_DIR"}

// executable is the bridge binary; a variable so tests can fix it.
var executable = os.Executable

// hasToolsFor is core.HasTapToolsFor; a variable so tests can fix it.
var hasToolsFor = core.HasTapToolsFor

// isDesktop reports whether the bridge runs inside a desktop app; a variable so tests can fix it.
var isDesktop = core.IsDesktop

// computerUse reports whether the bridge started the installed computer-use driver (#2989); a
// variable so tests can fix it.
var computerUse = core.ComputerUseEnabled

// MCPServer is one stdio MCP server a session mounts.
type MCPServer struct {
	Name    string
	Command string
	Args    []string
	// EnvVars are the session variables the server needs; each renderer passes them its CLI's way.
	EnvVars []string
}

// MCPServers returns the MCP servers a session mounts: the bridge's own server when the session
// runs in a channel folder or the bridge has a tool that is not a probe (HasTools). With only
// probe tools a session outside a channel folder mounts nothing and starts as it did before.
func MCPServers(sc Scope) []MCPServer {
	return MCPServersForCLI(sc, "")
}

// MCPServersForCLI is like MCPServers, gated for a specific CLI adapter (e.g. "codex",
// "claudecode", "acp"). CLIs with native support omit excluded tools and desktop-only tools are
// omitted when not running inside the desktop app.
func MCPServersForCLI(sc Scope, cli string) []MCPServer {
	desktop := isDesktop()
	if !sc.InChannel() && !hasToolsFor(cli, desktop) {
		return nil
	}
	bin, err := executable()
	if err != nil || bin == "" {
		slog.Warn("scope: bridge binary not found, bridge tools not mounted", "err", err)
		return nil
	}
	args := []string{ServeArg}
	if cli != "" {
		args = append(args, "--cli", cli)
	}
	if desktop {
		args = append(args, "--desktop")
		if computerUse() {
			args = append(args, "--computer")
		}
	}
	return []MCPServer{{
		Name:    ServerName,
		Command: bin,
		Args:    args,
		EnvVars: append([]string(nil), callerEnv...),
	}}
}

// envValue returns the last value of name in env (KEY=VALUE entries; later entries win, as in
// core.MergeEnv).
func envValue(env []string, name string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			val, found = v, true
		}
	}
	return val, found
}

// ClaudeArgs renders servers as one Claude Code --mcp-config flag (inline JSON). Values of the
// servers' EnvVars found in env are written into the config, so the server gets them whatever
// environment Claude Code gives its MCP children. Nil when there are no servers.
func ClaudeArgs(servers []MCPServer, env []string) []string {
	if len(servers) == 0 {
		return nil
	}
	type claudeServer struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env,omitempty"`
	}
	cfg := map[string]map[string]claudeServer{"mcpServers": {}}
	for _, s := range servers {
		cs := claudeServer{Command: s.Command, Args: s.Args}
		for _, name := range s.EnvVars {
			if v, ok := envValue(env, name); ok {
				if cs.Env == nil {
					cs.Env = map[string]string{}
				}
				cs.Env[name] = v
			}
		}
		cfg["mcpServers"][s.Name] = cs
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		slog.Warn("scope: render claude mcp config", "err", err)
		return nil
	}
	return []string{"--mcp-config", string(data)}
}

// CodexArgs renders servers as Codex `-c mcp_servers.<name>.*` overrides. Codex starts MCP servers
// with a reduced environment, so the servers' EnvVars are forwarded by name (env_vars). Nil when
// there are no servers.
//
// default_tools_approval_mode is "approve": the bridge asks for its own tools on the chat's
// permission card (core/api_tap.go), so Codex must not ask a second time. Outside its
// approve-all modes Codex asks the client through an MCP elicitation the bridge does not answer,
// which rejected every bridge tool call before it reached the bridge.
func CodexArgs(servers []MCPServer) []string {
	var args []string
	for _, s := range servers {
		prefix := "mcp_servers." + s.Name + "."
		args = append(args,
			"-c", prefix+"command="+tomlValue(s.Command),
			"-c", prefix+"args="+tomlValue(s.Args),
			"-c", prefix+"default_tools_approval_mode="+tomlValue("approve"),
		)
		if len(s.EnvVars) > 0 {
			args = append(args, "-c", prefix+"env_vars="+tomlValue(s.EnvVars))
		}
	}
	return args
}

// tomlValue writes a string or string list as a TOML value. JSON strings and arrays of strings
// are valid TOML basic strings and arrays.
func tomlValue(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `""`
	}
	return string(data)
}

// ACPServers renders servers as the ACP session/new and session/load "mcpServers" list. ACP passes
// env explicitly, so the values of the servers' EnvVars are taken from env. Never nil: ACP agents
// expect a list, not null.
func ACPServers(servers []MCPServer, env []string) []any {
	out := []any{}
	for _, s := range servers {
		vars := []any{}
		for _, name := range s.EnvVars {
			if v, ok := envValue(env, name); ok {
				vars = append(vars, map[string]any{"name": name, "value": v})
			}
		}
		args := s.Args
		if args == nil {
			args = []string{}
		}
		out = append(out, map[string]any{
			"name":    s.Name,
			"command": s.Command,
			"args":    args,
			"env":     vars,
		})
	}
	return out
}
