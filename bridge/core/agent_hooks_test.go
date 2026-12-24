package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	ccconnect "github.com/chenhg5/cc-connect"
)

// useRepoHooks points AgentHookFS at the scripts in this checkout (the same paths package ccconnect embeds).
func useRepoHooks(t *testing.T) {
	t.Helper()
	if _, err := FindPython(); err != nil {
		t.Skip(err)
	}
	old := AgentHookFS
	// Use the production file set: walking the checkout installs every source
	// file as a hook and performs thousands of unrelated synchronous writes.
	AgentHookFS = ccconnect.AgentHookFiles
	t.Cleanup(func() { AgentHookFS = old })
}

func readSettingsT(t *testing.T, workDir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(AgentHookSettingsPath("claudecode", workDir))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAgentHooksOnOffKeepsUserContent(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	user := `{"model": "opus", "hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "my-own-hook"}]}]}}`
	if err := os.MkdirAll(filepath.Join(wd, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgentHookSettingsPath("claudecode", wd), []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wd, "CLAUDE.md"), []byte("# 角色\n你是橘。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", Lang: "zh"}
	res, err := EnableAgentHooks(o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Enabled, withoutFenceGuard(AgentHookNames())) {
		t.Fatalf("enabled = %v", res.Enabled)
	}
	if off := AgentHooksSwitchedOff(wd); len(off) != 0 {
		t.Fatalf("switched off = %v", off)
	}
	if err := os.MkdirAll(filepath.Dir(AgentHookSwitchFile(wd)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgentHookSwitchFile(wd), []byte(`{"off": ["all"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if off := AgentHooksSwitchedOff(wd); !slices.Equal(off, AgentHookNames()) {
		t.Fatalf("switched off (all) = %v", off)
	}
	if err := os.MkdirAll(filepath.Dir(AgentHookSwitchFile(wd)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgentHookSwitchFile(wd), []byte(`{"off": ["choice-ask-guard"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if off := AgentHooksSwitchedOff(wd); !slices.Equal(off, []string{"choice-ask-guard"}) {
		t.Fatalf("switched off = %v", off)
	}
	for _, f := range []string{"run.py", "dshlog.py", "bash-guard.py", "doc-ok.py", "ctxsvc.py", "wiki_search.py", "rules/_head.zh.md"} {
		if _, err := os.Stat(filepath.Join(data, "hooks", f)); err != nil {
			t.Errorf("script %s not installed: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "hooks", "test_choice_ask_guard.py")); err == nil {
		t.Error("tests must not be installed")
	}
	// twice = same file (no duplicate entries)
	if _, err := EnableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(AgentHookSettingsPath("claudecode", wd))
	if n := strings.Count(string(b), "' bash-guard\""); n != 1 {
		t.Fatalf("bash-guard entries = %d\n%s", n, b)
	}
	if !strings.Contains(string(b), "my-own-hook") || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("user content lost:\n%s", b)
	}
	if !strings.Contains(string(b), `"matcher": "Bash|bash|job_output"`) {
		t.Fatalf("bash-guard must match both CLIs' tool names:\n%s", b)
	}
	p, _ := os.ReadFile(filepath.Join(wd, "CLAUDE.md"))
	if !strings.HasPrefix(string(p), "# 角色\n你是橘。\n\n"+hookRulesBegin) || strings.Count(string(p), hookRulesBegin) != 1 ||
		!strings.Contains(string(p), "dispatch-review-guard") || !strings.Contains(string(p), filepath.Join(data, "hooks", "run.py")+" --role "+hookQuote(wd)+" off") {
		t.Fatalf("persona = %q", p)
	}
	// #2898 on-demand: the persona keeps one line per hook and points to the full text, which holds the details
	full := filepath.Join(data, "hooks", "hook-rules.zh.md")
	if !strings.Contains(string(p), full) || strings.Contains(string(p), "【免审:小改动】") || strings.Contains(string(p), "SERIAL_MAX") {
		t.Fatalf("persona should hold only the brief lines and the full-text path %s: %q", full, p)
	}
	if f, err := os.ReadFile(full); err != nil || !strings.Contains(string(f), "【免审:小改动】") || !strings.Contains(string(f), "SERIAL_MAX") ||
		strings.Contains(string(f), "{{") {
		t.Fatalf("full rules %s = %q, %v", full, f, err)
	}

	// one hook off: its entry and its rule line go, the rest stay
	o.Only = []string{"bash-guard"}
	if res, err = DisableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Enabled, "bash-guard") || len(res.Enabled) != len(withoutFenceGuard(AgentHookNames()))-1 {
		t.Fatalf("after off bash-guard: %v", res.Enabled)
	}
	p, _ = os.ReadFile(filepath.Join(wd, "CLAUDE.md"))
	if strings.Contains(string(p), "bash-guard") || !strings.Contains(string(p), "dispatch-review-guard") {
		t.Fatalf("persona after off bash-guard = %q", p)
	}

	// all off: the user's own hook and settings stay, the persona is back to what it was
	o.Only = nil
	if res, err = DisableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	if len(res.Enabled) != 0 {
		t.Fatalf("after off: %v", res.Enabled)
	}
	m := readSettingsT(t, wd)
	if m["model"] != "opus" {
		t.Fatalf("settings after off = %v", m)
	}
	b, _ = os.ReadFile(AgentHookSettingsPath("claudecode", wd))
	if !strings.Contains(string(b), "my-own-hook") || strings.Contains(string(b), "run.py") {
		t.Fatalf("settings after off:\n%s", b)
	}
	p, _ = os.ReadFile(filepath.Join(wd, "CLAUDE.md"))
	if string(p) != "# 角色\n你是橘。\n" {
		t.Fatalf("persona after off = %q", p)
	}
}

func TestAgentHooksGemini(t *testing.T) {
	useRepoHooks(t)
	// never the real ~/.gemini: HOME points at a scratch dir for the whole test
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	data, wd := t.TempDir(), t.TempDir()
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "gemini", Lang: "en"}
	res, err := EnableAgentHooks(o)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wd, ".gemini", "settings.json"); res.SettingsFile != want {
		t.Fatalf("settings file = %q, want %q", res.SettingsFile, want)
	}
	if res.PersonaFile != filepath.Join(wd, "GEMINI.md") {
		t.Fatalf("persona = %q", res.PersonaFile)
	}
	if want, _ := (AgentHookOptions{CLI: "gemini"}).names(); !slices.Equal(res.Enabled, want) {
		t.Fatalf("enabled = %v", res.Enabled)
	}
	if _, err := os.Stat(filepath.Join(wd, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("gemini must not write .claude/settings.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".gemini")); !os.IsNotExist(err) {
		t.Fatalf("gemini must not write the user's ~/.gemini: %v", err)
	}
	b, err := os.ReadFile(AgentHookSettingsPath("gemini", wd))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	hooks, _ := m["hooks"].(map[string]any)
	for _, ev := range []string{"BeforeTool", "AfterAgent", "BeforeAgent"} {
		if hooks[ev] == nil {
			t.Fatalf("no %s group in\n%s", ev, b)
		}
	}
	for _, ev := range []string{"PreToolUse", "Stop", "UserPromptSubmit"} {
		if hooks[ev] != nil {
			t.Fatalf("Claude Code event %s must be translated for gemini:\n%s", ev, b)
		}
	}
	txt := string(b)
	if !strings.Contains(txt, `"matcher": "run_shell_command"`) || strings.Contains(txt, "Bash|bash|job_output") {
		t.Fatalf("bash-guard matcher must be Gemini's tool name:\n%s", txt)
	}
	// each hook has a name for "/hooks disable <name>"; the sub-agent matcher is only invoke_agent
	if !strings.Contains(txt, `"name": "bash-guard"`) {
		t.Fatalf("gemini hooks need a name:\n%s", txt)
	}
	if !strings.Contains(txt, `"matcher": "invoke_agent|write_file|replace"`) || strings.Contains(txt, "invoke_agent|subagent") {
		t.Fatalf("dispatch-review-guard matcher:\n%s", txt)
	}
	// Gemini's timeout is milliseconds: bash-guard's 10s becomes 10000
	if !strings.Contains(txt, `"timeout": 10000`) {
		t.Fatalf("timeout must be in milliseconds:\n%s", txt)
	}
	if on, err := AgentHooksEnabled("gemini", wd); err != nil || !slices.Equal(on, res.Enabled) {
		t.Fatalf("enabled read back = %v %v", on, err)
	}
	p, _ := os.ReadFile(filepath.Join(wd, "GEMINI.md"))
	if !strings.Contains(string(p), hookRulesBegin) || !strings.Contains(string(p), "bash-guard") {
		t.Fatalf("GEMINI.md = %q", p)
	}
	// twice = no duplicate entries
	if _, err := EnableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(res.SettingsFile)
	if n := strings.Count(string(b), "' bash-guard\""); n != 1 {
		t.Fatalf("bash-guard entries = %d\n%s", n, b)
	}
	// off: the hook groups go, the persona block goes
	if _, err := DisableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	if on, _ := AgentHooksEnabled("gemini", wd); len(on) != 0 {
		t.Fatalf("after off: %v", on)
	}
	if p, _ := os.ReadFile(filepath.Join(wd, "GEMINI.md")); strings.Contains(string(p), hookRulesBegin) {
		t.Fatalf("GEMINI.md after off = %q", p)
	}
}

func TestGeminiEvent(t *testing.T) {
	for cc, want := range map[string]string{
		"PreToolUse": "BeforeTool", "PostToolUse": "AfterTool", "Stop": "AfterAgent",
		"UserPromptSubmit": "BeforeAgent", "SessionStart": "SessionStart", "Other": "Other",
	} {
		if got := geminiEvent(cc); got != want {
			t.Errorf("geminiEvent(%q) = %q, want %q", cc, got, want)
		}
	}
}

// TestAgentHooksQoderIFlow: both CLIs keep Claude Code's event names (no geminiEvent-like translation), get
// their own project settings file, and never write the user's home.
func TestAgentHooksQoderIFlow(t *testing.T) {
	for _, tc := range []struct{ cli, dir, persona string }{
		{"qoder", ".qoder", "AGENTS.md"}, // https://docs.qoder.com/cli/hooks: ${project}/.qoder/settings.json
		{"iflow", ".iflow", "IFLOW.md"},  // hooks doc: Project Configuration ./.iflow/settings.json
	} {
		t.Run(tc.cli, func(t *testing.T) {
			useRepoHooks(t)
			home := filepath.Join(t.TempDir(), "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			data, wd := t.TempDir(), t.TempDir()
			o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: tc.cli, Lang: "en"}
			res, err := EnableAgentHooks(o)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(wd, tc.dir, "settings.json"); res.SettingsFile != want {
				t.Fatalf("settings file = %q, want %q", res.SettingsFile, want)
			}
			if res.PersonaFile != filepath.Join(wd, tc.persona) {
				t.Fatalf("persona = %q", res.PersonaFile)
			}
			if want, _ := (AgentHookOptions{CLI: tc.cli}).names(); !slices.Equal(res.Enabled, want) {
				t.Fatalf("enabled = %v", res.Enabled)
			}
			if _, err := os.Stat(filepath.Join(wd, ".claude", "settings.json")); !os.IsNotExist(err) {
				t.Fatalf("%s must not write .claude/settings.json: %v", tc.cli, err)
			}
			if _, err := os.Stat(filepath.Join(home, tc.dir)); !os.IsNotExist(err) {
				t.Fatalf("%s must not write the user's ~/%s: %v", tc.cli, tc.dir, err)
			}
			b, err := os.ReadFile(AgentHookSettingsPath(tc.cli, wd))
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			hooks, _ := m["hooks"].(map[string]any)
			for _, ev := range []string{"PreToolUse", "Stop", "UserPromptSubmit"} {
				if hooks[ev] == nil {
					t.Fatalf("no %s group in\n%s", ev, b)
				}
			}
			txt := string(b)
			if strings.Contains(txt, "BeforeTool") || strings.Contains(txt, "AfterAgent") {
				t.Fatalf("%s needs no event translation:\n%s", tc.cli, txt)
			}
			if tc.cli == "qoder" {
				// Qoder's tool names are Claude Code's (its docs' example matcher is "Bash")
				if !strings.Contains(txt, "Bash|bash|job_output") || strings.Contains(txt, "run_shell_command") {
					t.Fatalf("qoder keeps Claude Code's matchers:\n%s", txt)
				}
			} else if !strings.Contains(txt, "run_shell_command|Bash|bash") {
				// iFlow's own tool names come first (hooks doc "Common Tool Name Reference")
				t.Fatalf("iflow matcher must use its tool names:\n%s", txt)
			}
			// both CLIs take a timeout in seconds, like Claude Code: bash-guard's 10 stays 10
			if !strings.Contains(txt, `"timeout": 10`) {
				t.Fatalf("timeout must stay in seconds:\n%s", txt)
			}
			if on, err := AgentHooksEnabled(tc.cli, wd); err != nil || !slices.Equal(on, res.Enabled) {
				t.Fatalf("enabled read back = %v %v", on, err)
			}
			p, _ := os.ReadFile(filepath.Join(wd, tc.persona))
			if !strings.Contains(string(p), hookRulesBegin) || !strings.Contains(string(p), "bash-guard") {
				t.Fatalf("%s = %q", tc.persona, p)
			}
			// twice = no duplicate entries
			if _, err := EnableAgentHooks(o); err != nil {
				t.Fatal(err)
			}
			b, _ = os.ReadFile(res.SettingsFile)
			if n := strings.Count(string(b), "' bash-guard\""); n != 1 {
				t.Fatalf("bash-guard entries = %d\n%s", n, b)
			}
			if _, err := DisableAgentHooks(o); err != nil {
				t.Fatal(err)
			}
			if on, _ := AgentHooksEnabled(tc.cli, wd); len(on) != 0 {
				t.Fatalf("after off: %v", on)
			}
		})
	}
}

func TestAgentHooksUnsupportedCLI(t *testing.T) {
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: t.TempDir(), WorkDir: t.TempDir(), CLI: "codex"}); err == nil {
		t.Fatal("codex has no hook support; EnableAgentHooks must refuse it")
	}
}

func TestAgentHooksDSH(t *testing.T) {
	useRepoHooks(t)
	data, wd, dshHome := t.TempDir(), t.TempDir(), t.TempDir()
	hostPatch := filepath.Join(dshHome, "cordis.patch.yml")
	host := "- id: time-context\n  config:\n    timeZone: UTC\n"
	if err := os.WriteFile(hostPatch, []byte(host), 0o644); err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(t.TempDir(), "whale.patch.yml") // the role's overlay
	mine := "- id: llm-deepseek\n  config:\n    baseURL: https://x\n"
	if err := os.WriteFile(patch, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge := filepath.Join(t.TempDir(), "node_modules", "@deepseek-ai", "dsh-hooks-claude-code", "lib", "index.js")
	if err := os.MkdirAll(filepath.Dir(bridge), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bridge, []byte("export {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "dsh", Lang: "en", DSHHome: dshHome, DSHBridge: bridge, DSHPatch: patch,
		Only: []string{"bash-guard", "choice-ask-guard"}}
	for i := 0; i < 2; i++ {
		res, err := EnableAgentHooks(o)
		if err != nil {
			t.Fatal(err)
		}
		if res.DSHPatchFile != patch || !slices.Equal(res.Enabled, []string{"bash-guard", "choice-ask-guard"}) {
			t.Fatalf("res = %+v", res)
		}
	}
	b, _ := os.ReadFile(patch)
	if !strings.HasPrefix(string(b), mine) || strings.Count(string(b), "name: \""+bridge+"\"") != 1 ||
		!strings.Contains(string(b), "id: hooks-claude-code") ||
		!strings.Contains(string(b), "configPath: \""+DSHHookSettingsPath(wd)+"\"") || !strings.Contains(string(b), "projectDir: \""+wd+"\"") {
		t.Fatalf("patch = %s", b)
	}
	// the host DSH_HOME is not written
	if h, _ := os.ReadFile(hostPatch); string(h) != host {
		t.Fatalf("host DSH_HOME patch written: %q", h)
	}
	if ents, _ := os.ReadDir(dshHome); len(ents) != 1 {
		t.Fatalf("host DSH_HOME = %v", ents)
	}
	// the DSH-wide hook file: every command is --dsh-global with this DSH home; the role is listed with its hooks
	g, _ := os.ReadFile(DSHHookSettingsPath(wd))
	if strings.Count(string(g), "--dsh-global --dsh-home "+hookQuote(dshHome)) != len(agentHooks) {
		t.Fatalf("dsh settings = %s", g)
	}
	roles, err := readDSHRoles(AgentHooksDir(data))
	if err != nil || !slices.Equal(roles[wd].Hooks, []string{"bash-guard", "choice-ask-guard"}) || roles[wd].DSHHome != dshHome {
		t.Fatalf("dsh roles = %+v, %v", roles, err)
	}
	p, _ := os.ReadFile(filepath.Join(wd, "AGENTS.md"))
	if !strings.Contains(string(p), "## Tool hooks") || !strings.Contains(string(p), "choice-ask-guard") || strings.Contains(string(p), "dispatch-review-guard") {
		t.Fatalf("AGENTS.md = %q", p)
	}
	// dsh found on PATH: the bridge next to it
	bin := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(bridge))), "dsh", "lib", "bin.js")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pathDir := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(pathDir, "dsh")); err != nil {
		t.Skip(err)
	}
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := FindDSHHookBridge(); err != nil || got != bridge {
		if real, _ := filepath.EvalSymlinks(bridge); got != real {
			t.Fatalf("FindDSHHookBridge = %q, %v; want %q", got, err, bridge)
		}
	}
	// off for the last DSH role: the role leaves dsh-roles.json, the bridge block and the hook file go
	if _, err := DisableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "dsh", DSHHome: dshHome, DSHPatch: patch}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(patch); string(b) != mine {
		t.Fatalf("patch after off = %q", b)
	}
	if _, err := os.Stat(DSHHookSettingsPath(wd)); !os.IsNotExist(err) {
		t.Fatalf("dsh settings still there: %v", err)
	}
	if roles, _ := readDSHRoles(AgentHooksDir(data)); len(roles) != 0 {
		t.Fatalf("dsh roles after off = %+v", roles)
	}
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "unsupported-cli"}); err == nil {
		t.Fatal("unsupported CLI must be refused")
	}
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "dsh", Only: []string{"nope"}}); err == nil {
		t.Fatal("unknown hook must be refused")
	}
}

