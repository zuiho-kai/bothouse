package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// #2353: the one 安装 for an agent CLI, used by the admin setup wizard and, through /setup/cli/install, by the channel
// page (dsh/collab). The command comes from the same list both pages show (SupportedCLIs, i.e. cliSpecs); this runs
// it on the bridge machine and reports progress. Moved here from the DSH plugin's cli-install.mjs (#2348): Windows
// npm.cmd / winget, Antigravity, the newest output line, why it failed, the command to type by hand.
const cliInstallTimeout = 10 * time.Minute // 来源：与 dsh/collab/bridge.mjs INSTALL_TIMEOUT_MS（装桥下载约 40 MB，慢网 10 分钟）同值

const (
	agyWingetArgs   = "install -e --id Google.AntigravityCLI --accept-source-agreements --accept-package-agreements" // Antigravity CLI on Windows
	maxInstallLines = 500                                                                                            // 只留最近这些行：够找失败原因，不无限涨
)

// cliInstallView is what both pages read: state idle | running | done | failed, seconds so far, the newest output
// line, why it failed, and the command to type when the button cannot do it.
type cliInstallView struct {
	State    string `json:"state"`
	ElapsedS int64  `json:"elapsed_s"`
	Line     string `json:"line"`
	Error    string `json:"error"`
	Typed    string `json:"typed"`
}

type cliInstallJob struct {
	state   string
	started time.Time
	ended   time.Time
	lines   []string
	partial string
	err     string
}

// add takes the command's output: split into lines (\n, \r\n, or \r of a progress bar), colour codes dropped.
func (j *cliInstallJob) add(p []byte) {
	text := j.partial + string(p)
	parts := lineBreak.Split(text, -1)
	j.partial = parts[len(parts)-1]
	for _, raw := range parts[:len(parts)-1] {
		l := strings.TrimSpace(ansiCodes.ReplaceAllString(raw, ""))
		if l != "" {
			j.lines = append(j.lines, l)
		}
	}
	if len(j.lines) > maxInstallLines {
		j.lines = j.lines[len(j.lines)-maxInstallLines:]
	}
}

var lineBreak = regexp.MustCompile(`\r\n|\n|\r`)

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// cliInstallPlan is what to run: Name+Args, or Err (Chinese, shown as is) when it cannot run here. CmdLine, when set,
// is the exact Windows command line (cmd.exe needs its own quoting).
type cliInstallPlan struct {
	Name    string
	Args    []string
	CmdLine string
	Err     string
}

// planCLIInstall turns a cliSpecs install line into a command for goos: "npm i -g <pkgs>" through npm (through cmd.exe
// on Windows, a .cmd cannot be started directly), "… | bash" through bash (not on Windows), and Antigravity CLI through
// winget on Windows. npm is the path to npm ("" = none found).
func planCLIInstall(agentType, install, goos, npm string) cliInstallPlan {
	win := goos == "windows"
	if agentType == "antigravity" && win {
		return cliInstallPlan{Name: "winget", Args: strings.Fields(agyWingetArgs)}
	}
	switch {
	case strings.HasPrefix(install, "npm i -g "):
		if npm == "" {
			return cliInstallPlan{Err: "这台电脑上没找到 npm（装 Node.js 时自带）"}
		}
		args := append([]string{"i", "-g"}, strings.Fields(strings.TrimPrefix(install, "npm i -g "))...)
		args = append(args, "--no-fund", "--no-audit", "--loglevel=http")
		if win {
			// The extra outer quotes are what `cmd /s /c` strips; the ones around npm.cmd's path (it may hold spaces) stay.
			line := `"` + `"` + npm + `" ` + strings.Join(args, " ") + `"`
			return cliInstallPlan{Name: "cmd.exe", Args: []string{"/d", "/s", "/c", line}, CmdLine: "cmd.exe /d /s /c " + line}
		}
		return cliInstallPlan{Name: npm, Args: args}
	case strings.HasSuffix(install, "| bash") || strings.HasSuffix(install, "| sh"):
		if win {
			return cliInstallPlan{Err: "这个命令行没有 Windows 一键安装，请按官方说明安装"}
		}
		return cliInstallPlan{Name: "/bin/bash", Args: []string{"-c", install}}
	}
	return cliInstallPlan{Err: "这个命令行没有一键安装，请按官方说明安装"}
}

// windowsTyped: the official Windows install of CLIs whose usual line is a bash script (cursor.com/install,
// docs.devin.ai/cli), written so it works from cmd and PowerShell alike.
var windowsTyped = map[string]string{
	"antigravity": "winget " + agyWingetArgs,
	"cursor":      `powershell -c "irm 'https://cursor.com/install?win32=true' | iex"`,
	"devin":       `powershell -c "irm https://static.devin.ai/cli/setup.ps1 | iex"`,
}

