package main

import (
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
	if err := syncConfiguredGateTeam(cfg); err != nil {
		return nil, err
	}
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
	core.SetActiveGateSupervisor(gs)
	gs.Run(want)
	return gs, nil
}

func syncConfiguredGateTeam(cfg *config.Config) error {
	snapshot := core.WizardSnapshot{}
	fallback, fallbackCount := "", 0
	for _, p := range cfg.Projects {
		workDir, _ := p.Agent.Options["work_dir"].(string)
		snapshot.Projects = append(snapshot.Projects, core.WizardExistingProject{
			Name: p.Name, DisplayName: p.TeamName, AgentType: p.Agent.Type,
			WorkDir: workDir, Platforms: platformOptsByType(p.Platforms), GateURL: p.GateURL,
		})
		if _, _, primary := projectTeamStatus(cfg.DataDir, p); primary {
			fallback, fallbackCount = p.Name, fallbackCount+1
		}
	}
	if fallbackCount != 1 {
		fallback = ""
	}
	_, err := core.SyncGateTeam(cfg.DataDir, snapshot, fallback)
	return err
}
