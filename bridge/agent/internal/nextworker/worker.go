// Package nextworker constructs fresh, restricted agents for confirmed Next orders.
package nextworker

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/chenhg5/cc-connect/core"
)

type Source interface {
	core.Agent
	core.WorkspaceAgentOptionSnapshotter
	core.ProviderSwitcher
	GetRunAsUser() string
	GetMode() string
}

func Names(a Source, binary string) []string {
	level := core.AccessLevelOfMode(a.GetMode())
	if a.GetRunAsUser() != "" || (level != core.AccessFull && level != core.AccessEdit) {
		return nil
	}
	if _, err := exec.LookPath(binary); err != nil {
		return nil
	}
	names := []string{a.Name()}
	other, cmd := "codex", "codex"
	if a.Name() == "codex" {
		other, cmd = "claudecode", "claude"
	}
	if _, err := exec.LookPath(cmd); err == nil && slices.Contains(core.ListRegisteredAgents(), other) {
		names = append(names, other)
	}
	return names
}

func New(a Source, available []string, name, dir string, review bool) (core.Agent, error) {
	if !slices.Contains(available, name) {
		return nil, fmt.Errorf("next: %q unavailable or not authorized for development", name)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("next: need an absolute worker directory")
	}
	opts := map[string]any{"work_dir": dir, "next_worker": true}
	if name == a.Name() {
		// Never inherit command switches, additional folders, hooks, tools, or a live session.
		snapshot := a.WorkspaceAgentOptions()
		for _, key := range []string{"model", "reasoning_effort", "env", "account_home", "codex_home", "router_url", "router_api_key", "disallowed_tools"} {
			if v, ok := snapshot[key]; ok {
				opts[key] = v
			}
		}
		binary, _ := core.ParseCmdOpts(snapshot, map[string]string{"codex": "codex", "claudecode": "claude"}[name])
		opts["cmd"] = []any{binary}
	}
	if name == "codex" {
		opts["mode"] = "full-auto"
		if review {
			opts["mode"] = "suggest"
		}
	} else {
		opts["mode"] = "acceptEdits"
		if review {
			opts["mode"] = "dontAsk"
		}
	}
	agent, err := core.CreateAgent(name, opts)
	if err != nil {
		return nil, err
	}
	if name == a.Name() {
		if p := a.GetActiveProvider(); p != nil {
			ps := agent.(core.ProviderSwitcher)
			ps.SetProviders([]core.ProviderConfig{*p})
			ps.SetActiveProvider(p.Name)
		}
	}
	return agent, nil
}