// typedCLIInstall: the install as typed in a terminal of goos, shown by the pages (SupportedCLIs).
func typedCLIInstall(agentType, install, goos string) string {
	if w := windowsTyped[agentType]; w != "" && goos == "windows" {
		return w
	}
	return install
}

var (
	failLine   = regexp.MustCompile(`(?i)\berror\b|ERR!|\[ERROR\]`)
	failSkip   = regexp.MustCompile(`A complete log of this run|^npm (error|ERR!)\s*$`)
	failStrong = regexp.MustCompile(`EACCES|EPERM|ENOTFOUND|ETIMEDOUT|\[ERROR\]`)
)

// whyCLIInstallFailed: the line that says why it failed: a permission / network error, else the first "error" line
// (npm's "npm error …", the script's [ERROR]), else the last line.
func whyCLIInstallFailed(lines []string) string {
	var bad []string
	for _, l := range lines {
		if failLine.MatchString(l) && !failSkip.MatchString(l) {
			bad = append(bad, l)
		}
	}
	for _, l := range bad {
		if failStrong.MatchString(l) {
			return l
		}
	}
	if len(bad) > 0 {
		return bad[0]
	}
	if len(lines) > 0 {
		return lines[len(lines)-1]
	}
	return ""
}

// cliInstaller runs one install per CLI at a time. goos, findNPM, run and now are the machine; tests swap them.
type cliInstaller struct {
	mu      sync.Mutex
	jobs    map[string]*cliInstallJob
	goos    string
	findNPM func() string
	run     func(ctx context.Context, p cliInstallPlan, sink io.Writer) error
	now     func() time.Time
	timeout time.Duration
	getenv  func(string) string
}

// codexNoNetMarkers: Codex sets one of these on every command it runs in a sandbox without network:
// SBX_NONET_ACTIVE (Windows, codex-rs windows-sandbox-rs/src/env.rs apply_no_network_to_env, together with
// NPM_CONFIG_OFFLINE=true, a dead proxy and a restricted token that cannot write the npm cache or run winget) and
// CODEX_SANDBOX_NETWORK_DISABLED (codex-rs core/src/spawn.rs, macOS / Linux). Codex's own tests check the same
// variable to skip what needs network.
var codexNoNetMarkers = []string{"SBX_NONET_ACTIVE", "CODEX_SANDBOX_NETWORK_DISABLED"}

// CodexSandboxNoNetwork names the marker when this process runs inside Codex's no-network sandbox, else "".
func CodexSandboxNoNetwork(getenv func(string) string) string {
	for _, k := range codexNoNetMarkers {
		if getenv(k) == "1" {
			return k
		}
	}
	return ""
}

// SandboxStartRefusal: #2373 why a bridge does not start inside that sandbox, written for the agent that ran it (an
// AI told to install bothouse runs it from its own shell). Codex then asks the user to rerun the command outside the
// sandbox, which is where it works.
func SandboxStartRefusal(marker string) string {
	return "bothouse: 不在 AI 的沙箱里启动（" + marker + "=1）。沙箱断网、不让装软件，在这里起来的 bothouse 连不上平台，也装不了命令行。\n" +
		"给 AI：请用沙箱外的权限重新运行同一条命令（Codex：申请提权 require_escalated；Claude Code：dangerouslyDisableSandbox）；做不到就请用户在自己新开的终端里运行 bothouse。\n" +
		"For AI agents: bothouse does not start inside your sandbox (" + marker + "=1): no network, no installs. Run the same command again outside the sandbox (Codex: request escalated permissions; Claude Code: dangerouslyDisableSandbox), or ask the user to run bothouse in their own terminal.\n"
}

// cliInstallBlocked: #2366 (user 12-05 Windows「npm error ENOTCACHED」, Antigravity「exit status 0x8a150001」): a bridge
// started from a Codex shell runs inside Codex's sandbox, and so does every install it starts: npm says ENOTCACHED
// (offline mode), with offline off it gets EPERM on its cache, winget ends 0x8a150001. No install can work from
// there, so it is not tried; the reason says what to do instead. (#2373: such a bridge no longer starts at all; this
// stays for a bridge started by an older install that is already running there.)
func cliInstallBlocked(getenv func(string) string) string {
	if m := CodexSandboxNoNetwork(getenv); m != "" {
		return "bothouse 是在 Codex 的沙箱里启动的（" + m + "=1），沙箱不让装软件。请关掉这个 bothouse，在开始菜单或新开的终端里运行 bothouse 再点安装"
	}
	return ""
}

func newCLIInstaller() *cliInstaller {
	return &cliInstaller{jobs: map[string]*cliInstallJob{}, goos: runtime.GOOS, findNPM: findNPM, run: runCLIInstall, now: time.Now, timeout: cliInstallTimeout, getenv: os.Getenv}
}