func TestWithHookRules(t *testing.T) {
	in := "a\r\nb\r\n"
	got := WithHookRules(in, "x\ny")
	if got != "a\r\nb\r\n\r\n"+hookRulesBegin+"\r\nx\r\ny\r\n"+hookRulesEnd+"\r\n" {
		t.Fatalf("add = %q", got)
	}
	if again := WithHookRules(got, "z"); strings.Count(again, hookRulesBegin) != 1 || !strings.Contains(again, "z") || strings.Contains(again, "x") {
		t.Fatalf("replace = %q", again)
	}
	if back := WithHookRules(got, ""); back != in {
		t.Fatalf("remove = %q", back)
	}
	mid := "top\n\n" + hookRulesBegin + "\nold\n" + hookRulesEnd + "\n\nbottom\n"
	if got := WithHookRules(mid, ""); got != "top\n\nbottom\n" {
		t.Fatalf("remove from the middle = %q", got)
	}
}

func TestApplyWizardNewClaudeRoleGetsHooks(t *testing.T) {
	useRepoHooks(t)
	noLocalGate(t)
	t1, t2 := fakeToken("111"), fakeToken("222")
	fakeDiscord(t, map[string]string{t1: "Juzi", t2: "Whale"})
	dir := t.TempDir()
	req := WizardRequest{Platform: "discord", Language: "zh",
		Roles: []WizardRole{{Token: t1, Persona: "# 角色：橘\n你是橘。"}, {Token: t2, AgentType: "codex"}}}
	req.Discord = &struct {
		GuildID   string `json:"guild_id"`
		ChannelID string `json:"channel_id"`
	}{GuildID: "900", ChannelID: "1"}
	res := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: dir, CLIs: testCLIs}, req)
	if !res.Saved { // not OK: the codex role is not logged in (testCLIs), a blocking warning
		t.Fatalf("apply failed: %+v", res)
	}
	ju := filepath.Join(dir, "roles", "juzi")
	on, err := AgentHooksEnabled("claudecode", ju)
	if err != nil || !slices.Equal(on, withoutFenceGuard(AgentHookNames())) {
		t.Fatalf("juzi hooks = %v %v", on, err)
	}
	p, _ := os.ReadFile(filepath.Join(ju, "CLAUDE.md"))
	if !strings.Contains(string(p), "你是橘") || !strings.Contains(string(p), "都用中文回答") || !strings.Contains(string(p), "## 工具拦截规则") {
		t.Fatalf("juzi persona = %q", p)
	}
	if _, err := os.Stat(AgentHookSettingsPath("claudecode", filepath.Join(dir, "roles", "whale"))); !os.IsNotExist(err) {
		t.Fatalf("codex role must get no hooks: %v", err)
	}
	found := false
	for _, s := range res.Steps {
		found = found || (s.Step == "role 1 hooks" && s.OK)
	}
	if !found {
		t.Fatalf("steps = %+v", res.Steps)
	}
}

