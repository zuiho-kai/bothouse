package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func init() {
	core.SetChannelIsolationConfigLookup(lookupChannelIsolationConfigEnabled)
}

func lookupChannelIsolationConfigEnabled(dataDir string) (configured, enabled bool) {
	candidates := make([]string, 0, 2)
	if p := strings.TrimSpace(os.Getenv("CC_CONFIG_PATH")); p != "" {
		candidates = append(candidates, p)
	}
	if strings.TrimSpace(dataDir) != "" {
		candidates = append(candidates, filepath.Join(dataDir, "config.toml"))
	}
	var cfgFile string
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			cfgFile = p
			break
		}
	}
	if cfgFile == "" {
		return false, false
	}
	var doc struct {
		ChannelIsolation config.ChannelIsolationConfig `toml:"channel_isolation"`
	}
	if _, err := toml.DecodeFile(cfgFile, &doc); err != nil {
		slog.Warn("channel isolation: failed to parse config.toml, treating isolation as enabled", "path", cfgFile, "error", err)
		return true, true
	}
	return true, doc.ChannelIsolation.Enabled
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }

func (s *stringSliceFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*s = append(*s, part)
		}
	}
	return nil
}

type isolationCLIState struct {
	Enabled    bool                        `json:"enabled"`
	ConfigPath string                      `json:"config_path"`
	RulesPath  string                      `json:"rules_path"`
	Rules      []core.ChannelIsolationRule `json:"rules"`
}

