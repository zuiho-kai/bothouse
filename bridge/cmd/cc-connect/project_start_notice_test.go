package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestSkipProjectReason(t *testing.T) {
	if got := skipProjectReason(fmt.Errorf("%w: agent CLI claude not found", errSkipProject)); got != "agent CLI claude not found" {
		t.Fatalf("wrapped errSkipProject reason = %q", got)
	}
	if got := skipProjectReason(errSkipProject); got != "multi-workspace base_dir could not be created" {
		t.Fatalf("bare errSkipProject reason = %q", got)
	}
}

func TestHotLoad_CLINotFoundPreservesReasonAndDoesNotNotifyDisabledProject(t *testing.T) {
	core.ClearProjectStartFailures()
	t.Cleanup(core.ClearProjectStartFailures)

	rt := newProjectRuntime("unused.toml", rootCLIOptions{})
	rt.setReady(true)
	rt.loadConfig = func(string) (*config.Config, error) {
		return &config.Config{
			Projects: []config.ProjectConfig{
				{
					Name:      "maomao",
					Agent:     config.AgentConfig{Type: "claudecode"},
					Platforms: []config.PlatformConfig{{Type: "discord"}},
				},
				{
					Name:      "paused-role",
					Agent:     config.AgentConfig{Type: "claudecode"},
					Platforms: []config.PlatformConfig{{Type: "discord", Disabled: true}},
				},
			},
		}, nil
	}
	rt.build = func(_ *config.Config, _ string, _ rootCLIOptions, proj config.ProjectConfig) (builtProject, error) {
		return builtProject{}, fmt.Errorf("%w: %v", errSkipProject, errors.New("agent CLI claude not found"))
	}

	res := rt.HotLoad()
	if got := res.Failed["maomao"]; !strings.Contains(got, "agent CLI claude not found") {
		t.Fatalf("HotLoad failed reason for maomao = %q, want CLI not found reason", got)
	}
	if _, exists := res.Failed["paused-role"]; exists {
		t.Fatalf("all-disabled project should not be reported as failed: %+v", res.Failed)
	}
}
