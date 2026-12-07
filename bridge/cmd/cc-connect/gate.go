package main

import (
	"fmt"
	"path/filepath"

	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// The gate scripts bothouse releases into <data_dir>/gate and runs (core/gate_proc.go).
func init() {
	core.GateScriptFS = ccconnect.GateFiles
	core.StandingLimitsJSON = ccconnect.StandingLimitsJSON
}

// startGate starts the supervisor of the local gate; it runs the gate while some project's
// gate_url points at it or DSH-native members are set up (they have no project, so a config with
// only them runs in setup mode and starts the gate there too), and a wizard run in this process
// reloads it.
func startGate(cfg *config.Config) (*core.GateSupervisor, error) {
	core.SetLocalGatePort(cfg.Gate.Port)
	syncErr := syncConfiguredGateTeam(cfg)
	core.PersistGatePort = config.SetGatePort
	want := core.DSHRouteConfigured()
	for _, p := range cfg.Projects {
		if core.UsesLocalGate(p.GateURL) {
			want = true
		}
	}
	gs := core.NewGateSupervisor(cfg.DataDir)
	if sub := subWikiScript(cfg); sub != "" { // the role wikis' bots.json sits next to the user's sub-wiki.py
		gs.SetRoleWikiDir(filepath.Dir(sub))
	}
	gs.SetVectorURL(cfg.Gate.GateVectorURL())
	gs.SetRerankURL(cfg.Gate.GateRerankURL())
	gs.SetSources(cfg.Gate.GateSources())
	// #2447: the switches alone are enough: bothouse installs, downloads, starts and watches the model service
	base := cfg.Gate.VectorURL
	if base == "" {
		base = config.DefaultGateVectorURL
	}
	es := core.NewEmbedSupervisor(cfg.DataDir, base, cfg.Gate.Vector, cfg.Gate.Rerank)
	gs.SetEmbed(es)
	es.Run()
	core.SetActiveGateSupervisor(gs)
	// A broken roster stops routing, not unrelated projects or the repair wizard.
	// Keep the failure visible to both startup callers, and leave the file untouched.
	gs.Run(want && syncErr == nil)
	return gs, syncErr
}

func platformOptsByType(ps []config.PlatformConfig) map[string]map[string]any {
	out := make(map[string]map[string]any, len(ps))
	for _, p := range ps {
		out[p.Type] = p.Options
	}
	return out
}

func syncConfiguredGateTeam(cfg *config.Config) error {
	snapshot := core.WizardSnapshot{}
	fallback, fallbackCount := "", 0
	for _, p := range cfg.Projects {
		workDir, _ := p.Agent.Options["work_dir"].(string)
		_, displayName, primary := projectTeamStatus(cfg.DataDir, p)
		snapshot.Projects = append(snapshot.Projects, core.WizardExistingProject{
			Name: p.Name, DisplayName: displayName, AgentType: p.Agent.Type,
			WorkDir: workDir, Platforms: platformOptsByType(p.Platforms), GateURL: p.GateURL,
		})
		if primary {
			fallback, fallbackCount = p.Name, fallbackCount+1
		}
	}
	if fallbackCount != 1 {
		fallback = ""
	}
	_, err := core.SyncGateTeam(cfg.DataDir, snapshot, fallback)
	if err != nil {
		return fmt.Errorf("sync gate team %q: %w", filepath.Join(cfg.DataDir, "gate-team.json"), err)
	}
	return nil
}