func TestOurHook(t *testing.T) {
	cmd := agentHookCommand("/usr/bin/python3", "/d/hooks", "bash-guard", "--role", "/w/r o")
	if got := ourHook(cmd); got != "bash-guard" {
		t.Fatalf("ourHook(%q) = %q", cmd, got)
	}
	if got := ourHook("'/usr/bin/python3' -I '/d/hooks/run.py' bash-guard"); got != "bash-guard" {
		t.Fatalf("legacy command not recognised: %q", got)
	}
	for _, c := range []string{"python3 ~/my/run.py bash-guard", "my-own-hook bash-guard", "python3 /x/hooks/run.py nope"} {
		if got := ourHook(c); got != "" {
			t.Fatalf("ourHook(%q) = %q, want none (the user's own hook)", c, got)
		}
	}
}

// A hook command whose run.py is gone must pass (exit 0), not block (python3 -I <missing> exits 2).
func TestAgentHookCommandMissingScriptPasses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell guard")
	}
	python, err := FindPython()
	if err != nil {
		t.Skip(err)
	}
	cmd := agentHookCommand(python, filepath.Join(t.TempDir(), "gone"), "bash-guard", "--role", t.TempDir())
	c := exec.Command("/bin/sh", "-c", cmd)
	c.Stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"pkill -f x"}}`)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("missing run.py: %v\n%s", err, out)
	}
}

func TestAgentHooksAntigravity(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	user := `{"mine": {"PreToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "my-hook"}]}]}}`
	if err := os.MkdirAll(filepath.Join(wd, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgyHookFile(wd), []byte(user), 0o644); err != nil {
		t.Fatal(err)
	}
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "antigravity", Lang: "en"}
	res, err := EnableAgentHooks(o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bash-guard", "dispatch-review-guard", "choice-ask-guard"}
	if !slices.Equal(res.Enabled, want) || res.SettingsFile != AgyHookFile(wd) {
		t.Fatalf("res = %+v", res)
	}
	b, _ := os.ReadFile(AgyHookFile(wd))
	var m map[string]map[string][]map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if _, ok := m["mine"]; !ok {
		t.Fatalf("user hook dropped:\n%s", b)
	}
	pre := m["bothouse"]["PreToolUse"]
	byMatcher := map[string]map[string]any{}
	for _, e := range pre {
		byMatcher[fmt.Sprint(e["matcher"])] = e
	}
	// #2386: invoke_subagent (agy's subagent tool) runs dispatch-review-guard
	if len(pre) != 2 || byMatcher["run_command"] == nil || byMatcher["invoke_subagent"] == nil {
		t.Fatalf("PreToolUse = %v", pre)
	}
	if sub := byMatcher["invoke_subagent"]["hooks"].([]any)[0].(map[string]any)["command"].(string); ourHook(sub) != "dispatch-review-guard" {
		t.Fatalf("invoke_subagent command = %s", sub)
	}
	h := byMatcher["run_command"]["hooks"].([]any)[0].(map[string]any)
	if cmd := h["command"].(string); !regexp.MustCompile(`--agy ['"]?PreToolUse`).MatchString(cmd) || !strings.HasSuffix(cmd, " bash-guard") ||
		ourHook(cmd) != "bash-guard" {
		t.Fatalf("command = %s", cmd)
	}
	// #1807: the two Stop guards antigravity ran (fix-claim-guard, promise-guard) are retired; #2482: the reply-exit
	// ask check is its one Stop guard.
	if stop := m["bothouse"]["Stop"]; len(stop) != 1 || ourHook(fmt.Sprint(stop[0]["command"])) != "choice-ask-guard" {
		t.Fatalf("Stop = %v", stop)
	}
	if _, err := os.Stat(AgentHookSettingsPath("claudecode", wd)); err == nil {
		t.Fatal(".claude/settings.json written for antigravity")
	}
	if p, _ := os.ReadFile(filepath.Join(wd, "GEMINI.md")); !strings.Contains(string(p), hookRulesBegin) {
		t.Fatalf("GEMINI.md has no hook block: %q", p)
	}
	if on, _ := AgentHooksEnabled("antigravity", wd); !slices.Equal(on, want) {
		t.Fatalf("AgentHooksEnabled = %v", on)
	}
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "antigravity", Only: []string{"param-source-guard"}}); err == nil {
		t.Fatal("param-source-guard accepted for antigravity")
	}
	if res, err = DisableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "antigravity", Only: []string{"bash-guard"}}); err != nil || !slices.Equal(res.Enabled, want[1:]) {
		t.Fatalf("off bash-guard: %v %v", res, err)
	}
	if res, err = DisableAgentHooks(o); err != nil || len(res.Enabled) != 0 {
		t.Fatalf("off: %v %v", res, err)
	}
	b, _ = os.ReadFile(AgyHookFile(wd))
	if strings.Contains(string(b), "bothouse") || !strings.Contains(string(b), "my-hook") {
		t.Fatalf("after off:\n%s", b)
	}
	if !wizardHooksFor("antigravity") {
		t.Fatal("wizard does not switch hooks on for antigravity")
	}
}

