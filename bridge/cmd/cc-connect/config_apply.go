package main

// `bothouse config check` / `bothouse config apply` (#2349): the one way a changed config reaches the
// running bridge. Bridge code goes through review, an isolated bridge and tests before it runs; the
// live config.toml went through nothing — 12-04 19:18 an env line was hand-added and the bridge
// restarted on it, every Claude session of one role answered "Not logged in" for 14 minutes. Here a
// candidate config must load, and every role whose agent settings it changes must answer one real
// turn built exactly as the bridge builds it (same agent type, options, env, providers) before the
// file is swapped in. Direct edits of the live file are refused by the agent hooks (live_config.py).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// canaryPrompt asks for a fixed one-word answer so the turn is short.
const canaryPrompt = "This is an automated bridge self-check. Reply with exactly: OK"

func runConfigCheck(args []string) {
	fs := flag.NewFlagSet("config check", flag.ExitOnError)
	configPath := fs.String("config", "", "config to check (default: the live config)")
	all := fs.Bool("all", false, "probe every role, not only the ones whose agent settings differ from the live config")
	timeout := fs.Duration("timeout", 3*time.Minute, "per-role probe timeout") // 来源：agy/dsh 冷启动实测要 1 分钟以上
	_ = fs.Parse(args)
	live := resolveConfigPath("")
	path := live
	if *configPath != "" {
		path = *configPath
	}
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	if err := checkCandidateConfig(path, live, *all, *timeout); err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
}

func runConfigApply(args []string) {
	fs := flag.NewFlagSet("config apply", flag.ExitOnError)
	all := fs.Bool("all", false, "probe every role, not only the changed ones")
	timeout := fs.Duration("timeout", 3*time.Minute, "per-role probe timeout") // 来源：同 config check
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "Usage: bothouse config apply [--all] <new config.toml>")
		os.Exit(2)
	}
	cand, live := fs.Arg(0), resolveConfigPath("")
	if same, _ := sameFile(cand, live); same {
		fmt.Fprintln(os.Stderr, "❌ give a copy: cp the live config, edit the copy, then apply the copy")
		os.Exit(2)
	}
	if err := checkCandidateConfig(cand, live, *all, *timeout); err != nil {
		fmt.Fprintf(os.Stderr, "❌ not applied, the live config is unchanged: %v\n", err)
		os.Exit(1)
	}
	data, err := os.ReadFile(cand)
	if err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
	backup := live + ".bak-apply-" + time.Now().Format("20060102-150405")
	if old, err := os.ReadFile(live); err == nil {
		if err := os.WriteFile(backup, old, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "❌ cannot back up the live config: %v\n", err)
			os.Exit(1)
		}
	}
	if err := core.AtomicWriteFile(live, data, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "❌ %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ applied to %s (old copy %s). It takes effect at the next bridge restart.\n", live, backup)
}

// checkCandidateConfig loads path and probes the roles whose agent settings differ from live (all with all).
func checkCandidateConfig(path, live string, all bool, timeout time.Duration) error {
	cand, err := config.Load(path)
	if err != nil {
		return fmt.Errorf("config does not load: %w", err)
	}
	// Compare with the config the roles last answered on (the bridge records it, core/line_health.go),
	// else with the live file: a hand edit that slipped past apply is still probed before a restart.
	base := live
	if _, err := os.Stat(live + ".last-good"); err == nil {
		base = live + ".last-good"
	}
	var cur *config.Config
	if !all {
		if cur, err = config.Load(base); err != nil {
			fmt.Printf("%s does not load (%v): probing every role\n", base, err)
			cur = nil
		}
	}
	var todo []config.ProjectConfig
	for _, proj := range cand.Projects {
		if len(proj.ActivePlatforms()) == 0 || (!all && cur != nil && sameAgentSettings(cur, proj)) {
			continue
		}
		todo = append(todo, proj)
	}
	// Roles are probed side by side: a deploy probes all of them and cold starts take up to a minute each.
	errs := make([]error, len(todo))
	var wg sync.WaitGroup
	for i, proj := range todo {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = probeRole(cand, proj, timeout) }()
	}
	wg.Wait()
	probed, failed := len(todo), []string{}
	for i, proj := range todo {
		if errs[i] != nil {
			// one line per role: callers grep this output by line
			msg := strings.Join(strings.Fields(errs[i].Error()), " ")
			fmt.Printf("probe %s (%s): FAIL: %s\n", proj.Name, proj.Agent.Type, msg)
			failed = append(failed, proj.Name+": "+msg)
			continue
		}
		fmt.Printf("probe %s (%s): ok\n", proj.Name, proj.Agent.Type)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d roles cannot answer with this config:\n  %s", len(failed), probed, strings.Join(failed, "\n  "))
	}
	if probed == 0 {
		fmt.Println("config loads; no role's agent settings changed, nothing to probe")
	} else {
		fmt.Printf("config loads; %d role(s) answered\n", probed)
	}
	return nil
}

// sameAgentSettings: proj's agent block and run-as settings equal those of the same-named project in cur.
// A block that does not encode (TOML allows inf and nan, JSON does not) is not known to be the same.
func sameAgentSettings(cur *config.Config, proj config.ProjectConfig) bool {
	for _, p := range cur.Projects {
		if p.Name != proj.Name {
			continue
		}
		a, errA := json.Marshal([]any{p.Agent, p.RunAsUser, p.RunAsEnv})
		b, errB := json.Marshal([]any{proj.Agent, proj.RunAsUser, proj.RunAsEnv})
		return errA == nil && errB == nil && string(a) == string(b)
	}
	return false
}

// probeRole builds proj's agent the way buildProject does and runs one turn in a scratch work dir.
func probeRole(cfg *config.Config, proj config.ProjectConfig, timeout time.Duration) error {
	opts := map[string]any{}
	for k, v := range proj.Agent.Options {
		opts[k] = v
	}
	scratch, err := os.MkdirTemp("", "bothouse-config-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	opts["work_dir"] = scratch
	proj.Agent.Options = opts
	if proj.RunAsUser != "" {
		proj.Agent.Options["run_as_user"] = proj.RunAsUser
		if len(proj.RunAsEnv) > 0 {
			proj.Agent.Options["run_as_env"] = proj.RunAsEnv
		}
	}
	fixDisplayNameModels(&proj)
	agent, err := core.CreateAgent(proj.Agent.Type, buildAgentOptions(cfg.DataDir, proj))
	if err != nil {
		return fmt.Errorf("create agent: %w", err)
	}
	wireAgentProviders(agent, proj.Agent)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	s, err := agent.StartSession(ctx, "")
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	defer s.Close()
	if err := s.Send(canaryPrompt, "", nil, nil); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	var text string
	for {
		select {
		case <-ctx.Done():
			return errors.New("no answer within " + timeout.String())
		case ev, ok := <-s.Events():
			if !ok {
				return errors.New("agent exited without answering")
			}
			switch ev.Type {
			case core.EventText:
				text += ev.Content
			case core.EventError:
				if ev.Error != nil {
					return ev.Error
				}
				return errors.New(strings.TrimSpace(ev.Content))
			case core.EventResult:
				if !ev.Done {
					continue
				}
				if failed, _ := ev.Metadata[core.MetaResultIsError].(bool); failed || ev.Error != nil {
					msg := strings.TrimSpace(ev.Content)
					if msg == "" {
						msg = strings.TrimSpace(text)
					}
					return errors.New(truncate(msg, 200))
				}
				return nil
			}
		}
	}
}

func sameFile(a, b string) (bool, error) {
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false, err
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false, err
	}
	return ra == rb, nil
}