func runIsolation(args []string) {
	if err := runIsolationTo(os.Stdout, os.Stderr, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runIsolationTo(stdout, stderr io.Writer, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printIsolationUsage(stdout)
		return nil
	}
	switch args[0] {
	case "status":
		return runIsolationStatus(stdout, args[1:])
	case "enable", "on":
		return runIsolationToggle(stdout, true, args[1:])
	case "disable", "off":
		return runIsolationToggle(stdout, false, args[1:])
	case "list", "ls":
		return runIsolationList(stdout, args[1:])
	case "set":
		return runIsolationSet(stdout, stderr, args[1:])
	case "remove", "rm", "del", "delete":
		return runIsolationRemove(stdout, args[1:])
	default:
		printIsolationUsage(stderr)
		return fmt.Errorf("unknown isolation subcommand: %s", args[0])
	}
}

func printIsolationUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: bothouse isolation <subcommand>

Manage per-channel memory and context isolation (default off).

Subcommands:
  status                         Show whether isolation is enabled and list rules
  enable | on                    Enable channel_isolation.enabled in config.toml
  disable | off                  Disable channel_isolation.enabled in config.toml
  list | ls                      List configured channel rules
  set <channel> --deny <roles>   Set blocked roles (comma-separated or "*") for a channel
  remove <channel>               Remove the isolation rule for a channel

Flags:
  --config <path>                Path to config.toml
  --data-dir <dir>               Data directory (default from config, $CC_DATA_DIR, or ~/.bothouse)
  --deny <roles>                 Roles to block (repeatable or comma-separated; "*" blocks all)
  --enable                       Also turn on channel_isolation.enabled when setting a rule
  --json                         Print JSON output`)
}

func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		rest = fs.Args()
		if len(rest) > 0 {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
	}
	return pos, nil
}

func resolveIsolationPaths(cfgFlag, dirFlag string) (cfgPath, dataDir string, enabled bool) {
	cfgPath = resolveConfigPath(cfgFlag)
	var cfgDataDir string
	if cfgPath != "" {
		if cfg, err := config.LoadForSetup(cfgPath); err == nil {
			enabled = cfg.ChannelIsolation.Enabled
			cfgDataDir = strings.TrimSpace(cfg.DataDir)
		}
	}
	dataDir = strings.TrimSpace(dirFlag)
	if dataDir == "" {
		if env := ccconnect.GuardTestDataDir(strings.TrimSpace(os.Getenv("CC_DATA_DIR"))); env != "" {
			dataDir = env
		} else if cfgDataDir != "" {
			dataDir = cfgDataDir
		} else {
			dataDir = resolveDataDir("")
		}
	}
	return cfgPath, dataDir, enabled
}

func setChannelIsolationConfigEnabled(cfgPath string, on bool) error {
	if strings.TrimSpace(cfgPath) == "" {
		return fmt.Errorf("config path not set")
	}
	prev := config.ConfigPath
	config.ConfigPath = cfgPath
	defer func() { config.ConfigPath = prev }()
	_, err := config.SetFeatureSwitch("", "channel_isolation.enabled", on)
	return err
}

func buildIsolationState(cfgPath, dataDir string, enabled bool) (isolationCLIState, error) {
	rules, err := core.ListChannelIsolationRules(dataDir)
	if err != nil {
		return isolationCLIState{}, err
	}
	if rules == nil {
		rules = []core.ChannelIsolationRule{}
	}
	return isolationCLIState{
		Enabled:    enabled,
		ConfigPath: cfgPath,
		RulesPath:  core.ChannelIsolationRulesPath(dataDir),
		Rules:      rules,
	}, nil
}

func runIsolationStatus(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("isolation status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "")
	dirFlag := fs.String("data-dir", "", "")
	jsonOut := fs.Bool("json", false, "")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	cfgPath, dataDir, enabled := resolveIsolationPaths(*cfgFlag, *dirFlag)
	st, err := buildIsolationState(cfgPath, dataDir, enabled)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIsolationJSON(w, st)
	}
	stateText := "off"
	if st.Enabled {
		stateText = "on"
	}
	fmt.Fprintf(w, "Channel isolation: %s\n", stateText)
	fmt.Fprintf(w, "Config: %s\n", st.ConfigPath)
	fmt.Fprintf(w, "Rules file: %s\n", st.RulesPath)
	if len(st.Rules) == 0 {
		fmt.Fprintln(w, "Rules: (none)")
		return nil
	}
	fmt.Fprintln(w, "Rules:")
	for _, r := range st.Rules {
		fmt.Fprintf(w, "  %s -> deny [%s]\n", r.Channel, strings.Join(r.DenyBots, ", "))
	}
	return nil
}

func runIsolationToggle(w io.Writer, on bool, args []string) error {
	fs := flag.NewFlagSet("isolation toggle", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	cfgPath := resolveConfigPath(*cfgFlag)
	if err := setChannelIsolationConfigEnabled(cfgPath, on); err != nil {
		return err
	}
	if on {
		fmt.Fprintf(w, "channel_isolation.enabled = true (%s)\n", cfgPath)
	} else {
		fmt.Fprintf(w, "channel_isolation.enabled = false (%s)\n", cfgPath)
	}
	return nil
}

func runIsolationList(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("isolation list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "")
	dirFlag := fs.String("data-dir", "", "")
	jsonOut := fs.Bool("json", false, "")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	_, dataDir, _ := resolveIsolationPaths(*cfgFlag, *dirFlag)
	rules, err := core.ListChannelIsolationRules(dataDir)
	if err != nil {
		return err
	}
	if rules == nil {
		rules = []core.ChannelIsolationRule{}
	}
	if *jsonOut {
		return writeIsolationJSON(w, map[string]any{
			"rules_path": core.ChannelIsolationRulesPath(dataDir),
			"rules":      rules,
		})
	}
	if len(rules) == 0 {
		fmt.Fprintln(w, "(no channel isolation rules)")
		return nil
	}
	for _, r := range rules {
		fmt.Fprintf(w, "%s\t%s\n", r.Channel, strings.Join(r.DenyBots, ","))
	}
	return nil
}

func runIsolationSet(stdout, stderr io.Writer, args []string) error {
	fs := flag.NewFlagSet("isolation set", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "")
	dirFlag := fs.String("data-dir", "", "")
	enableFlag := fs.Bool("enable", false, "")
	jsonOut := fs.Bool("json", false, "")
	var deny stringSliceFlag
	fs.Var(&deny, "deny", "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || len(deny) == 0 {
		return fmt.Errorf("usage: bothouse isolation set <channel> --deny <bot1,bot2|*> [--enable]")
	}
	cfgPath, dataDir, enabled := resolveIsolationPaths(*cfgFlag, *dirFlag)
	rules, err := core.SetChannelIsolationRule(dataDir, pos[0], deny)
	if err != nil {
		return err
	}
	if *enableFlag && !enabled {
		if err := setChannelIsolationConfigEnabled(cfgPath, true); err != nil {
			return err
		}
		enabled = true
	}
	if *jsonOut {
		return writeIsolationJSON(stdout, isolationCLIState{
			Enabled:    enabled,
			ConfigPath: cfgPath,
			RulesPath:  core.ChannelIsolationRulesPath(dataDir),
			Rules:      rules,
		})
	}
	fmt.Fprintf(stdout, "Updated %s -> deny [%s]\n", pos[0], strings.Join(deny, ", "))
	if !enabled {
		fmt.Fprintln(stderr, "Note: channel_isolation.enabled is currently off; run 'bothouse isolation enable' or pass --enable to activate.")
	}
	return nil
}

func runIsolationRemove(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("isolation remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfgFlag := fs.String("config", "", "")
	dirFlag := fs.String("data-dir", "", "")
	jsonOut := fs.Bool("json", false, "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: bothouse isolation remove <channel>")
	}
	cfgPath, dataDir, enabled := resolveIsolationPaths(*cfgFlag, *dirFlag)
	rules, removed, err := core.RemoveChannelIsolationRule(dataDir, pos[0])
	if err != nil {
		return err
	}
	if rules == nil {
		rules = []core.ChannelIsolationRule{}
	}
	if *jsonOut {
		return writeIsolationJSON(w, map[string]any{
			"removed":     removed,
			"enabled":     enabled,
			"config_path": cfgPath,
			"rules_path":  core.ChannelIsolationRulesPath(dataDir),
			"rules":       rules,
		})
	}
	if !removed {
		fmt.Fprintf(w, "No rule found for %s\n", pos[0])
		return nil
	}
	fmt.Fprintf(w, "Removed rule for %s\n", pos[0])
	return nil
}

func writeIsolationJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