// Gemini CLI and Antigravity both read GEMINI.md: switching one off must keep the other's rules in the block.
func TestAgentHooksGeminiAntigravitySharePersona(t *testing.T) {
	useRepoHooks(t)
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	data, wd := t.TempDir(), t.TempDir()
	gem := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "gemini", Lang: "en", Only: []string{"param-source-guard"}}
	agy := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "antigravity", Lang: "en", Only: []string{"bash-guard"}}
	if _, err := EnableAgentHooks(gem); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableAgentHooks(agy); err != nil {
		t.Fatal(err)
	}
	block := func() string {
		b, _ := os.ReadFile(filepath.Join(wd, "GEMINI.md"))
		s := string(b)
		if i := strings.Index(s, hookRulesBegin); i >= 0 {
			return s[i:]
		}
		return ""
	}
	if b := block(); strings.Count(b, hookRulesBegin) != 1 || !strings.Contains(b, "param-source-guard") || !strings.Contains(b, "bash-guard") {
		t.Fatalf("both CLIs' hooks must be in the one block:\n%s", b)
	}
	if _, err := DisableAgentHooks(agy); err != nil {
		t.Fatal(err)
	}
	if b := block(); !strings.Contains(b, "param-source-guard") {
		t.Fatalf("antigravity off removed gemini's rules:\n%s", b)
	}
	if _, err := DisableAgentHooks(gem); err != nil {
		t.Fatal(err)
	}
	if b := block(); b != "" {
		t.Fatalf("all off, block left:\n%s", b)
	}
}

