package codex

import (
	"fmt"

	"github.com/chenhg5/cc-connect/agent/internal/nextworker"
	"github.com/chenhg5/cc-connect/core"
)

func (a *Agent) NextWorkerNames() []string {
	// Custom app-server permission profiles cannot be mapped to exec's sandboxes.
	if a.permissionProfile != "" || a.nextWorker {
		return nil
	}
	return nextworker.Names(a, a.cmd)
}

func (a *Agent) NewNextWorker(name, dir string, review bool) (core.Agent, error) {
	return nextworker.New(a, a.NextWorkerNames(), name, dir, review)
}

// Keep provider settings process-local. Never replace the account's auth.json
// or config.toml when a background job starts.
func nextExecArgs(provider, baseURL, wire string, headers map[string]string) ([]string, error) {
	args := []string{"--ephemeral", "--ignore-user-config", "--no-subagents", "--disable", "plugins", "--disable", "goals"}
	if provider != "" {
		if len(headers) > 0 {
			return nil, fmt.Errorf("codex: cannot pass private provider headers to isolated exec")
		}
		args = append(args, "-c", `model_providers.next.name="next"`, "-c", `model_providers.next.env_key="OPENAI_API_KEY"`, "-c", fmt.Sprintf("model_providers.next.base_url=%q", baseURL))
		if wire != "" {
			args = append(args, "-c", fmt.Sprintf("model_providers.next.wire_api=%q", wire))
		}
	}
	return args, nil
}