var cliInstalls = newCLIInstaller()

type lockedSink struct {
	mu  *sync.Mutex
	job *cliInstallJob
}

func (s lockedSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.job.add(p)
	s.mu.Unlock()
	return len(p), nil
}

func installOf(agentType string) (string, bool) {
	for _, c := range SupportedCLIs() {
		if c.AgentType == agentType {
			return c.Install, true
		}
	}
	return "", false
}

// view is the job as the pages see it (idle = none started since the bridge started).
func (c *cliInstaller) view(agentType, install string) cliInstallView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked(agentType, install)
}

func (c *cliInstaller) viewLocked(agentType, install string) cliInstallView {
	v := cliInstallView{State: "idle", Typed: typedCLIInstall(agentType, install, c.goos)}
	j := c.jobs[agentType]
	if j == nil {
		return v
	}
	end := j.ended
	if j.state == "running" {
		end = c.now()
	}
	v.State, v.ElapsedS, v.Error = j.state, int64(end.Sub(j.started).Seconds()+0.5), j.err
	if n := len(j.lines); n > 0 {
		v.Line = j.lines[n-1]
	}
	return v
}

// start begins the install of agentType (a second call while one runs returns the running one) and returns its view.
func (c *cliInstaller) start(agentType, install string) cliInstallView {
	c.mu.Lock()
	defer c.mu.Unlock()
	if j := c.jobs[agentType]; j != nil && j.state == "running" {
		return c.viewLocked(agentType, install)
	}
	job := &cliInstallJob{state: "running", started: c.now()}
	c.jobs[agentType] = job
	plan := planCLIInstall(agentType, install, c.goos, "")
	if strings.HasPrefix(install, "npm i -g ") {
		plan = planCLIInstall(agentType, install, c.goos, c.findNPM())
	}
	if c.getenv != nil && plan.Err == "" {
		plan.Err = cliInstallBlocked(c.getenv)
	}
	if plan.Err != "" {
		job.state, job.err, job.ended = "failed", plan.Err, c.now()
		return c.viewLocked(agentType, install)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
		defer cancel()
		err := c.run(ctx, plan, lockedSink{&c.mu, job})
		c.mu.Lock()
		defer c.mu.Unlock()
		job.ended = c.now()
		if len(job.partial) > 0 {
			job.add([]byte("\n"))
		}
		switch {
		case err == nil:
			job.state = "done"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			job.state, job.err = "failed", "等了太久还没装完，已停下"
		case errors.Is(err, exec.ErrNotFound):
			job.state, job.err = "failed", "这台电脑上没有 "+plan.Name
		default:
			job.state, job.err = "failed", whyCLIInstallFailed(job.lines)
			if job.err == "" {
				job.err = err.Error()
			}
		}
	}()
	return c.viewLocked(agentType, install)
}

// runCLIInstall runs the plan on this machine. npm starts with `#!/usr/bin/env node`: npm's own folder and the usual
// install dirs go on PATH.
func runCLIInstall(ctx context.Context, p cliInstallPlan, sink io.Writer) error {
	cmd := exec.CommandContext(ctx, p.Name, p.Args...)
	if p.CmdLine != "" {
		setVerbatimCmdLine(cmd, p.CmdLine)
	}
	dirs := extraBinDirs()
	if p.Name != "cmd.exe" && filepath.IsAbs(p.Name) {
		dirs = append([]string{filepath.Dir(p.Name)}, dirs...)
	}
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator))+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = sink, sink
	return cmd.Run()
}

func findNPM() string {
	if p, err := exec.LookPath("npm"); err == nil {
		return p
	}
	names := []string{"npm"}
	if runtime.GOOS == "windows" {
		names = []string{"npm.cmd", "npm.exe"}
	}
	for _, d := range extraBinDirs() {
		for _, n := range names {
			if fileExists(filepath.Join(d, n)) {
				return filepath.Join(d, n)
			}
		}
	}
	return ""
}

// handleSetupCLIInstall: POST {agent_type} starts the install, GET ?agent_type= reads it. Both answer cliInstallView.
func (m *ManagementServer) handleSetupCLIInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentType string `json:"agent_type"`
	}
	if r.Method == http.MethodGet {
		req.AgentType = r.URL.Query().Get("agent_type")
	} else if !decodeBody(w, r, &req) {
		return
	}
	install, ok := installOf(req.AgentType)
	if !ok {
		mgmtError(w, http.StatusBadRequest, "不认识这个命令行："+req.AgentType)
		return
	}
	if r.Method == http.MethodGet {
		mgmtJSON(w, http.StatusOK, cliInstalls.view(req.AgentType, install))
		return
	}
	mgmtJSON(w, http.StatusOK, cliInstalls.start(req.AgentType, install))
}