// agy requires a decision: with run.py gone, the command still prints allow (and exits 0).
func TestAgyHookCommandMissingRunPy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell prefix")
	}
	dir := t.TempDir()
	cmd := agentHookCommand("python3", dir, "bash-guard", "--role", dir, "--agy", "PreToolUse")
	out, err := exec.Command("sh", "-c", cmd).Output()
	if err != nil || strings.TrimSpace(string(out)) != `{"decision":"allow"}` {
		t.Fatalf("%q %v (cmd %s)", out, err, cmd)
	}
	if ourHook(cmd) != "bash-guard" {
		t.Fatalf("ourHook(%s) = %q", cmd, ourHook(cmd))
	}
	if out, err := exec.Command("sh", "-c", agentHookCommand("python3", dir, "bash-guard", "--role", dir)).Output(); err != nil || len(out) != 0 {
		t.Fatalf("non-agy pass must stay silent: %q %v", out, err)
	}
}

// subagent-ctx-hook is on by default: one PreToolUse group without matcher (all tools) in Claude Code; Codex,
// whose adapted hooks are bash-guard and fix-claim-guard only, does not get it.
func TestSubagentCtxHookDefault(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", Lang: "zh"}); err != nil {
		t.Fatal(err)
	}
	m, err := readSettings(AgentHookSettingsPath("claudecode", wd))
	if err != nil {
		t.Fatal(err)
	}
	hooks, _ := m["hooks"].(map[string]any)
	found := 0
	for ev, v := range hooks {
		groups, _ := v.([]any)
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				hm, _ := h.(map[string]any)
				cmd, _ := hm["command"].(string)
				if ourHook(cmd) != "subagent-ctx-hook" {
					continue
				}
				found++
				if ev != "PreToolUse" {
					t.Fatalf("subagent-ctx-hook under %s", ev)
				}
				if _, ok := gm["matcher"]; ok {
					t.Fatalf("subagent-ctx-hook matcher = %v, want none", gm["matcher"])
				}
			}
		}
	}
	if found != 1 {
		t.Fatalf("subagent-ctx-hook groups = %d, want 1", found)
	}
	wd2 := t.TempDir()
	res, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd2, CLI: "codex", Lang: "zh"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.Enabled, "subagent-ctx-hook") {
		t.Fatalf("codex enabled = %v", res.Enabled)
	}
}

