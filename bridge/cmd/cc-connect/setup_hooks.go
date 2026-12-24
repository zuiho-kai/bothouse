package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func init() { core.AgentHookFS = ccconnect.AgentHookFiles }

const setupHooksUsage = `Usage: bothouse setup hooks on|off|status --work-dir <dir> [flags]
       bothouse setup hooks on|off|status --global memory|guards [--only <hooks>]

Tool hooks for one role (the role's work_dir). Claude Code reads them from <dir>/.claude/settings.json.
DSH reads them through @deepseek-ai/dsh-hooks-claude-code, which "on --cli dsh" mounts in the role's own
overlay (dsh --patch, <data_dir>/dsh/<role>.patch.yml) with <dir>/.claude/conest-dsh-hooks.json; the user's
$DSH_HOME is not written. Those hooks run only in the roles set up with --cli dsh (listed in
<data_dir>/hooks/dsh-roles.json). "off --cli dsh" with no hook left removes that block again. Restart DSH (for bothouse's roles: restart bothouse) after on/off --cli dsh.
OpenCode: "on --cli opencode" writes <dir>/.opencode/plugins/bothouse-hooks.js, which OpenCode loads by itself and
which runs the PreToolUse hooks of <dir>/.claude/settings.json before each tool call (apply_patch, what GPT
models get instead of edit/write, is checked as Write/Edit per file); "off --cli opencode" with no hook left
removes it. The scripts are installed into <data_dir>/hooks; the persona file
(CLAUDE.md for claudecode, AGENTS.md for dsh, opencode and codex, GEMINI.md for gemini and antigravity) gets a block between <!-- conest:hooks --> markers that
tells the model the rules of the hooks that are on. "off" removes the hooks and that block (or, with
--only, just those hooks and their lines); other hooks and the rest of both files are left as they are.

pi ("--cli pi") runs the same <dir>/.claude/settings.json PreToolUse hooks through an extension, "on" writes
<dir>/.pi/bothouse-hooks.ts and bothouse passes it with --extension; persona block goes to AGENTS.md. pi loads
extensions at start: in rpc mode (bothouse's roles) restart the pi process (restart bothouse) after on/off.
"status --cli pi" also reports whether that extension file exists (pi_extension_present).

To pause hooks without uninstalling them, the user tells the bot in chat ("turn the checks off"): the
persona block makes it run <data_dir>/hooks/run.py --role <dir> off|on [hook…], which writes
<dir>/.bothouse/conest-hooks.json ({"off": ["bash-guard"]} or {"off": ["all"]}; editing it by hand works too).
"status" shows both.

--cli: claudecode | dsh | gemini | antigravity | pi | opencode | kimi | cursor | codex | qoder | iflow | grok. Gemini
CLI reads <dir>/.gemini/settings.json, Antigravity <dir>/.agents/hooks.json, Codex <dir>/.codex/hooks.json (its
hooks stay untrusted for Codex until bothouse registers their trusted_hash at session start; "on" also enables
the hooks feature in <dir>/.codex/config.toml), Cursor <dir>/.cursor/hooks.json, Qoder <dir>/.qoder/settings.json,
iFlow <dir>/.iflow/settings.json, Kimi <dir>/.bothouse/kimi-home/config.toml.

--global (no --work-dir): the user's own Claude Code settings ($CLAUDE_CONFIG_DIR, else ~/.claude/settings.json),
so terminal sessions get them too. Off by default. "memory" = wiki-context (relevant wiki pages on each message)
and wiki-ingest (SessionEnd: file the session into the wiki); with a wizard-made main wiki its idle tidy-up also
reads the terminal sessions (<wiki>/.bothouse-terminal.json). "guards" = the role hooks above but the memory ones,
a rules block in <claude dir>/CLAUDE.md and the long-task subagent in <claude dir>/agents (a long-task.md of your
own is kept). The commands carry --cc-global: they do nothing in a bothouse role's session (CC_PROJECT set) or when
the project's .claude/settings.json already has the same hook, so nothing runs twice. If you already run the same
hook yourself, bothouse does not add its own. "off" removes only what bothouse added; settings.json is backed up
before each change.

Use --rules-mode compact for a short persona entry that keeps the non-bypass/user-only-switch constraints and
points at <data_dir>/hooks/hook-rules.<lang>.md for details; without it an existing compact block is kept and a new block is full.

Hooks: %s

Flags:
`

