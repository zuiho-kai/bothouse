package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

const (
	doctorStatusOK   = "ok"
	doctorStatusWarn = "warn"
	doctorStatusFail = "fail"
)

type doctorProcInfo struct {
	PID     int    `json:"pid"`
	PPID    int    `json:"ppid"`
	Stat    string `json:"stat"`
	Elapsed string `json:"elapsed"`
	Command string `json:"command"`
}

type doctorOptions struct {
	ConfigPath      string
	DataDir         string
	Fix             bool
	JSON            bool
	GateURL         string
	RerankURL       string
	MgmtURL         string
	MgmtToken       string
	LaunchAgentsDir string
	LaunchdLabel    string
	HTTPTimeout     time.Duration
}

type doctorCheckResult struct {
	ID         string         `json:"id"`
	Category   string         `json:"category"`
	Status     string         `json:"status"`
	Summary    string         `json:"summary"`
	Details    []string       `json:"details,omitempty"`
	Fixable    bool           `json:"fixable,omitempty"`
	FixApplied []string       `json:"fix_applied,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

type doctorSummary struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

type doctorReport struct {
	GeneratedAt string              `json:"generated_at"`
	ConfigPath  string              `json:"config_path"`
	DataDir     string              `json:"data_dir"`
	FixMode     bool                `json:"fix_mode"`
	Summary     doctorSummary       `json:"summary"`
	Checks      []doctorCheckResult `json:"checks"`
}

var doctorListProcesses = listSystemProcesses

// runDoctor dispatches `bothouse doctor [flags]` and `bothouse doctor user-isolation [flags]`.
func runDoctor(args []string) {
	if len(args) > 0 && args[0] == "user-isolation" {
		runDoctorUserIsolation(args[1:])
		return
	}
	if len(args) > 0 && (isHelpArg(args[0]) || args[0] == "help") {
		printDoctorUsage(os.Stdout)
		return
	}

	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { printDoctorUsage(os.Stderr) }
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover)")
	dataDirFlag := fs.String("data-dir", "", "override data directory")
	jsonOut := fs.Bool("json", false, "emit structured JSON diagnostic report")
	fixMode := fs.Bool("fix", false, "apply explicit whitelisted safe reversible fixes only")
	gateURL := fs.String("gate-url", "", "override Gate HTTP base URL (default: http://127.0.0.1:<gate.port>)")
	rerankURL := fs.String("rerank-url", "", "override Rerank/Embed HTTP base URL (default: gate.vector_url or http://127.0.0.1:9932)")
	mgmtURL := fs.String("mgmt-url", "", "override Management API base URL (default: from [management])")
	mgmtToken := fs.String("mgmt-token", "", "override Management API bearer token")
	launchDir := fs.String("launch-agents-dir", "", "override macOS LaunchAgents directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unknown doctor subcommand %q\n", fs.Arg(0))
		printDoctorUsage(os.Stderr)
		os.Exit(2)
	}

	cfgPath := resolveConfigPath(*cfgFlag)
	report := runDoctorDiagnostics(doctorOptions{
		ConfigPath:      cfgPath,
		DataDir:         *dataDirFlag,
		Fix:             *fixMode,
		JSON:            *jsonOut,
		GateURL:         *gateURL,
		RerankURL:       *rerankURL,
		MgmtURL:         *mgmtURL,
		MgmtToken:       *mgmtToken,
		LaunchAgentsDir: *launchDir,
	})

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		printDoctorHumanReport(os.Stdout, report)
	}

	if report.Summary.Fail > 0 {
		os.Exit(1)
	}
}

func printDoctorUsage(out io.Writer) {
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  bothouse doctor [flags]")
	fmt.Fprintln(out, "  bothouse doctor user-isolation [flags]")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Flags:")
	fmt.Fprintln(out, "  --config <path>            Path to config.toml (default: auto-discover)")
	fmt.Fprintln(out, "  --data-dir <path>          Override data directory")
	fmt.Fprintln(out, "  --json                     Output structured JSON report")
	fmt.Fprintln(out, "  --fix                      Apply explicit whitelisted safe reversible fixes only")
	fmt.Fprintln(out, "  --gate-url <url>           Override Gate URL (default: http://127.0.0.1:9930)")
	fmt.Fprintln(out, "  --rerank-url <url>         Override Rerank/Embed URL (default: http://127.0.0.1:9932)")
	fmt.Fprintln(out, "  --mgmt-url <url>           Override Management API URL")
	fmt.Fprintln(out, "  --mgmt-token <token>       Override Management API bearer token")
	fmt.Fprintln(out, "  --launch-agents-dir <dir>  Override macOS LaunchAgents directory")
	fmt.Fprintln(out, "")
	fmt.Fprintln(out, "Subcommands:")
	fmt.Fprintln(out, "  user-isolation             Audit run_as_user projects and emit an isolation report")
}

func printDoctorHumanReport(out io.Writer, report doctorReport) {
	fmt.Fprintf(out, "bothouse doctor report (%s)\n", report.GeneratedAt)
	fmt.Fprintf(out, "  config:   %s\n", report.ConfigPath)
	fmt.Fprintf(out, "  data_dir: %s\n", report.DataDir)
	if report.FixMode {
		fmt.Fprintln(out, "  mode:     fix (explicit whitelisted reversible actions only)")
	} else {
		fmt.Fprintln(out, "  mode:     read-only")
	}
	fmt.Fprintln(out, "")
	for _, c := range report.Checks {
		tag := strings.ToUpper(c.Status)
		fmt.Fprintf(out, "[%-4s] %-28s %s\n", tag, c.Category, c.Summary)
		for _, d := range c.Details {
			fmt.Fprintf(out, "       - %s\n", d)
		}
		for _, f := range c.FixApplied {
			fmt.Fprintf(out, "       [fixed] %s\n", f)
		}
	}
	fmt.Fprintf(out, "\nSummary: %d ok, %d warn, %d fail\n", report.Summary.OK, report.Summary.Warn, report.Summary.Fail)
}

func runDoctorDiagnostics(opts doctorOptions) doctorReport {
	if opts.HTTPTimeout <= 0 {
		opts.HTTPTimeout = 2 * time.Second
	}
	cfg, cfgErr := config.ValidateConfigFile(opts.ConfigPath, false)
	if cfg == nil && opts.ConfigPath != "" {
		// Fall back to permissive parse so other diagnostic checks still see data_dir/projects.
		cfg, _ = config.ValidateConfigFile(opts.ConfigPath, true)
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" && cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		dataDir = expandDoctorPath(cfg.DataDir)
	}
	if dataDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dataDir = ccconnect.DataDir(home)
		}
	}

	var knownTokens []string
	if t := strings.TrimSpace(opts.MgmtToken); t != "" {
		knownTokens = append(knownTokens, t)
	}
	if cfg != nil && strings.TrimSpace(cfg.Management.Token) != "" {
		knownTokens = append(knownTokens, strings.TrimSpace(cfg.Management.Token))
	}

	checks := []doctorCheckResult{
		doctorCheckProcesses(knownTokens...),
		doctorCheckDanglingSymlinks(dataDir, cfg),
		doctorCheckDeadChannels(dataDir, cfg, opts),
		doctorCheckGateAndRerank(cfg, opts),
		doctorCheckConfigSchemaAndDrift(opts.ConfigPath, cfg, cfgErr, opts),
		doctorCheckBinaryAndLaunchAgent(opts),
	}

	var sum doctorSummary
	for _, c := range checks {
		switch c.Status {
		case doctorStatusOK:
			sum.OK++
		case doctorStatusWarn:
			sum.Warn++
		case doctorStatusFail:
			sum.Fail++
		}
	}
	return doctorReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		ConfigPath:  opts.ConfigPath,
		DataDir:     dataDir,
		FixMode:     opts.Fix,
		Summary:     sum,
		Checks:      checks,
	}
}

func expandDoctorPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	} else if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

// 1. Orphan / zombie / stale related processes (report-only; never kills active processes).
func doctorCheckProcesses(knownTokens ...string) doctorCheckResult {
	res := doctorCheckResult{
		ID:       "orphan_processes",
		Category: "Orphan & Stale Processes",
		Status:   doctorStatusOK,
	}
	procs, err := doctorListProcesses()
	if err != nil {
		res.Status = doctorStatusWarn
		res.Summary = "unable to inspect process table"
		res.Details = []string{err.Error()}
		return res
	}

	selfPID := os.Getpid()
	var details []string
	var gateProcs []doctorProcInfo
	for _, pr := range procs {
		if pr.PID == selfPID {
			continue
		}
		cmd := pr.Command
		lower := strings.ToLower(cmd)
		related := strings.Contains(lower, "bothouse") ||
			strings.Contains(lower, "cc-connect") ||
			strings.Contains(lower, "gate.py") ||
			strings.Contains(lower, "embed_svc.py")
		if !related {
			continue
		}
		if strings.Contains(strings.ToUpper(pr.Stat), "Z") {
			safeCmd := truncateDoctorStr(redactDoctorCommand(cmd, knownTokens...), 140)
			details = append(details, fmt.Sprintf("zombie process pid=%d ppid=%d elapsed=%s cmd=%s", pr.PID, pr.PPID, pr.Elapsed, safeCmd))
			continue
		}
		if strings.Contains(lower, ".test") || strings.Contains(lower, "iso-check") || strings.Contains(lower, "testhold") {
			safeCmd := truncateDoctorStr(redactDoctorCommand(cmd, knownTokens...), 140)
			details = append(details, fmt.Sprintf("stale test/hold process pid=%d ppid=%d elapsed=%s cmd=%s", pr.PID, pr.PPID, pr.Elapsed, safeCmd))
		}
		if strings.Contains(lower, "gate.py") {
			gateProcs = append(gateProcs, pr)
		}
	}
	if len(gateProcs) > 1 {
		pids := make([]string, len(gateProcs))
		for i, gp := range gateProcs {
			pids[i] = strconv.Itoa(gp.PID)
		}
		details = append(details, fmt.Sprintf("multiple concurrent gate.py processes detected (pids: %s)", strings.Join(pids, ", ")))
	}

	if len(details) > 0 {
		res.Status = doctorStatusWarn
		res.Summary = fmt.Sprintf("%d suspect process finding(s) reported (read-only; no processes killed)", len(details))
		res.Details = details
		return res
	}
	res.Summary = "no zombie, stale test/hold, or duplicate gate processes detected"
	return res
}

func listSystemProcesses() ([]doctorProcInfo, error) {
	if runtime.GOOS == "windows" {
		return nil, nil
	}
	out, err := exec.Command("ps", "-eo", "pid=,ppid=,stat=,etime=,command=").Output()
	if err != nil {
		return nil, err
	}
	var procs []doctorProcInfo
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, doctorProcInfo{
			PID:     pid,
			PPID:    ppid,
			Stat:    fields[2],
			Elapsed: fields[3],
			Command: strings.Join(fields[4:], " "),
		})
	}
	return procs, nil
}

func redactDoctorCommand(cmd string, knownTokens ...string) string {
	fields := strings.Fields(cmd)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		lower := strings.ToLower(f)
		if eq := strings.IndexByte(f, '='); eq > 0 {
			k := strings.ToLower(f[:eq])
			if isSensitiveArgName(k) {
				fields[i] = f[:eq+1] + "[REDACTED]"
				continue
			}
		}
		if strings.HasPrefix(lower, "-") && isSensitiveArgName(strings.TrimLeft(lower, "-")) {
			if i+1 < len(fields) {
				fields[i+1] = "[REDACTED]"
				i++
			}
		}
	}
	out := strings.Join(fields, " ")
	for _, tok := range knownTokens {
		out = core.RedactToken(out, tok)
	}
	return out
}

func isSensitiveArgName(name string) bool {
	return strings.Contains(name, "token") ||
		strings.Contains(name, "secret") ||
		strings.Contains(name, "password") ||
		strings.Contains(name, "passwd") ||
		strings.Contains(name, "api-key") ||
		strings.Contains(name, "apikey") ||
		strings.Contains(name, "auth")
}

// 2. Dangling symlinks under usage / session / workspace configured paths.
func doctorCheckDanglingSymlinks(dataDir string, cfg *config.Config) doctorCheckResult {
	res := doctorCheckResult{
		ID:       "dangling_symlinks",
		Category: "Dangling Symlinks",
		Status:   doctorStatusOK,
	}
	rootsSet := make(map[string]bool)
	addRoot := func(p string) {
		p = expandDoctorPath(p)
		if p == "" {
			return
		}
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			rootsSet[filepath.Clean(p)] = true
		}
	}
	if dataDir != "" {
		addRoot(dataDir)
	}
	if cfg != nil {
		for _, proj := range cfg.Projects {
			if proj.BaseDir != "" {
				addRoot(proj.BaseDir)
			}
			if wd, ok := proj.Agent.Options["work_dir"].(string); ok && wd != "" {
				addRoot(wd)
			}
		}
	}
	roots := make([]string, 0, len(rootsSet))
	for r := range rootsSet {
		roots = append(roots, r)
	}
	sort.Strings(roots)

	var broken []string
	seen := make(map[string]bool)
	for _, root := range roots {
		scanDanglingSymlinks(root, 0, 3, seen, &broken)
	}
	sort.Strings(broken)
	if len(broken) > 0 {
		res.Status = doctorStatusWarn
		res.Summary = fmt.Sprintf("found %d dangling symlink(s) across %d configured path(s)", len(broken), len(roots))
		res.Details = broken
		return res
	}
	res.Summary = fmt.Sprintf("no dangling symlinks found across %d path(s)", len(roots))
	return res
}

func scanDanglingSymlinks(dir string, depth, maxDepth int, seen map[string]bool, broken *[]string) {
	if depth > maxDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		name := ent.Name()
		if name == ".git" || name == "node_modules" || name == ".work" {
			continue
		}
		full := filepath.Join(dir, name)
		if seen[full] {
			continue
		}
		seen[full] = true
		info, err := os.Lstat(full)
		if err != nil {
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if _, statErr := os.Stat(full); statErr != nil && os.IsNotExist(statErr) {
				target, _ := os.Readlink(full)
				*broken = append(*broken, fmt.Sprintf("%s -> %s (broken target)", full, target))
			}
			continue
		}
		if info.IsDir() && depth < maxDepth {
			scanDanglingSymlinks(full, depth+1, maxDepth, seen, broken)
		}
	}
}

// 3. Dead channels / invalid targets (404 persisted jobs, unregistered platforms, misplaced admin_from).
func doctorCheckDeadChannels(dataDir string, cfg *config.Config, opts doctorOptions) doctorCheckResult {
	fix := opts.Fix
	res := doctorCheckResult{
		ID:       "dead_channels",
		Category: "Dead Channels & Targets",
		Status:   doctorStatusOK,
	}
	var details []string
	var fixes []string
	hasFail := false

	// Whitelisted safe additive fix: ensure dataDir and sessions dir exist.
	if fix && dataDir != "" {
		sessDir := filepath.Join(dataDir, "sessions")
		if _, err := os.Stat(sessDir); os.IsNotExist(err) {
			if mkErr := os.MkdirAll(sessDir, 0o755); mkErr == nil {
				fixes = append(fixes, fmt.Sprintf("created missing sessions directory %s", sessDir))
			} else {
				details = append(details, fmt.Sprintf("failed to create sessions directory %s: %v", sessDir, mkErr))
			}
		}
	}

	knownProjects := make(map[string]map[string]bool)
	registeredPlatforms := make(map[string]bool)
	for _, p := range core.ListRegisteredPlatforms() {
		registeredPlatforms[strings.ToLower(p)] = true
	}

	if cfg != nil {
		for _, proj := range cfg.Projects {
			plats := make(map[string]bool)
			for _, pl := range proj.Platforms {
				if pl.Disabled {
					continue
				}
				pt := strings.ToLower(strings.TrimSpace(pl.Type))
				plats[pt] = true
				if len(registeredPlatforms) > 0 && pt != "" && !registeredPlatforms[pt] {
					hasFail = true
					details = append(details, fmt.Sprintf("project %q configures unregistered platform %q", proj.Name, pl.Type))
				}
			}
			knownProjects[proj.Name] = plats
		}
		for _, misplaced := range config.MisplacedAdminFrom(cfg) {
			details = append(details, fmt.Sprintf("misplaced admin_from under platform options (%s); move to [[projects]] level", misplaced))
		}
	}

	// Inspect persisted crons/jobs.json for confirmed dead 404 channels or orphaned projects.
	// Only confirmed dead-channel 404 cron jobs are eligible for automatic --fix disabling;
	// missing-project jobs are report-only.
	if dataDir != "" {
		cronPath := filepath.Join(dataDir, "crons", "jobs.json")
		if raw, err := os.ReadFile(cronPath); err == nil {
			var jobs []core.CronJob
			if err := json.Unmarshal(raw, &jobs); err == nil {
				var deadIndices []int
				for i, j := range jobs {
					if !j.Enabled {
						continue
					}
					if isDead404Error(j.LastError) {
						deadIndices = append(deadIndices, i)
						details = append(details, fmt.Sprintf("cron job %q (project=%s session=%s): last_error indicates dead/404 channel (%s)", j.ID, j.Project, j.SessionKey, truncateDoctorStr(j.LastError, 100)))
					} else if len(knownProjects) > 0 && j.Project != "" {
						if _, exists := knownProjects[j.Project]; !exists {
							details = append(details, fmt.Sprintf("cron job %q (project=%s session=%s): project %q is not present in config.toml (report-only)", j.ID, j.Project, j.SessionKey, j.Project))
						}
					}
				}
				if len(deadIndices) > 0 {
					res.Fixable = true
					if fix {
						mgmtBase, mgmtToken := resolveDoctorMgmtEndpoint(cfg, opts)
						if mgmtBase != "" && isDoctorMgmtReachable(mgmtBase, mgmtToken, opts.HTTPTimeout) {
							// Coordinate disables through the live daemon's cron API so the
							// in-memory scheduler does not keep firing or overwrite jobs.json.
							disabledIDs := make([]string, 0, len(deadIndices))
							for _, idx := range deadIndices {
								id := jobs[idx].ID
								if err := disableCronJobViaMgmt(mgmtBase, mgmtToken, id, opts.HTTPTimeout); err != nil {
									details = append(details, fmt.Sprintf("failed to disable dead-channel cron job %q via live management API: %v", id, err))
								} else {
									disabledIDs = append(disabledIDs, id)
								}
							}
							if len(disabledIDs) > 0 {
								fixes = append(fixes, fmt.Sprintf("disabled dead-channel cron job(s) via live management API: %s", strings.Join(disabledIDs, ", ")))
							}
						} else {
							bakPath := fmt.Sprintf("%s.bak.%s", cronPath, time.Now().UTC().Format("20060102T150405Z"))
							if wErr := os.WriteFile(bakPath, raw, 0o600); wErr != nil {
								details = append(details, fmt.Sprintf("failed to write reversible backup %s: %v", bakPath, wErr))
							} else {
								disabledIDs := make([]string, 0, len(deadIndices))
								for _, idx := range deadIndices {
									jobs[idx].Enabled = false
									disabledIDs = append(disabledIDs, jobs[idx].ID)
								}
								if updated, mErr := json.MarshalIndent(jobs, "", "  "); mErr != nil {
									details = append(details, fmt.Sprintf("failed to encode updated %s: %v", cronPath, mErr))
								} else if wErr := os.WriteFile(cronPath, updated, 0o600); wErr != nil {
									details = append(details, fmt.Sprintf("failed to write updated %s: %v", cronPath, wErr))
								} else {
									fixes = append(fixes, fmt.Sprintf("backed up %s -> %s and disabled dead-target cron job(s): %s", cronPath, bakPath, strings.Join(disabledIDs, ", ")))
								}
							}
						}
					}
				}
			} else {
				details = append(details, fmt.Sprintf("unable to parse %s: %v", cronPath, err))
			}
		} else if !os.IsNotExist(err) {
			details = append(details, fmt.Sprintf("unable to read %s: %v", cronPath, err))
		}

		// Inspect team_workspaces.json for stuck release_pending records.
		twPath := filepath.Join(dataDir, "team_workspaces.json")
		if raw, err := os.ReadFile(twPath); err == nil {
			var tw struct {
				Parents    map[string][]core.TeamWorkspace `json:"parents"`
				Workspaces map[string][]core.TeamWorkspace `json:"workspaces"`
				Pool       map[string][]core.TeamWorkspace `json:"pool"`
			}
			if err := json.Unmarshal(raw, &tw); err == nil {
				for owner, list := range tw.Parents {
					for _, ws := range list {
						if ws.ReleasePending {
							details = append(details, fmt.Sprintf("team_workspaces.json: workspace %q (%s) under parent %s has release_pending=true", ws.Name, ws.ID, owner))
						}
					}
				}
				for owner, list := range tw.Workspaces {
					for _, ws := range list {
						if ws.ReleasePending {
							details = append(details, fmt.Sprintf("team_workspaces.json: workspace %q (%s) under %s has release_pending=true", ws.Name, ws.ID, owner))
						}
					}
				}
				for plat, list := range tw.Pool {
					for _, ws := range list {
						if ws.ReleasePending {
							details = append(details, fmt.Sprintf("team_workspaces.json: pooled workspace %q (%s) on %s has release_pending=true", ws.Name, ws.ID, plat))
						}
					}
				}
			} else {
				details = append(details, fmt.Sprintf("unable to parse %s: %v", twPath, err))
			}
		} else if !os.IsNotExist(err) {
			details = append(details, fmt.Sprintf("unable to read %s: %v", twPath, err))
		}
	}

	res.FixApplied = fixes
	res.Details = details
	if hasFail {
		res.Status = doctorStatusFail
		res.Summary = fmt.Sprintf("found %d invalid platform or dead target issue(s)", len(details))
	} else if len(details) > 0 {
		res.Status = doctorStatusWarn
		res.Summary = fmt.Sprintf("found %d dead channel or stale target warning(s)", len(details))
	} else {
		res.Summary = "all configured platforms and persisted targets look valid"
	}
	return res
}

func resolveDoctorMgmtEndpoint(cfg *config.Config, opts doctorOptions) (string, string) {
	mgmtBase := strings.TrimRight(strings.TrimSpace(opts.MgmtURL), "/")
	token := strings.TrimSpace(opts.MgmtToken)
	if mgmtBase == "" && cfg != nil && cfg.Management.Enabled != nil && *cfg.Management.Enabled {
		host := strings.TrimSpace(cfg.Management.Host)
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		port := cfg.Management.Port
		if port <= 0 {
			port = 9820
		}
		mgmtBase = fmt.Sprintf("http://%s:%d", host, port)
		if token == "" {
			token = cfg.Management.Token
		}
	}
	return mgmtBase, token
}

func isDoctorMgmtReachable(mgmtBase, token string, timeout time.Duration) bool {
	if mgmtBase == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, mgmtBase+"/api/v1/status", nil)
	if err != nil {
		return false
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func disableCronJobViaMgmt(mgmtBase, token, jobID string, timeout time.Duration) error {
	req, err := http.NewRequest(http.MethodPatch, mgmtBase+"/api/v1/cron/"+jobID, strings.NewReader(`{"enabled":false}`))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func isDead404Error(errMsg string) bool {
	if errMsg == "" {
		return false
	}
	lower := strings.ToLower(errMsg)
	return strings.Contains(lower, "unknown channel") ||
		strings.Contains(lower, "channel not found") ||
		strings.Contains(lower, "chat not found") ||
		strings.Contains(lower, "10003") ||
		strings.Contains(lower, "http 404") ||
		strings.Contains(lower, "status 404") ||
		strings.Contains(lower, "status code 404") ||
		strings.Contains(lower, "404 not found") ||
		strings.Contains(lower, "code\":10003") ||
		strings.Contains(lower, "code\": 10003")
}

// 4. Gate (127.0.0.1:9930) & Rerank/Embed (127.0.0.1:9932/health) connectivity & ready check.
func doctorCheckGateAndRerank(cfg *config.Config, opts doctorOptions) doctorCheckResult {
	res := doctorCheckResult{
		ID:       "gate_rerank_health",
		Category: "Gate & Rerank Health",
		Status:   doctorStatusOK,
		Metadata: map[string]any{},
	}

	gateBase := strings.TrimRight(strings.TrimSpace(opts.GateURL), "/")
	gateRequired := false
	if gateBase == "" {
		port := 9930
		if cfg != nil && cfg.Gate.Port > 0 {
			port = cfg.Gate.Port
			gateRequired = true
		}
		gateBase = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	if cfg != nil {
		for _, p := range cfg.Projects {
			if strings.TrimSpace(p.GateURL) != "" {
				gateRequired = true
				break
			}
		}
	}

	rerankBase := strings.TrimRight(strings.TrimSpace(opts.RerankURL), "/")
	rerankRequired := false
	if cfg != nil {
		if cfg.Gate.Vector || cfg.Gate.Rerank {
			rerankRequired = true
		}
		if rerankBase == "" && strings.TrimSpace(cfg.Gate.VectorURL) != "" {
			rerankBase = strings.TrimRight(strings.TrimSpace(cfg.Gate.VectorURL), "/")
		}
	}
	if rerankBase == "" {
		rerankBase = "http://127.0.0.1:9932"
	}

	client := &http.Client{Timeout: opts.HTTPTimeout}
	gateOK, gateReady, gateDetail := probeHTTPHealth(client, gateBase+"/health", gateBase+"/whoami", gateBase+"/")
	rerankOK, rerankReady, rerankDetail := probeHTTPHealth(client, rerankBase+"/health")

	res.Metadata["gate_url"] = gateBase
	res.Metadata["gate_reachable"] = gateOK
	res.Metadata["gate_ready"] = gateReady
	res.Metadata["rerank_url"] = rerankBase
	res.Metadata["rerank_reachable"] = rerankOK
	res.Metadata["rerank_ready"] = rerankReady

	var details []string
	details = append(details, fmt.Sprintf("gate (%s): %s", gateBase, gateDetail))
	details = append(details, fmt.Sprintf("rerank/embed (%s/health): %s", rerankBase, rerankDetail))
	res.Details = details

	gateHealthy := gateOK && gateReady
	rerankHealthy := rerankOK && rerankReady
	if (!gateHealthy && gateRequired) || (!rerankHealthy && rerankRequired) {
		res.Status = doctorStatusFail
		res.Summary = "required Gate or Rerank/Embed service is unreachable or not ready"
	} else if !gateHealthy || !rerankHealthy {
		res.Status = doctorStatusWarn
		res.Summary = "optional Gate or Rerank/Embed service is not ready or offline"
	} else {
		res.Summary = "Gate and Rerank/Embed services are reachable and ready"
	}
	return res
}

func probeHTTPHealth(client *http.Client, urls ...string) (reachable bool, ready bool, detail string) {
	tryURL := func(u string) (int, []byte, error) {
		resp, err := client.Get(u)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return resp.StatusCode, body, nil
	}

	var (
		code int
		body []byte
		err  error
	)
	for i, u := range urls {
		if u == "" {
			continue
		}
		code, body, err = tryURL(u)
		if err != nil {
			return false, false, fmt.Sprintf("unreachable (%v)", err)
		}
		if code != http.StatusNotFound || i == len(urls)-1 {
			break
		}
	}
	if code < 200 || code >= 300 {
		return true, false, fmt.Sprintf("HTTP %d (not ready)", code)
	}

	// Inspect JSON body for explicit ready=false / ok=false flags.
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err == nil {
		if r, ok := payload["ready"].(bool); ok && !r {
			status, _ := payload["status"].(string)
			if status != "" {
				return true, false, fmt.Sprintf("HTTP %d, ready=false (status=%s)", code, status)
			}
			return true, false, fmt.Sprintf("HTTP %d, ready=false", code)
		}
		if o, ok := payload["ok"].(bool); ok && !o {
			return true, false, fmt.Sprintf("HTTP %d, ok=false", code)
		}
	}
	return true, true, fmt.Sprintf("HTTP %d, ready=true", code)
}

// 5. Config Schema validation + saved vs applied hash drift check.
func doctorCheckConfigSchemaAndDrift(cfgPath string, cfg *config.Config, cfgErr error, opts doctorOptions) doctorCheckResult {
	res := doctorCheckResult{
		ID:       "config_schema_drift",
		Category: "Config Schema & Drift",
		Status:   doctorStatusOK,
		Metadata: map[string]any{},
	}

	if cfgErr != nil {
		res.Status = doctorStatusFail
		res.Summary = "configuration schema validation failed"
		var schemaErr *config.SchemaError
		if errors.As(cfgErr, &schemaErr) {
			for _, iss := range schemaErr.Issues {
				res.Details = append(res.Details, fmt.Sprintf("%s: %s", iss.Field, iss.Message))
			}
		} else {
			res.Details = []string{cfgErr.Error()}
		}
		return res
	}

	savedHash, hashErr := core.ComputeConfigFileHash(cfgPath)
	if hashErr == nil {
		res.Metadata["saved_config_hash"] = savedHash
	}

	mgmtBase := strings.TrimRight(strings.TrimSpace(opts.MgmtURL), "/")
	token := strings.TrimSpace(opts.MgmtToken)
	if mgmtBase == "" && cfg != nil && cfg.Management.Enabled != nil && *cfg.Management.Enabled {
		host := strings.TrimSpace(cfg.Management.Host)
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		port := cfg.Management.Port
		if port <= 0 {
			port = 9820
		}
		mgmtBase = fmt.Sprintf("http://%s:%d", host, port)
		if token == "" {
			token = cfg.Management.Token
		}
	}
	if mgmtBase == "" {
		res.Summary = "config schema valid (management API disabled; applied hash not queried)"
		return res
	}

	req, err := http.NewRequest(http.MethodGet, mgmtBase+"/api/v1/status", nil)
	if err != nil {
		res.Status = doctorStatusWarn
		res.Summary = "config schema valid; invalid management API URL"
		res.Details = []string{err.Error()}
		return res
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: opts.HTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		res.Status = doctorStatusWarn
		res.Summary = "config schema valid; running bridge management API unreachable to compare applied hash"
		res.Details = []string{fmt.Sprintf("status probe %s/api/v1/status failed: %v", mgmtBase, err)}
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Status = doctorStatusWarn
		res.Summary = fmt.Sprintf("config schema valid; management API returned HTTP %d", resp.StatusCode)
		return res
	}
	var env struct {
		Data struct {
			AppliedConfigHash    string   `json:"applied_config_hash"`
			SavedConfigHash      string   `json:"saved_config_hash"`
			ConfigDrift          bool     `json:"config_drift"`
			ConfigReloadError    string   `json:"config_reload_error"`
			ConfigPendingRestart []string `json:"config_pending_restart"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		res.Status = doctorStatusWarn
		res.Summary = "config schema valid; failed to decode management status response"
		res.Details = []string{err.Error()}
		return res
	}

	res.Metadata["applied_config_hash"] = env.Data.AppliedConfigHash
	res.Metadata["config_drift"] = env.Data.ConfigDrift
	if env.Data.ConfigReloadError != "" {
		res.Status = doctorStatusFail
		res.Summary = "last config reload failed; running bridge kept previous healthy config"
		res.Details = append(res.Details, "reload_error: "+env.Data.ConfigReloadError)
		return res
	}
	hashMismatch := env.Data.AppliedConfigHash != "" && savedHash != "" && env.Data.AppliedConfigHash != savedHash
	if env.Data.ConfigDrift || hashMismatch {
		res.Status = doctorStatusWarn
		res.Summary = "config drift detected (saved config on disk differs from applied running config)"
		res.Details = append(res.Details,
			fmt.Sprintf("applied_config_hash=%s", shortHash(env.Data.AppliedConfigHash)),
			fmt.Sprintf("saved_config_hash=%s", shortHash(savedHash)),
		)
		if len(env.Data.ConfigPendingRestart) > 0 {
			res.Details = append(res.Details, "pending_restart: "+strings.Join(env.Data.ConfigPendingRestart, ", "))
		}
		return res
	}
	res.Summary = fmt.Sprintf("config schema valid and applied hash matches disk (%s)", shortHash(savedHash))
	return res
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "<empty>"
	}
	return h
}