func TestWorkflowHooksInstalledAcrossTeamCLIs(t *testing.T) {
	useRepoHooks(t)
	for _, cli := range []string{"claudecode", "codex", "gemini", "grok", "dsh"} {
		t.Run(cli, func(t *testing.T) {
			o := AgentHookOptions{DataDir: t.TempDir(), WorkDir: t.TempDir(), CLI: cli}
			if cli == "dsh" {
				o.DSHHome = t.TempDir()
				o.DSHBridge = filepath.Join(t.TempDir(), "index.js")
				os.WriteFile(o.DSHBridge, []byte("export {}"), 0600)
			}
			got, err := EnableAgentHooks(o)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"bash-guard", "dispatch-review-guard", "codemap-inject", "codemap-fill"} {
				if !slices.Contains(got.Enabled, name) {
					t.Errorf("%s missing %s", cli, name)
				}
			}
			b, err := os.ReadFile(got.SettingsFile)
			if err != nil {
				t.Fatal(err)
			}
			if cli == "codex" {
				var settings struct {
					Hooks map[string][]struct {
						Matcher string `json:"matcher"`
						Hooks   []struct {
							Command string `json:"command"`
						} `json:"hooks"`
					} `json:"hooks"`
				}
				if err := json.Unmarshal(b, &settings); err != nil {
					t.Fatal(err)
				}
				found := false
				for _, group := range settings.Hooks["SubagentStart"] {
					for _, hook := range group.Hooks {
						if strings.Contains(hook.Command, "codemap-inject") {
							found = true
							if group.Matcher != "" {
								t.Fatal("map start must match every subagent type")
							}
						}
					}
				}
				if !found {
					t.Fatal("missing Codex SubagentStart map context")
				}
			}
			if cli == "gemini" && (strings.Contains(string(b), "SubagentStop") || !strings.Contains(string(b), "invoke_agent")) {
				t.Fatal(string(b))
			}
		})
	}
}