// runSetupHooks: cc-connect setup hooks on|off|status. JSON out, like the other setup subcommands.
func runSetupHooks(args []string) {
	action := ""
	var rest []string
	for _, a := range args {
		if action == "" && (a == "on" || a == "off" || a == "status") {
			action = a
			continue
		}
		rest = append(rest, a)
	}
	fs := flag.NewFlagSet("setup hooks", flag.ExitOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), setupHooksUsage, strings.Join(core.AgentHookNames(), ", "))
		fs.PrintDefaults()
	}
	workDir := fs.String("work-dir", "", "the role's work_dir (REQUIRED unless --global)")
	global := fs.String("global", "", "memory | guards: switch the hooks in the user's own Claude Code settings instead of a role's")
	cli := fs.String("cli", "claudecode", "the role's CLI: claudecode | dsh | gemini | antigravity | pi | opencode | kimi | cursor | codex | qoder | iflow | grok")
	only := fs.String("only", "", "comma-separated hooks to switch on/off (default: all)")
	lang := fs.String("lang", "", "language of the persona block: zh | en (default: the persona's reply language, else system)")
	rulesMode := fs.String("rules-mode", "", "persona rules block: full | compact (default: keep an existing block's mode, else full)")
	dshHome := fs.String("dsh-home", "", "DSH home for --cli dsh (default: $DSH_HOME, else ~/.dsh)")
	dshBridge := fs.String("dsh-bridge", "", "--cli dsh: lib/index.js of @deepseek-ai/dsh-hooks-claude-code (default: found next to the dsh on PATH)")
	configFile := fs.String("config", "", "path to config file (for its data_dir)")
	_ = fs.Parse(rest)
	if action == "" || (*workDir == "" && *global == "") {
		fs.Usage()
		os.Exit(2)
	}
	if *global != "" {
		runSetupHooksGlobal(action, *global, *only, *lang, *configFile)
		return
	}
	wd, err := filepath.Abs(expandHome(*workDir))
	if err != nil {
		fail(err)
	}
	initConfigPath(*configFile)
	dataDir := defaultDataDir()
	if _, err := os.Stat(config.ConfigPath); err == nil {
		if cfg, err := config.LoadForSetup(config.ConfigPath); err == nil && cfg.DataDir != "" {
			dataDir = cfg.DataDir
		}
	}
	var names []string
	if *only != "" {
		names = strings.Split(*only, ",")
	}
	o := core.AgentHookOptions{DataDir: dataDir, WorkDir: wd, CLI: *cli, Lang: *lang, Only: names, RulesMode: *rulesMode, DSHHome: expandHome(*dshHome), DSHBridge: expandHome(*dshBridge)}
	var res any
	switch action {
	case "on":
		res, err = core.EnableAgentHooks(o)
	case "off":
		res, err = core.DisableAgentHooks(o)
	default:
		var on []string
		on, err = core.AgentHooksEnabled(*cli, wd)
		available := core.AgentHookNames()
		off := core.AgentHooksSwitchedOff(wd)
		if *cli == "kimi" {
			available = []string{"bash-guard"}
			filtered := []string{}
			for _, name := range off {
				if name == "bash-guard" {
					filtered = append(filtered, name)
				}
			}
			off = filtered
		}
		st := map[string]any{"enabled": on, "settings_file": core.AgentHookSettingsPath(*cli, wd), "hooks": available,
			"switched_off": off, "switch_file": core.AgentHookSwitchFile(wd)}
		if *cli == "pi" {
			// The settings file is shared with claudecode; the hooks only run under pi if the extension is there.
			_, statErr := os.Stat(core.PiHookExtensionPath(wd))
			st["pi_extension_file"] = core.PiHookExtensionPath(wd)
			st["pi_extension_present"] = statErr == nil
		}
		res = st
	}
	if err != nil {
		fail(err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"ok": true, "result": res})
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// runSetupHooksGlobal: setup hooks on|off|status --global memory|guards.
func runSetupHooksGlobal(action, kind, only, lang, configFile string) {
	initConfigPath(configFile)
	dataDir := defaultDataDir()
	if _, err := os.Stat(config.ConfigPath); err == nil {
		if cfg, err := config.LoadForSetup(config.ConfigPath); err == nil && cfg.DataDir != "" {
			dataDir = cfg.DataDir
		}
	}
	o := core.GlobalHookOptions{DataDir: dataDir, Kind: kind, Lang: lang, RoleDirs: wizardRoleDirs()}
	if only != "" {
		o.Only = strings.Split(only, ",")
	}
	var res *core.GlobalHookResult
	var err error
	switch action {
	case "on":
		res, err = core.EnableGlobalHooks(o)
	case "off":
		res, err = core.DisableGlobalHooks(o)
	default:
		res, err = core.GlobalHooksStatus(o)
	}
	if err != nil {
		fail(err)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"ok": true, "result": res})
}

// wizardRoleDirs: the work dirs of the roles in config.toml (none when there is no config yet).
func wizardRoleDirs() []string {
	if _, err := os.Stat(config.ConfigPath); err != nil {
		return nil
	}
	snap, err := config.WizardSnapshot()
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range snap {
		if p.WorkDir != "" {
			out = append(out, expandHome(p.WorkDir))
		}
	}
	return out
}
