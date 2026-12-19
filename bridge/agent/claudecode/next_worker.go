package claudecode

import (
	"encoding/json"

	"github.com/chenhg5/cc-connect/agent/internal/nextworker"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

func (a *Agent) NextWorkerNames() []string {
	if a.nextWorker || a.cmdArgsFlag != "" {
		return nil
	}
	return nextworker.Names(a, a.cmd)
}

func (a *Agent) NewNextWorker(name, dir string, review bool) (core.Agent, error) {
	return nextworker.New(a, a.NextWorkerNames(), name, dir, review)
}

// The author may edit only the working directory. A reviewer has no edit
// tools and can execute checks only where the OS can enforce the shell fence.
func nextClaudeArgs(dir string, review bool) []string {
	tools := "Read,Glob,Grep,Write,Edit"
	args := []string{"--print", "--restricted", "--safe-mode", "--strict-mcp-config", "--no-chrome", "--no-session-persistence"}
	if review {
		tools = "Read,Glob,Grep"
		if scope.ShellFence(agentName) {
			tools += ",Bash"
			settings, _ := json.Marshal(map[string]any{"sandbox": map[string]any{
				"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false,
				"filesystem": map[string]any{"denyWrite": []string{dir}},
				"network":    map[string]any{"allowedDomains": []string{}},
			}})
			args = append(args, "--settings", string(settings))
		}
	}
	if !review {
		args = append(args, "--settings", `{"permissions":{"blockWritesOutsideWorkingDirectories":true}}`)
	}
	return append(args, "--tools", tools)
}