// fence-guard is on by default only for the CLIs whose adapter loads it (fenceGuardCLIs); Claude Code blocks natively.
func withoutFenceGuard(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "fence-guard" })
}

func TestFenceGuardDefaultsAndEnsure(t *testing.T) {
	useRepoHooks(t)
	data := t.TempDir()
	for _, cli := range []string{"claudecode", "codex", "grok", "kimi"} {
		o := AgentHookOptions{DataDir: data, WorkDir: t.TempDir(), CLI: cli}
		names, err := o.names()
		if err != nil || slices.Contains(names, "fence-guard") {
			t.Fatalf("%s default hooks = %v %v", cli, names, err)
		}
	}
	for _, cli := range fenceGuardCLIs {
		o := AgentHookOptions{DataDir: data, WorkDir: t.TempDir(), CLI: cli}
		if names, err := o.names(); err != nil || !slices.Contains(names, "fence-guard") {
			t.Fatalf("%s default hooks = %v %v", cli, names, err)
		}
	}
	// a CLI that does not take it is left alone; one that does gets it once
	wd := t.TempDir()
	if added, err := EnsureFenceAgentHook(data, "claudecode", wd); err != nil || added != nil {
		t.Fatalf("claudecode: %v %v", added, err)
	}
	if added, err := EnsureFenceAgentHook(data, "pi", wd); err != nil || !slices.Equal(added, []string{"fence-guard"}) {
		t.Fatalf("pi: %v %v", added, err)
	}
	if added, err := EnsureFenceAgentHook(data, "pi", wd); err != nil || added != nil {
		t.Fatalf("pi again: %v %v", added, err)
	}
	// a role that switched it off stays off
	off := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(AgentHookSwitchFile(off)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AgentHookSwitchFile(off), []byte(`{"off": ["fence-guard"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if added, err := EnsureFenceAgentHook(data, "pi", off); err != nil || added != nil {
		t.Fatalf("switched off: %v %v", added, err)
	}
}

// #2910: a persona holding an old (long) hook block gets this build's block at the next start, with the hooks
// it has on; a persona without the block is left alone.
func TestRefreshAgentHookRulesRewritesStaleBlock(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	persona := filepath.Join(wd, "CLAUDE.md")
	if err := os.WriteFile(persona, []byte("# 角色\n你是橘。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", Lang: "zh", Only: []string{"bash-guard"}}); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.ReadFile(persona)
	if err != nil {
		t.Fatal(err)
	}
	stale := WithHookRules(string(fresh), "## 工具拦截规则（hook）\n旧的长版开头。\n"+strings.Repeat("旧说明。\n", 200))
	if err := os.WriteFile(persona, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := RefreshAgentHookRules(data, "claudecode", wd)
	if err != nil || p != persona {
		t.Fatalf("refresh = %q, %v", p, err)
	}
	if got, _ := os.ReadFile(persona); string(got) != string(fresh) {
		t.Fatalf("persona after refresh:\n%s\nwant:\n%s", got, fresh)
	}
	if p, err := RefreshAgentHookRules(data, "claudecode", wd); err != nil || p != "" {
		t.Fatalf("second refresh = %q, %v (want no change)", p, err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "CLAUDE.md"), []byte("# 别的角色\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := RefreshAgentHookRules(data, "claudecode", other); err != nil || p != "" {
		t.Fatalf("persona without a block: %q, %v", p, err)
	}
}

// Compact rules mode keeps the non-bypass/user-only-switch constraints resident, leaves details in the existing
// full file, and RefreshAgentHookRules must preserve it instead of reinjecting the per-hook summary block.
func TestAgentHooksCompactRulesModePreservedOnRefresh(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	persona := filepath.Join(wd, "CLAUDE.md")
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", Lang: "en", Only: []string{"bash-guard"}, RulesMode: "compact"}
	if _, err := EnableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.ReadFile(persona)
	if err != nil {
		t.Fatal(err)
	}
	s := string(fresh)
	for _, want := range []string{personaRulesCompactMarker, "hook-rules.en.md", "Switch only when the user personally asks", "Enabled: bash-guard"} {
		if !strings.Contains(s, want) {
			t.Errorf("compact persona lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "foreground waiting") || strings.Contains(s, "pkill -f") {
		t.Fatalf("compact persona carries per-hook details:\n%s", s)
	}
	full, err := os.ReadFile(HookRulesFullPath(filepath.Join(data, "hooks"), "en"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(full), "pkill -f") {
		t.Fatalf("full hook rules lack details:\n%s", full)
	}

	// A stale compact block is refreshed to compact text, not to the full per-hook summary.
	stale := strings.Replace(s, "Hooks are installed.", "stale compact text.", 1)
	if err := os.WriteFile(persona, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := RefreshAgentHookRules(data, "claudecode", wd); err != nil || p != persona {
		t.Fatalf("refresh = %q, %v", p, err)
	}
	got, _ := os.ReadFile(persona)
	if string(got) != s {
		t.Fatalf("refresh did not restore compact block:\n%s\nwant:\n%s", got, s)
	}

	// Explicit full remains the escape hatch.
	o.RulesMode = "full"
	if _, err := EnableAgentHooks(o); err != nil {
		t.Fatal(err)
	}
	expanded, _ := os.ReadFile(persona)
	if strings.Contains(string(expanded), personaRulesCompactMarker) || !strings.Contains(string(expanded), "foreground waiting") {
		t.Fatalf("explicit full did not expand:\n%s", expanded)
	}
	if _, err := EnableAgentHooks(AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", RulesMode: "dense"}); err == nil {
		t.Fatal("invalid rules mode accepted")
	}
}

func TestAgentHooksCompactRulesModeChinese(t *testing.T) {
	useRepoHooks(t)
	data, wd := t.TempDir(), t.TempDir()
	o := AgentHookOptions{DataDir: data, WorkDir: wd, CLI: "claudecode", Lang: "zh", Only: []string{"bash-guard"}, RulesMode: "compact"}
	res, err := EnableAgentHooks(o)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(res.PersonaFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## 工具拦截规则（hook）", "hook-rules.zh.md", "已启用：bash-guard"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Chinese compact persona lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "{{ROLE}}") || strings.Contains(string(b), "{{FULL}}") {
		t.Fatalf("Chinese compact persona has unreplaced placeholders:\n%s", b)
	}
	if _, err := os.Stat(HookRulesFullPath(filepath.Join(data, "hooks"), "zh")); err != nil {
		t.Fatal(err)
	}
}