// 6. Binary version / PATH alignment & macOS LaunchAgent plist consistency.
func doctorCheckBinaryAndLaunchAgent(opts doctorOptions) doctorCheckResult {
	res := doctorCheckResult{
		ID:       "binary_launchagent_alignment",
		Category: "Binary & LaunchAgent Alignment",
		Status:   doctorStatusOK,
		Metadata: map[string]any{
			"version": version,
		},
	}

	var details []string
	hasFail := false
	hasWarn := false

	exePath, _ := os.Executable()
	exeReal := resolveSymlinkSafe(exePath)
	res.Metadata["executable"] = exeReal

	bothousePath, errBH := exec.LookPath("bothouse")
	ccPath, errCC := exec.LookPath("cc-connect")
	if errBH == nil {
		bhReal := resolveSymlinkSafe(bothousePath)
		res.Metadata["path_bothouse"] = bhReal
		if exeReal != "" && bhReal != "" && bhReal != exeReal && !strings.HasSuffix(exeReal, ".test") {
			hasWarn = true
			details = append(details, fmt.Sprintf("PATH bothouse (%s -> %s) differs from current executable (%s)", bothousePath, bhReal, exeReal))
		}
	} else {
		hasWarn = true
		details = append(details, "bothouse binary not found on PATH")
	}
	if errBH == nil && errCC == nil {
		if resolveSymlinkSafe(bothousePath) != resolveSymlinkSafe(ccPath) {
			hasWarn = true
			details = append(details, fmt.Sprintf("bothouse (%s) and cc-connect (%s) resolve to different binaries", resolveSymlinkSafe(bothousePath), resolveSymlinkSafe(ccPath)))
		}
	}

	// LaunchAgent plist consistency check (macOS or explicit LaunchAgentsDir override).
	launchDir := strings.TrimSpace(opts.LaunchAgentsDir)
	if launchDir == "" && runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			launchDir = filepath.Join(home, "Library", "LaunchAgents")
		}
	}
	expectedLabel := strings.TrimSpace(opts.LaunchdLabel)
	if expectedLabel == "" {
		expectedLabel = strings.TrimSpace(os.Getenv("BOTHOUSE_LAUNCHD_LABEL"))
	}
	if expectedLabel == "" {
		expectedLabel = "com.bothouse.service"
	}
	res.Metadata["expected_launchd_label"] = expectedLabel

	if launchDir != "" {
		plistPath := filepath.Join(launchDir, expectedLabel+".plist")
		if raw, err := os.ReadFile(plistPath); err == nil {
			label, binPath, parseErr := parseLaunchdPlist(raw)
			if parseErr != nil {
				hasFail = true
				details = append(details, fmt.Sprintf("failed to parse LaunchAgent plist %s: %v", plistPath, parseErr))
			} else {
				res.Metadata["plist_path"] = plistPath
				res.Metadata["plist_label"] = label
				res.Metadata["plist_binary"] = binPath
				if label != expectedLabel {
					hasFail = true
					details = append(details, fmt.Sprintf("LaunchAgent plist %s Label=%q does not match expected service name %q", plistPath, label, expectedLabel))
				}
				if binPath == "" {
					hasFail = true
					details = append(details, fmt.Sprintf("LaunchAgent plist %s has empty ProgramArguments[0]", plistPath))
				} else if _, statErr := os.Stat(binPath); statErr != nil {
					hasFail = true
					details = append(details, fmt.Sprintf("LaunchAgent plist %s points to missing binary %q", plistPath, binPath))
				} else if errBH == nil && resolveSymlinkSafe(binPath) != resolveSymlinkSafe(bothousePath) {
					hasWarn = true
					details = append(details, fmt.Sprintf("LaunchAgent binary (%s) differs from PATH bothouse (%s)", resolveSymlinkSafe(binPath), resolveSymlinkSafe(bothousePath)))
				}
			}
		} else if !os.IsNotExist(err) {
			hasWarn = true
			details = append(details, fmt.Sprintf("could not read LaunchAgent plist %s: %v", plistPath, err))
		}
	}

	res.Details = details
	if hasFail {
		res.Status = doctorStatusFail
		res.Summary = "LaunchAgent or binary alignment check failed"
	} else if hasWarn {
		res.Status = doctorStatusWarn
		res.Summary = "binary PATH or LaunchAgent alignment warning(s) detected"
	} else {
		res.Summary = fmt.Sprintf("binary PATH and LaunchAgent (%s) are aligned", expectedLabel)
	}
	return res
}

func resolveSymlinkSafe(p string) string {
	if p == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}

func parseLaunchdPlist(raw []byte) (label string, program string, err error) {
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	var currentKey string
	inProgramArgs := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", "", err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "key":
				var k string
				if err := dec.DecodeElement(&k, &t); err != nil {
					return "", "", err
				}
				currentKey = strings.TrimSpace(k)
				if currentKey != "ProgramArguments" {
					inProgramArgs = false
				}
			case "string":
				var val string
				if err := dec.DecodeElement(&val, &t); err != nil {
					return "", "", err
				}
				val = strings.TrimSpace(val)
				if currentKey == "Label" && label == "" {
					label = val
				} else if inProgramArgs && program == "" {
					program = val
				}
			case "array":
				if currentKey == "ProgramArguments" {
					inProgramArgs = true
				}
			}
		case xml.EndElement:
			if t.Name.Local == "array" {
				inProgramArgs = false
			}
		}
	}
	return label, program, nil
}

func truncateDoctorStr(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
