package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/internal/codexhome"

	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/core/team"
	"github.com/chenhg5/cc-connect/daemon"
	"github.com/chenhg5/cc-connect/scope"
	// Agent and platform imports are in separate plugin_*.go files
	// controlled by build tags. See Makefile for selective compilation.
)

var (
	version   = "dev"
	commit    = "none"
	buildTime = "unknown"
)

// globalAPIServer holds the running API server so the config-reload path can
// re-apply hot-reloadable settings (e.g. max attachment size) without threading
// it through the engine's reload closure. nil when the API server is disabled.
var globalAPIServer *core.APIServer

// defaultResetOnIdleMins is applied when a project does not set
// reset_on_idle_mins. After this many minutes of user inactivity, cc-connect
// rotates to a fresh session for the next message instead of resuming the
// previous transcript via --continue. This avoids "context drift" where stale
// chat history (failed commands, debugging noise, abandoned tangents) is
// repeatedly re-ingested and starts to dominate the model's attention. The
// previous session is preserved and remains accessible via /list and /switch.
//
// Set reset_on_idle_mins = 0 in config.toml to opt out and restore the
// previous behavior of always continuing the prior session.
const defaultResetOnIdleMins = 0

// resolveResetOnIdle returns the configured reset-on-idle duration for a
// project, applying defaultResetOnIdleMins when the field is unset. The second
// return value indicates whether the default was applied, so the caller can
// emit a one-time nudge log directing users to the docs.
func resolveResetOnIdle(configured *int) (time.Duration, bool) {
	if configured != nil {
		return time.Duration(*configured) * time.Minute, false
	}
	return time.Duration(defaultResetOnIdleMins) * time.Minute, true
}

// logSizeSource describes where the resolved log size came from, so the
// caller can log it and operators can audit the active setting without
// grepping systemd/launchd definitions.
type logSizeSource string

const (
	logSizeSourceFlag    logSizeSource = "flag"
	logSizeSourceEnv     logSizeSource = "env"
	logSizeSourceDefault logSizeSource = "default"
)

// resolveLogMaxSize picks the effective max log size in bytes, applying the
// priority order: explicit flag value > CC_LOG_MAX_SIZE env var > built-in
// default. flagValue is the raw string from --log-max-size ("" if not set).
// Returns the byte count and which source won. Invalid flag/env values are
// logged to stderr and the value is ignored — a malformed setting must never
// silently downgrade to "0 bytes" or another surprise.
func resolveLogMaxSize(flagValue string) (int64, logSizeSource) {
	if strings.TrimSpace(flagValue) != "" {
		n, err := daemon.ParseLogSize(flagValue)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: ignoring --log-max-size=%q: %v\n", flagValue, err)
		} else {
			return n, logSizeSourceFlag
		}
	}
	if v := os.Getenv("CC_LOG_MAX_SIZE"); v != "" {
		n, err := daemon.ParseLogSize(v)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: ignoring CC_LOG_MAX_SIZE=%q: %v\n", v, err)
		} else {
			return n, logSizeSourceEnv
		}
	}
	return int64(daemon.DefaultLogMaxSize), logSizeSourceDefault
}

// preScanLogMaxSizeFlag returns the value passed via --log-max-size before
// flag.Parse() runs, so the rotating-writer setup can honour the flag too.
// Returns "" if the flag is absent. Both "--log-max-size VALUE" and
// "--log-max-size=VALUE" forms are recognised.
func preScanLogMaxSizeFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--log-max-size" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if strings.HasPrefix(a, "--log-max-size=") {
			return strings.TrimPrefix(a, "--log-max-size=")
		}
	}
	return ""
}

// logBackupsSource describes where the resolved max-backups count came
// from, mirroring logSizeSource so operators can audit the active value
// from the startup log line alone.
type logBackupsSource string

const (
	logBackupsSourceFlag    logBackupsSource = "flag"
	logBackupsSourceEnv     logBackupsSource = "env"
	logBackupsSourceDefault logBackupsSource = "default"
)

// resolveLogMaxBackups picks the effective number of rotated log backups
// to retain, with the same priority order as resolveLogMaxSize: explicit
// flag value > CC_LOG_MAX_BACKUPS env var > built-in default. Returns
// the count and which source won. Invalid inputs are logged to stderr
// and the value is ignored so a typo never silently downgrades to "0".
func resolveLogMaxBackups(flagValue string) (int, logBackupsSource) {
	if strings.TrimSpace(flagValue) != "" {
		n, err := daemon.ParseLogBackups(flagValue)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: ignoring --log-max-backups=%q: %v\n", flagValue, err)
		} else {
			return n, logBackupsSourceFlag
		}
	}
	if v := os.Getenv("CC_LOG_MAX_BACKUPS"); v != "" {
		n, err := daemon.ParseLogBackups(v)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: ignoring CC_LOG_MAX_BACKUPS=%q: %v\n", v, err)
		} else {
			return n, logBackupsSourceEnv
		}
	}
	return daemon.DefaultLogMaxBackups, logBackupsSourceDefault
}

// preScanLogMaxBackupsFlag returns the value passed via --log-max-backups
// before flag.Parse() runs, mirroring preScanLogMaxSizeFlag. Returns ""
// if the flag is absent.
func preScanLogMaxBackupsFlag(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--log-max-backups" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if strings.HasPrefix(a, "--log-max-backups=") {
			return strings.TrimPrefix(a, "--log-max-backups=")
		}
	}
	return ""
}

// resolveMaxAttachmentSize returns the per-attachment size limit in bytes for
// the /send API. Priority: CC_MAX_ATTACHMENT_SIZE_MB env var (MiB) >
// config max_attachment_size_mb > core.DefaultMaxAttachmentSize. The env var
// intentionally uses the same MiB unit as the config field so the two knobs
// cannot silently disagree by a factor of 1<<20. A malformed or non-positive
// env value is ignored (falling through to config/default) rather than being
// fatal — the same lenient posture as resolveLogMaxSize, which also warns so
// a typo never silently downgrades the setting.
func resolveMaxAttachmentSize(cfg *config.Config) int64 {
	if v := strings.TrimSpace(os.Getenv("CC_MAX_ATTACHMENT_SIZE_MB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n << 20
		}
		fmt.Fprintf(os.Stderr, "warning: ignoring CC_MAX_ATTACHMENT_SIZE_MB=%q: must be a positive integer (MiB)\n", v)
	}
	if cfg != nil && cfg.MaxAttachmentSizeMB > 0 {
		return int64(cfg.MaxAttachmentSizeMB) << 20
	}
	return core.DefaultMaxAttachmentSize
}

type initialModelRefreshStarter interface {
	StartInitialModelRefresh()
}

type providerWiringResult struct {
	explicitProviderRequested bool
	activeProviderApplied     bool
	canStartInitialRefresh    bool
}

var topLevelCommandHandlers = map[string]func([]string){
	"config-example": func(_ []string) {
		fmt.Print(ccconnect.ConfigExampleTOML)
	},
	"config": runConfig,
	// Post-update self-check, started by the web update from the old (backup) binary.
	core.UpdateGuardArg: func(_ []string) {
		os.Exit(core.RunUpdateGuard())
	},
	"update":       runUpdate,
	"check-update": checkUpdate,
	"provider":     runProviderCommand,
	"send":         runSend,
	"wake":         runWake,
	"progress":     runProgress,
	"identity":     runIdentity,
	"member":       runMember,
	"about":        runAbout,
	"guard":        runGuard,
	"task":         runTask,
	"handoff":      runHandoff,
	"cron":         runCron,
	"model":        runModel,
	"proactive":    runProactive,
	"workspace":    runWorkspace,
	"channel":      runChannel,
	"ctx":          runCtx,
	"timer":        runTimer,
	"vent":         runVent,
	"secret":       runSecret,
	"at":           runTimer,
	"relay":        runRelay,
	"sessions":     runSessions,
	"cleanup":      runCleanup,
	"session":      runSession,
	"report":       runReport,
	"agent-sid":    runAgentSID,
	"daemon":       runDaemon,
	"feishu":       runFeishu,
	"weixin":       runWeixin,
	"doctor":       runDoctor,
	"web":          runWeb,
	"pet":          runPet,
	"setup":        runSetup,
	"module":       runModule,
	"features":     runFeatures,
	"isolation":    runIsolation,
	"rules":        runRules,
	"computer":     runComputer,
	scope.ServeArg: runMCPTap, // bridge tools over MCP stdio (mcp_tap.go)

	scope.FenceCheckArg: runFenceCheck, // folder fence path check for the fence-guard hook (fence_check.go)
}

func main() {
	if runNextSelfCheck() {
		return
	}
	if startDesktopTray() {
		return
	}
	runMain()
}

func runMain() {
	// #2481: the launchd job is a keeper that runs the bridge as its worker (keeper_unix.go)
	if keeperWanted() {
		os.Exit(runKeeper())
	}
	ensureHiddenConsole()
	reapInheritedChildren()
	if core.DesktopTray() {
		defer quitDesktopTray()
	}
	// Packaging checks inspect only the embedded assets, without update recovery,
	// network checks, or configuration access. runWeb still validates every flag.
	if slices.Contains(os.Args[1:], "--check") {
		checkOpts, err := parseRootCLIOptions(os.Args[1:])
		if err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			os.Exit(2)
		}
		if !checkOpts.showVersion && len(checkOpts.args) > 1 && checkOpts.args[0] == "web" && slices.Contains(checkOpts.args[1:], "--check") {
			runWeb(checkOpts.args[1:])
			return
		}
	}
	// First of all: a new version that did not pass its update self-check last start goes back to
	// the old binary here, before anything that can make startup exit (flags, config, lock).
	core.RecoverPendingUpdate(version)

	// Agy hooks require stdout to contain only the final JSON decision. Handle
	// this internal command before update checks, logging, or normal CLI setup.
	if len(os.Args) > 1 && os.Args[1] == "_agy-permission-hook" {
		runAntigravityPermissionHook()
		return
	}
	if len(os.Args) > 2 && os.Args[1] == antigravityhook.InboxHookArg {
		_ = antigravityhook.RunInboxHook(os.Args[2], os.Stdin, os.Stdout, os.Getenv(antigravityhook.EnvInbox))
		return
	}

	checkUpdateAsync()
	rootOpts, err := parseRootCLIOptions(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	core.SetDesktopHeadless(rootOpts.headless)

	// Cross-check: the rotating-writer setup below consumes a pre-scanned
	// value of --log-max-size. Validate the parsed value too so malformed
	// values surface a clear warning.
	if strings.TrimSpace(rootOpts.logMaxSize) != "" {
		if _, err := daemon.ParseLogSize(rootOpts.logMaxSize); err != nil {
			fmt.Fprintf(os.Stderr, "warning: --log-max-size=%q: %v\n", rootOpts.logMaxSize, err)
		}
	}
	if rootOpts.logMaxBackups < 0 {
		fmt.Fprintf(os.Stderr, "warning: --log-max-backups=%d must be >= 0 (0 means use env/default)\n", rootOpts.logMaxBackups)
	}

	if rootOpts.showVersion {
		fmt.Printf("bothouse %s\ncommit:  %s\nbuilt:   %s\n", version, commit, buildTime)
		return
	}

	rootConfigPath = rootOpts.configPath
	if why := testEnvLeak(resolveConfigPath(rootOpts.configPath), os.Args[1:]); why != "" {
		// a test run must not reach the live bridge or its channels (test_env_guard.go)
		fmt.Fprintf(os.Stderr, "bothouse: 测试环境拒跑：%s\n", why)
		os.Exit(3)
	}
	// Before the subcommands: `module add dsh` / `setup dsh --install` refresh ~/.bothouse/dsh to
	// this version before running its install.sh (#161 ③), so they need the version too.
	core.VersionInfo = fmt.Sprintf("bothouse %s\ncommit: %s\nbuilt: %s", version, commit, buildTime)
	core.CurrentVersion = version
	core.CurrentCommit = commit
	core.CurrentBuildTime = buildTime

	if runTopLevelCommand(rootOpts.args) {
		return
	}

	if err := validateNoExtraTopLevelArgs(rootOpts.args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n\n", err)
		printUsage()
		os.Exit(1)
	}
	// #2373: an AI told to install bothouse starts it from its own shell; inside Codex's no-network sandbox the bridge
	// can reach no platform and install no CLI. Say so and stop, so the agent reruns it outside the sandbox.
	if marker := core.CodexSandboxNoNetwork(os.Getenv); marker != "" {
		fmt.Fprint(os.Stderr, core.SandboxStartRefusal(marker))
		os.Exit(4)
	}

	configPath := resolveConfigPath(rootOpts.configPath)

	// #2539: opened as an app (Finder, Dock, or System Settings' "Quit & Reopen" after a privacy switch,
	// which quits every bothouse and reopens one through LaunchServices) while the launchd service is
	// installed: start the service and leave, so the bridge always runs with the service's PATH and log.
	// Only for the default config; a --config start is someone's own instance.
	if rootOpts.configPath == "" && !rootOpts.force {
		if handed, herr := daemon.HandOffToService(); handed {
			if herr != nil {
				slog.Error("app launch: could not start the bothouse service; running here instead", "error", herr)
			} else {
				requestOpenWindowAtStart(configPath)
				slog.Info("app launch: handed off to the bothouse service")
				os.Exit(0)
			}
		}
	}
	// Every child (cron --exec, hooks, the Python lookup) inherits this PATH; a short launchd default must
	// not hide ~/.local/bin and the other usual install dirs (#2539).
	core.CompleteProcessPATH()

	// Handle --force: kill any existing instance before we try to acquire the lock
	if rootOpts.force {
		if KillExistingInstance(configPath) {
			slog.Info("killed existing instance via --force")
		}
	}

	// Acquire instance lock to prevent duplicate processes
	instanceLock, err := AcquireInstanceLock(configPath)
	if err != nil && core.DesktopTray() && showRunningInstanceWindow(configPath) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		fmt.Fprintf(os.Stderr, "Use --force to kill the existing instance.\n")
		os.Exit(1)
	}
	slog.Info("acquired instance lock", "path", instanceLock.Path())
	slog.Info("desktop tray", "enabled", core.DesktopTray())

	// conest: no config, or one without any bot ([[projects]]) — e.g. the [log]-only file an older
	// `setup apply --dry-run` left behind → serve the setup wizard instead of asking for TOML.
	// Same test as `cc-connect web` (needsSetup).
	var dataDirLock *core.DataDirLock
	if needsSetup(configPath) {
		var proceed bool
		proceed, dataDirLock = startSetupWizard(configPath, instanceLock.Release)
		if !proceed {
			return
		}
	}

	cfg, err := config.Load(configPath)
	// #2349: a config that does not load goes back to the last one roles answered on; the owner is told once platforms are up.
	if err != nil && core.LoadLastGoodConfigFallback(configPath, err, func(p string) error { _, lerr := config.Load(p); return lerr }) {
		cfg, err = config.Load(configPath)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config (%s): %v\n", configPath, err)
		os.Exit(1)
	}
	if dataDirLock == nil {
		dataDirLock, err = core.AcquireDataDirLock(cfg.DataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}
	defer dataDirLock.Release()
	// Only the server owns the daemon log. Agent-side commands can inherit
	// CC_LOG_FILE while running in a read-only sandbox.
	var logWriter io.Writer
	var logCloser io.Closer
	if logFile := os.Getenv("CC_LOG_FILE"); logFile != "" {
		maxSize, maxSizeSrc := resolveLogMaxSize(preScanLogMaxSizeFlag(os.Args[1:]))
		maxBackups, maxBackupsSrc := resolveLogMaxBackups(preScanLogMaxBackupsFlag(os.Args[1:]))
		fmt.Fprintf(os.Stderr, "log: redirecting to %s with max_size=%d bytes (source: %s), max_backups=%d (source: %s)\n", logFile, maxSize, maxSizeSrc, maxBackups, maxBackupsSrc)
		w, err := daemon.NewRotatingWriter(logFile, maxSize, maxBackups)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to open log file %s: %v\n", logFile, err)
			os.Exit(1)
		}
		logWriter = w
		logCloser = w
		slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})))
	}

	core.ClearUserQuit(configPath) // #3061: running again, so the channel page may revive it after a crash
	core.InitLineHealth(configPath)

	config.ConfigPath = configPath
	// The channel data (and the standalone channel page) follows this config's data_dir too (#2190 审查 13).
	core.SetBridgeDataDir(cfg.DataDir)
	// Shared files are refreshed only after this process owns the data directory.
	go func() {
		if refreshed, err := core.RefreshEmbeddedDSH("", version); err != nil {
			slog.Warn("dsh plugin refresh failed", "error", err)
		} else if refreshed {
			slog.Info("dsh plugin code refreshed", "version", version)
		}
	}()
	core.WriteBridgeGuides()
	core.ClearRestartDrain(cfg.DataDir) // #2481: the drain was for the process this one replaces
	// Roles inherit this env: `bothouse about` reads the same config the bridge runs with,
	// wherever --config put it (doctor already reads CC_CONFIG_PATH).
	if abs, err := filepath.Abs(configPath); err == nil {
		_ = os.Setenv("CC_CONFIG_PATH", abs)
	}
	slog.Info("config loaded", "path", configPath)

	if len(cfg.Projects) == 0 && len(cfg.LivestreamRooms) == 0 {
		fmt.Fprintf(os.Stderr, "Error: no projects configured in %s\n", configPath)
		fmt.Fprintln(os.Stderr, "Add at least one [[project]] section to your config.toml, or run:")
		fmt.Fprintln(os.Stderr, "  bothouse init")
		os.Exit(1)
	}

	setupLogger(cfg.Log.Level, logWriter)
	applyGlobalRuntimeSettings(cfg)

	// Restore missing stores before any scheduler or usage ledger can load or
	// create empty files in the newly selected default data directory.
	if err := core.MigrateLegacyDataDir(cfg.DataDir); err != nil {
		slog.Warn("legacy data migration incomplete, continuing startup", "error", err)
	}

	// Roles set up before new roles defaulted to full-auto (#225) still ask for
	// approval; give the ones that never chose a mode the same default, once.
	// Never blocks startup: a failed write is rolled back and retried next start.
	runModeMigration := func(fn func(string, *config.Config) ([]config.AgentOptionEdit, string, error)) {
		applied, backup, err := fn(cfg.DataDir, cfg)
		if err != nil {
			slog.Warn("upgrade: permission-mode migration incomplete, continuing startup", "error", err)
		}
		if len(applied) > 0 {
			if newCfg, lerr := config.Load(configPath); lerr != nil {
				slog.Warn("upgrade: config does not load after permission-mode migration, restoring backup", "backup", backup, "error", lerr)
				if rerr := config.RestoreConfigBackup(backup); rerr != nil {
					slog.Error("upgrade: restore config backup failed", "backup", backup, "error", rerr)
				}
			} else {
				cfg = newCfg
			}
		}
	}
	runModeMigration(config.MigrateYoloDefaults)
	runModeMigration(config.MigrateDSHSafeMode)
	// Roles the migration could not give a mode (dotted/inline options, agent
	// types with no default mode): say once in the log they may still ask.
	if _, err := config.HintRolesWithoutKnownMode(cfg.DataDir, cfg); err != nil {
		slog.Warn("upgrade: permission-mode hint not recorded, it will repeat next start", "error", err)
	}

	// DSH roles set up before the image size limit was written get it in their overlay now (an upgrade restarts here).
	for _, proj := range cfg.Projects {
		if proj.Agent.Type != "dsh" {
			continue
		}
		if changed, err := core.EnsureDSHRoleAttachmentPatch(proj.Agent.Options); err != nil {
			slog.Warn("dsh overlay: image size limit not written", "project", proj.Name, "error", err)
		} else if changed {
			slog.Info("dsh overlay: image size limit written", "project", proj.Name)
		}
	}

	// run_as_user preflight + isolation audit. MUST run before any engine
	// or agent is constructed. If any project fails, abort startup
	// entirely — never half-spawn. See core/runas_check.go and
	// core/runas_audit.go for the checks themselves.
	if err := runRunAsUserStartupChecks(context.Background(), cfg); err != nil {
		slog.Error("run_as_user: startup checks failed, refusing to start", "error", err)
		os.Exit(1)
	}

	next, clock, nextErr := bundledNext(cfg.DataDir)
	if nextErr != nil {
		slog.Error("Next failed to start", "error", nextErr)
		os.Exit(1)
	}

	// the self-hosted platform the setup wizard started on this machine (<data_dir>/hub/hub.json):
	// start it again if it is not running (after a reboot); the cloud_web bots reconnect on their own
	core.UpdateStateDir = cfg.DataDir
	// After an upgrade, installed hook scripts follow this version too (they were only written by setup hooks on).
	refreshInstalledHookScripts(cfg.DataDir)
	// #1792: retired guards' entries leave the role settings too, not only their scripts
	pruneRetiredHooks("claudecode", "") // the user's global Claude Code settings
	for _, proj := range cfg.Projects {
		if wd, _ := proj.Agent.Options["work_dir"].(string); wd != "" {
			pruneRetiredHooks(proj.Agent.Type, wd)
			// #3204: the folder fence's hook goes on every role whose CLI takes it
			if added, err := core.EnsureFenceAgentHook(cfg.DataDir, teamHookCLI(proj.Agent.Type, proj.Agent.Options), wd); err != nil {
				slog.Warn("fence hook not switched on", "project", proj.Name, "error", err)
			} else if len(added) > 0 {
				slog.Info("fence hook switched on", "project", proj.Name, "hooks", added)
			}
			// #2910: the persona's hook block follows this build's rule text too, not only the scripts
			if p, err := core.RefreshAgentHookRules(cfg.DataDir, teamHookCLI(proj.Agent.Type, proj.Agent.Options), wd); err != nil {
				slog.Warn("hook rules block not refreshed", "project", proj.Name, "error", err)
			} else if p != "" {
				slog.Info("hook rules block refreshed", "project", proj.Name, "file", p)
			}
			if proj.TeamName != "" { // #2482: the team-wide guards go on every member, not role by role
				if added, err := core.EnsureTeamAgentHooks(cfg.DataDir, teamHookCLI(proj.Agent.Type, proj.Agent.Options), wd); err != nil {
					slog.Warn("team hooks not switched on", "project", proj.Name, "error", err)
				} else if len(added) > 0 {
					slog.Info("team hooks switched on", "project", proj.Name, "hooks", added)
				}
			}
		}
	}
	core.NoteUpdateStart(cfg.DataDir) // a waiting update self-check needs our PID
	go core.EnsureLocalHub(context.Background(), cfg.DataDir)
	// the setup wizard named bothouse's own uv for the agent tools without waiting for its download (#2195)
	go core.EnsureToolsUV(cfg.DataDir)
	var cuaHost *core.CuaDriverHost
	if core.IsDesktop() {
		// #2989: off by default — only a driver installed by `bothouse computer install` starts
		cuaHost = core.StartCuaDriverHostIfInstalled(cfg.DataDir)
		core.SetGlobalCuaDriverHost(cuaHost)
	}
	publishHubTeamRuntime(cfg)
	// #2185: the standalone channel page a fresh install opened stays up (after a reboot, a crash).
	defer core.KeepChannelPage(configPath)()

	usageLedger := core.NewUsageLedger(cfg.DataDir, core.UsagePricesWithDefaults(cfg.UsagePrices))
	core.SetTeamReviewPrices(core.UsagePricesWithDefaults(cfg.UsagePrices)) // stand-in reviewers ranked by the same rates
	usageSources := usageLogSources(cfg.Projects)
	core.SetTurnSpendCap(usageSources, core.UsagePricesWithDefaults(cfg.UsagePrices), cfg.TurnSpendCap) // #1701
	go core.ReportUnpricedModels(usageLedger, configuredModels(cfg.Projects), time.Now())               // #2838
	engines := make([]*core.Engine, 0, len(cfg.Projects))
	effectiveWorkDirs := make([]string, 0, len(cfg.Projects))

	builtProjs := make([]config.ProjectConfig, 0, len(cfg.Projects))
	rt := newProjectRuntime(configPath, rootOpts)
	roomInputs := livestreamInputs(cfg)
	if next != nil {
		rt.next = next
	}

	for _, proj := range cfg.Projects {
		b, err := buildProject(cfg, configPath, rootOpts, proj)
		if errors.Is(err, errSkipProject) {
			continue
		}
		if err != nil {
			if len(roomInputs) > 0 {
				slog.Warn("skipping unavailable project while livestreams run", "project", proj.Name)
				continue
			}
			os.Exit(1)
		}
		core.BindNextRuntime(b.engine, rt.next)
		engines = append(engines, b.engine)
		effectiveWorkDirs = append(effectiveWorkDirs, b.workDir)
		builtProjs = append(builtProjs, proj)
		rt.addRunning(proj.Name, b.engine)
		rt.setEngineStartedPlatforms(b.engine, proj.Platforms)
	}
	// #462: record the config's current lead in the shared lead.json. A team that
	// predates the setup wizard has no conest-setup.json and its switch script only
	// edits config.toml/gate-team.json; without this, the bridge/gate/DSH shared
	// selection never follows, and #458's lead handoff cannot see the switch.
	if err := core.SeedConfiguredLead(cfg.DataDir, configuredLeadCandidates(cfg.DataDir, builtProjs)); err != nil {
		slog.Warn("lead entry: config-driven lead not recorded", "error", err)
	}

	// Start cron scheduler
	cronStore, err := core.NewCronStore(cfg.DataDir)
	if err != nil {
		if next != nil {
			slog.Error("Next requires the cron store", "error", err)
			os.Exit(1)
		}
		slog.Warn("cron store unavailable", "error", err)
	}
	var cronSched *core.CronScheduler
	if cronStore != nil {
		cronSched = core.NewCronScheduler(cronStore)
		if clock != nil {
			cronSched.UseNextClock(clock)
		}
		if cfg.Cron.Silent != nil && *cfg.Cron.Silent {
			cronSched.SetDefaultSilent(true)
		}
		if cfg.Cron.SessionMode != "" {
			cronSched.SetDefaultSessionMode(cfg.Cron.SessionMode)
		}
		rt.cronSched = cronSched
		for i, e := range engines {
			rt.registerCron(builtProjs[i].Name, e)
		}
	}

	// Start timer scheduler
	timerStore, err := core.NewTimerStore(cfg.DataDir)
	if err != nil {
		if next != nil {
			slog.Error("Next requires the timer store", "error", err)
			os.Exit(1)
		}
		slog.Warn("timer store unavailable", "error", err)
	}
	var timerSched *core.TimerScheduler
	if timerStore != nil {
		timerSched = core.NewTimerScheduler(timerStore)
		if clock != nil {
			timerSched.UseNextClock(clock)
		}
		if cfg.Cron.Silent != nil && *cfg.Cron.Silent {
			timerSched.SetDefaultSilent(true)
		}
		if cfg.Cron.SessionMode != "" {
			timerSched.SetDefaultSessionMode(cfg.Cron.SessionMode)
		}
		rt.timerSched = timerSched
		for i, e := range engines {
			rt.registerTimer(builtProjs[i].Name, e)
		}
	}

	// Start heartbeat scheduler
	heartbeatSched := core.NewHeartbeatScheduler(cfg.DataDir)
	if clock != nil {
		heartbeatSched.UseNextClock(clock)
	}
	rt.hbSched = heartbeatSched
	for i, proj := range builtProjs {
		rt.registerHeartbeat(proj, engines[i], effectiveWorkDirs[i], false)
	}

	// Optional media helper: video links → watchvid once, attachments → media archive. Only when
	// CONEST_MEDIA_BIN_DIR names the directory with watchvid and mediaarchive; off otherwise.
	// CONEST_MEDIA_NAS_ROOT: the NAS share it lives on (unset = no NAS).
	core.EnableMediaLibrary(os.Getenv("CONEST_MEDIA_BIN_DIR"), os.Getenv("CONEST_MEDIA_NAS_ROOT"))

	roomListeners, stopRooms := startLivestreamInputs(roomInputs, core.CreatePlatform)
	var startErrors []error
	for _, e := range engines {
		if err := e.Start(); err != nil {
			slog.Warn("engine start partially failed (some platforms may be unavailable)", "error", err)
			startErrors = append(startErrors, err)
		}
	}
	// Only exit if ALL engines failed to start
	if len(startErrors) > 0 && len(startErrors) == len(engines) && len(roomInputs) == 0 {
		slog.Error("all engines failed to start, exiting")
		os.Exit(1)
	}

	// a wizard-made main wiki runs its own copy of the wiki programs: bring it to this build's (#1650)
	if updated, err := core.SyncRoleWikiPrograms(cfg.DataDir); err != nil {
		slog.Warn("wiki programs: role install update failed", "error", err)
	} else if updated {
		slog.Info("wiki programs: role install updated to this build")
	}
	if updated, err := core.SyncMainWikiPrograms(cfg.DataDir); err != nil {
		slog.Warn("wiki programs: update failed", "error", err)
	} else if updated {
		slog.Info("wiki programs: main wiki bin updated to this build")
	}
	if cronStore != nil {
		// jobs made with an unchecked PATH python get the product one (#2184); off the start path, it may download
		go func() {
			if changed, err := core.RefreshWikiCronPython(cfg.DataDir, core.CronOfStore(cronStore)); err != nil {
				slog.Warn("wiki cron: python refresh failed", "error", err)
			} else if len(changed) > 0 {
				slog.Info("wiki cron: python switched to the product one", "jobs", changed)
			}
		}()
	}
	if cronSched != nil {
		if err := cronSched.Start(); err != nil {
			slog.Error("cron scheduler start failed", "error", err)
			if next != nil {
				os.Exit(1)
			}
		}
	}

	if timerSched != nil {
		if err := timerSched.Start(); err != nil {
			slog.Error("timer scheduler start failed", "error", err)
			if next != nil {
				os.Exit(1)
			}
		}
	}

	if err := heartbeatSched.Start(); err != nil {
		slog.Error("heartbeat scheduler start failed", "error", err)
		if next != nil {
			os.Exit(1)
		}
	}

	// #2353: what may wait on a download (uv for the agent tools, the product Python for the wiki jobs) runs
	// off the start path: on a fresh install the Python download took ~95 s, and the management API, cron and
	// timers waited for it, so the channel page's first check said the bridge was not up. Cron jobs go through
	// the scheduler, so ones added now run without a restart.
	go func() {
		// installed agent tools are also shared skills, so a rewritten persona cannot make a role forget them
		if names, err := core.SyncAgentToolSkills(cfg.DataDir); err != nil {
			slog.Warn("agent tools: shared skills update failed", "error", err)
		} else if len(names) > 0 {
			slog.Info("agent tools: shared skills up to date", "skills", names)
		}
		if cronStore == nil {
			return
		}
		cr := core.CronOfStore(cronStore)
		if cronSched != nil {
			cr = core.CronOfScheduler(cronSched)
		}
		// an install from before the wizard added the wiki / forum jobs without a default channel gets them now, once
		if added, err := core.EnsureWizardWikiCron(cfg.DataDir, cr, subWikiScript(cfg)); err != nil {
			slog.Warn("wiki cron: upgrade check failed", "error", err)
		} else if len(added) > 0 {
			slog.Info("wiki cron: added on upgrade", "jobs", added)
		}
		// setup apply returned before the Python download ended; make the wiki steps it left for later
		if _, err := core.ProductPython(cfg.DataDir); err != nil {
			return // the next start tries again
		}
		env := core.WizardEnv{Store: configWizardStore{}, DataDir: cfg.DataDir, Cron: cr, WikiSubScript: subWikiScript(cfg)}
		if done, err := core.ResumePendingWiki(context.Background(), env); err != nil {
			slog.Warn("wiki pending: resume failed", "error", err)
		} else if done {
			slog.Info("wiki pending: the memory wiki and its cron jobs were made")
		}
	}()

	// #1825: clear what the bridge's own tools leave behind, tell the owner when the disk runs low
	if j := newJanitor(cfg, builtProjs, engines); j != nil {
		j.Start(make(chan struct{}))
	}

	// Start bridge server if enabled
	var bridgeSrv *core.BridgeServer
	if cfg.Bridge.Enabled != nil && *cfg.Bridge.Enabled {
		port := cfg.Bridge.Port
		if port <= 0 {
			port = 9810
		}
		path := cfg.Bridge.Path
		if path == "" {
			path = "/bridge/ws"
		}
		// Check insecure flag for local development mode
		insecure := cfg.Bridge.Insecure != nil && *cfg.Bridge.Insecure
		if insecure {
			bridgeSrv = core.NewBridgeServerInsecure(port, cfg.Bridge.Token, path, cfg.Bridge.CORSOrigins)
		} else {
			bridgeSrv = core.NewBridgeServer(port, cfg.Bridge.Token, path, cfg.Bridge.CORSOrigins)
		}
		if bridgeSrv == nil {
			slog.Error("bridge: failed to create server - token is required (or set insecure=true for local dev)")
			os.Exit(1)
		}
		bridgeSrv.SetHost(cfg.Bridge.Host)
		rt.bridgeSrv = bridgeSrv
		for i, e := range engines {
			rt.registerBridge(builtProjs[i].Name, e)
		}
		bridgeSrv.Start()
	}

	// Start webhook server if enabled
	var webhookSrv *core.WebhookServer
	if cfg.Webhook.Enabled != nil && *cfg.Webhook.Enabled {
		port := cfg.Webhook.Port
		if port <= 0 {
			port = 9111
		}
		path := cfg.Webhook.Path
		if path == "" {
			path = "/hook"
		}
		webhookSrv = core.NewWebhookServer(port, cfg.Webhook.Token, path)
		rt.webhookSrv = webhookSrv
		if gh := cfg.Webhook.GitHub; gh.Secret != "" || len(gh.Repos) > 0 {
			if err := webhookSrv.EnableGitHub(coreGitHubEvents(gh), cfg.DataDir); err != nil {
				slog.Error("webhook: github events are off", "error", err)
			} else {
				slog.Info("webhook: github events on", "path", path+"/github", "repos", len(gh.Repos))
			}
		}
		for i, e := range engines {
			rt.registerWebhook(builtProjs[i].Name, e)
		}
		webhookSrv.Start()
	}

	featureBoot = config.FeatureValues(cfg) // what restart-only switches run with until the next start
	// Start management API server if enabled
	var mgmtSrv *core.ManagementServer
	// #3218: the setup wizard kept its management server for this process (continueInProcess). Adopting it
	// instead of listening again leaves the API reachable the whole time a first apply starts the roles.
	handedMgmt := core.TakeSetupManagementServer()
	enabled := cfg.Management.Enabled != nil && *cfg.Management.Enabled
	if handedMgmt != nil && enabled {
		mgmtSrv = handedMgmt
	} else if handedMgmt != nil {
		handedMgmt.Stop()
	}
	if mgmtSrv != nil || enabled {
		port := cfg.Management.Port
		if port <= 0 {
			port = 9820
		}
		if mgmtSrv == nil {
			mgmtSrv = core.NewManagementServer(port, cfg.Management.Token, cfg.Management.CORSOrigins)
		}
		mgmtSrv.SetAccountHomeSave(config.SaveAgentOption) // #2230
		mgmtSrv.SetHost(cfg.Management.Host)
		mgmtSrv.SetUsageLedger(usageLedger)
		mgmtSrv.SetUsageImporter(core.NewUsageImporter(cfg.DataDir, usageLedger, usageSources...))
		rt.mgmtSrv = mgmtSrv
		// The setup wizard may already be serving /status. Publish the
		// shared clock bindings before RegisterEngine exposes the first role.
		if cronSched != nil {
			mgmtSrv.SetCronScheduler(cronSched)
		}
		if timerSched != nil {
			mgmtSrv.SetTimerScheduler(timerSched)
		}
		mgmtSrv.SetHeartbeatScheduler(heartbeatSched)
		for i, e := range engines {
			rt.registerManagement(builtProjs[i].Name, e)
		}
		mgmtSrv.SetHotLoadFunc(rt.HotLoad)
		mgmtSrv.SetHotRemoveFunc(rt.HotRemove)
		mgmtSrv.SetImageGenerator(buildImageGenerator(cfg))
		if bridgeSrv != nil {
			mgmtSrv.SetBridgeServer(bridgeSrv)
		}
		mgmtSrv.SetSetupFeishuSave(saveFeishuSetup)
		wireLivestreamRooms(mgmtSrv, configPath, cfg.DataDir, roomListeners)
		// 接入应用 (#150): read config.toml per request so a `module add|disable` run outside
		// the service shows up without a restart; a read error keeps the last good rows.
		mgmtSrv.SetPlatformModules(func() map[string]core.PlatformModule {
			fresh, err := config.LoadForSetup(configPath)
			if err != nil {
				slog.Warn("modules: reload config", "error", err)
				fresh = cfg
			}
			rows := map[string]core.PlatformModule{}
			for name, st := range config.ModuleStates(fresh) {
				rows[name] = core.PlatformModule{Enabled: st.Enabled, Disabled: st.Disabled}
			}
			addLivestreamModuleRooms(rows, fresh.Projects)
			return rows
		})
		// 插件 (#150 第 b 项): what config.toml allows for installs. Read from the startup config
		// rather than per request: an install is a deliberate, infrequent act, and the switch is
		// the kind of thing a person changes and then restarts for.
		mgmtSrv.SetPluginInstallPolicy(func() core.PluginInstallPolicy {
			return core.PluginInstallPolicy{
				AllowNonRegistry: cfg.Plugins.AllowNonRegistry != nil && *cfg.Plugins.AllowNonRegistry,
				Registry:         cfg.Plugins.Registry,
			}
		})
		mgmtSrv.SetWizard(configWizardStore{}, cfg.DataDir)
		mgmtSrv.SetWikiSubScript(subWikiScript(cfg))
		mgmtSrv.SetSetupWeixinSave(func(req core.WeixinSetupSaveRequest) error {
			_, err := config.EnsureProjectWithWeixinPlatform(config.EnsureProjectWithWeixinOptions{
				ProjectName: req.ProjectName,
				WorkDir:     req.WorkDir,
				AgentType:   req.AgentType,
			})
			if err != nil {
				return fmt.Errorf("ensure project: %w", err)
			}
			_, err = config.SaveWeixinPlatformCredentials(config.WeixinCredentialUpdateOptions{
				ProjectName:       req.ProjectName,
				Token:             req.Token,
				BaseURL:           req.BaseURL,
				AccountID:         req.IlinkBotID,
				ScannedUserID:     req.IlinkUserID,
				SetAllowFromEmpty: true,
			})
			return err
		})
		mgmtSrv.SetAddPlatformToProject(func(projectName, platType string, opts map[string]any, workDir, agentType string) error {
			if opts == nil {
				opts = map[string]any{}
			}
			return config.AddPlatformToProject(projectName, config.PlatformConfig{Type: platType, Options: opts}, workDir, agentType)
		})
		mgmtSrv.SetRemoveProject(config.RemoveProject)
		mgmtSrv.SetSaveProjectSettings(saveProjectSettingsFunc)
		mgmtSrv.SetGetProjectConfig(config.GetProjectConfigDetails)
		mgmtSrv.SetQQSettingsFuncs(
			func(name string) (*core.QQSettings, error) {
				s, err := config.GetQQSettings(name)
				if err != nil {
					return nil, err
				}
				return &core.QQSettings{
					Configured:            s.Configured,
					WSURL:                 s.WSURL,
					HTTPURL:               s.HTTPURL,
					TokenSet:              s.TokenSet,
					AllowFrom:             s.AllowFrom,
					ShareSessionInChannel: s.ShareSessionInChannel,
					SplitBubbles:          s.SplitBubbles,
					AllowGroupsWith:       s.AllowGroupsWith,
					CommandAllowFrom:      s.CommandAllowFrom,
					SaveImagesDir:         s.SaveImagesDir,
					AllowQzone:            s.AllowQzone,
					AllowAvatar:           s.AllowAvatar,
				}, nil
			},
			func(name string, u core.QQSettingsUpdate) ([]string, error) {
				return config.UpdateQQSettings(name, config.QQSettingsUpdate{
					WSURL:                 u.WSURL,
					HTTPURL:               u.HTTPURL,
					Token:                 u.Token,
					AllowFrom:             u.AllowFrom,
					ShareSessionInChannel: u.ShareSessionInChannel,
					SplitBubbles:          u.SplitBubbles,
					AllowGroupsWith:       u.AllowGroupsWith,
					CommandAllowFrom:      u.CommandAllowFrom,
					SaveImagesDir:         u.SaveImagesDir,
					AllowQzone:            u.AllowQzone,
					AllowAvatar:           u.AllowAvatar,
				})
			},
		)
		// Official QQ Bot (platform type "qqbot"): its own panel and API, because it
		// shares no option with the OneBot bridge above (#710 件 5).
		mgmtSrv.SetQQBotSettingsFuncs(
			func(name string) (*core.QQBotSettings, error) {
				s, err := config.GetQQBotSettings(name)
				if err != nil {
					return nil, err
				}
				return &core.QQBotSettings{
					Configured:            s.Configured,
					AppIDSet:              s.AppIDSet,
					AppSecretSet:          s.AppSecretSet,
					Sandbox:               s.Sandbox,
					AllowFrom:             s.AllowFrom,
					ShareSessionInChannel: s.ShareSessionInChannel,
					MarkdownSupport:       s.MarkdownSupport,
				}, nil
			},
			func(name string, u core.QQBotSettingsUpdate) ([]string, error) {
				return config.UpdateQQBotSettings(name, config.QQBotSettingsUpdate{
					AppSecret:             u.AppSecret,
					Sandbox:               u.Sandbox,
					ShareSessionInChannel: u.ShareSessionInChannel,
					MarkdownSupport:       u.MarkdownSupport,
					AllowFrom:             u.AllowFrom,
				})
			},
		)
		mgmtSrv.SetSaveProviderRefs(config.SaveProviderRefs)
		mgmtSrv.SetSaveProviderAPIKey(config.SaveProviderAPIKey)
		mgmtSrv.SetSaveAgentEnv(config.SaveAgentEnv)
		mgmtSrv.SetSecretDataDir(cfg.DataDir)
		mgmtSrv.SetKeyRequestOpener(keyRequestOpener(cfg.Management.Host, port, cfg.Management.Token))
		mgmtSrv.SetConfigFilePath(configPath)
		if initialHash, err := core.ComputeConfigFileHash(configPath); err == nil {
			mgmtSrv.SetAppliedConfigHash(initialHash)
		}
		mgmtSrv.SetConfigValidator(func(path string) error {
			_, err := config.ValidateConfigFile(path, false)
			return err
		})
		wireGlobalSettings(mgmtSrv)
		wireFeatures(mgmtSrv)
		wireAutostart(mgmtSrv)
		wirePetControl(mgmtSrv, cfg, configPath)
		mgmtSrv.SetListGlobalProviders(func() ([]core.GlobalProviderInfo, error) {
			providers, err := config.ListGlobalProviders()
			if err != nil {
				return nil, err
			}
			out := make([]core.GlobalProviderInfo, len(providers))
			for i, p := range providers {
				out[i] = configProviderToGlobal(p)
			}
			return out, nil
		})
		mgmtSrv.SetAddGlobalProvider(func(info core.GlobalProviderInfo) error {
			return config.AddGlobalProvider(globalProviderToConfig(info))
		})
		mgmtSrv.SetUpdateGlobalProvider(func(name string, info core.GlobalProviderInfo) error {
			return config.UpdateGlobalProvider(name, globalProviderToConfig(info))
		})
		mgmtSrv.SetRemoveGlobalProvider(func(name string) error {
			return config.RemoveGlobalProvider(name)
		})
		mgmtSrv.SetFetchPresets(core.FetchProviderPresets)
		mgmtSrv.SetFetchSkillPresets(core.FetchSkillPresets)
		if cfg.ProviderPresetsURL != "" {
			core.SetPresetsURL(cfg.ProviderPresetsURL)
		}
		mgmtSrv.SetListCCSwitchProviders(listCCSwitchProvidersForWeb)
		if handedMgmt == nil {
			mgmtSrv.Start()
		}
	}

	// Start internal API server for CLI send
	apiSrv, err := core.NewAPIServer(cfg.DataDir)
	if err != nil {
		slog.Warn("api server unavailable", "error", err)
	} else {
		globalAPIServer = apiSrv
		apiSrv.SetMaxAttachmentSize(resolveMaxAttachmentSize(cfg))
		apiSrv.SetFeatureList(featureList)

		relayMgr := core.NewRelayManager(cfg.DataDir)
		if cfg.Relay.TimeoutSecs != nil {
			secs := *cfg.Relay.TimeoutSecs
			if secs <= 0 {
				relayMgr.SetTimeout(0)
			} else {
				relayMgr.SetTimeout(time.Duration(secs) * time.Second)
			}
		}
		relayMgr.SetVisibility(cfg.Relay.Visibility)
		apiSrv.SetRelayManager(relayMgr)

		// Create shared DirHistory for all engines
		dirHistory := core.NewDirHistory(cfg.DataDir)

		rt.apiSrv, rt.relayMgr, rt.dirHistory = apiSrv, relayMgr, dirHistory
		for i, e := range engines {
			rt.registerAPI(builtProjs[i].Name, e, effectiveWorkDirs[i])
		}
		if cronSched != nil {
			apiSrv.SetCronScheduler(cronSched)
		}
		if timerSched != nil {
			apiSrv.SetTimerScheduler(timerSched)
		}
		apiSrv.Start()
	}

	gateSup, err := startGate(cfg)
	if err != nil {
		slog.Error("gate team synchronization failed; local gate not started, other projects continue", "error", err)
	}

	slog.Info("bothouse is running", "projects", len(engines))
	rt.setReady(true)
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	watchOpts := []func(*configAccessWatcher){withStartedEntriesLookup(rt.startedEntriesForEngine)}
	if mgmtSrv != nil {
		watchOpts = append(watchOpts, withConfigWatchCallbacks(
			func(err error) { mgmtSrv.RecordConfigReloadError(err.Error()) },
			func() { mgmtSrv.ClearConfigReloadError() },
		))
	}
	go watchConfigAccess(watchCtx, configPath, rt.runningEnginesByName, cfg, watchOpts...)
	// #2349: tell the owner when startup had to put the last good config back (platforms need a moment to connect).
	go func() { time.Sleep(20 * time.Second); core.FlushLineHealthStartNote(rt.runningEngines()) }()

	// After startup, check if we were restarted and queue the success
	// notification. The engine dispatches it on the first OnPlatformReady
	// for the target platform (or with a 10s safety timeout), so async
	// platforms that need 2-3s to actually connect (e.g. Telegram) do not
	// silently drop the notify. See issue #1383.
	if notify := core.ConsumeRestartNotify(cfg.DataDir); notify != nil {
		slog.Info("post-restart: queuing success notification", "platform", notify.Platform, "session", notify.SessionKey)
		for _, e := range engines {
			e.SetPendingRestartNotify(notify)
		}
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	handleDumpSignal() // `kill -USR1 <pid>` logs goroutine stacks (unix only)

	var restartReq *core.RestartRequest
	retire := false
	select {
	case <-retireSignals:
		retire = true
		slog.Info("shutdown requested", "source", "keeper_handover")
	case sig := <-sigCh:
		slog.Info("shutdown requested", "source", "system_signal", "signal", sig.String())
	case <-desktopShutdown:
		slog.Info("shutdown requested", "source", "tray")
		// #3061: the user quit; the channel page must not start the bridge again, and goes too.
		core.MarkUserQuit(configPath)
		core.StopChannelPageOnQuit()
		defer stopDesktopService()
	case req := <-core.RestartCh:
		restartReq = &req
		slog.Info("shutdown requested", "source", "restart_command", "session", req.SessionKey)
		slog.Info("restart requested via /restart command", "session", req.SessionKey, "platform", req.Platform)
	}

	stopRooms()
	if retire {
		// #2481 overlapped restart: give the bridge to the next worker now, finish this one's turns.
		watchCancel()
		runningEngines := rt.stopAccepting()
		if mgmtSrv != nil {
			mgmtSrv.Stop()
		}
		if bridgeSrv != nil {
			bridgeSrv.Stop()
		}
		if webhookSrv != nil {
			webhookSrv.Stop()
		}
		heartbeatSched.Stop()
		if timerSched != nil {
			timerSched.Retire()
		}
		if cronSched != nil {
			cronSched.Stop()
		}
		if apiSrv != nil {
			apiSrv.Stop()
		}
		if cuaHost != nil {
			cuaHost.Stop()
		}
		// Allow accepted orders to return before the new worker takes over
		// the database. Leave room in the keeper's 30s handover budget.
		if next != nil {
			core.DrainNextOrders(runningEngines, 15*time.Second)
		}
		gateSup.Stop()
		if next != nil {
			clock.Close()
			next.Close()
		}
		instanceLock.Release()
		dataDirLock.Release()
		r := core.BeginRetire(cfg.DataDir, runningEngines)
		go func() { // daemon stop / logout while retiring: stop as before
			<-sigCh
			r.Abort()
		}()
		left := r.Wait()
		for _, e := range runningEngines {
			if err := e.Stop(); err != nil {
				slog.Error("shutdown error", "error", err)
			}
		}
		r.Finish()
		slog.Info("bye (retired)", "cut_turns", left)
		if logCloser != nil {
			logCloser.Close()
		}
		return
	}

	slog.Info("shutting down...")
	watchCancel()
	runningEngines := rt.stopAccepting() // startup's engines plus the hot-loaded ones
	if core.DesktopTray() && restartReq != nil {
		// #2463: tell the restarted image whether the window was open. Without this the Windows
		// restart child looked like a start by hand and reopened the window; with no
		// BothouseWindow.exe that fell back to a new browser tab on every restart.
		rememberDesktopWindowForRestart()
	}
	if mgmtSrv != nil {
		mgmtSrv.Stop()
	}
	if bridgeSrv != nil {
		bridgeSrv.Stop()
	}
	if webhookSrv != nil {
		webhookSrv.Stop()
	}
	heartbeatSched.Stop()
	if timerSched != nil {
		timerSched.Stop()
	}
	if cronSched != nil {
		cronSched.Stop()
	}
	if apiSrv != nil {
		apiSrv.Stop()
	}
	if cuaHost != nil {
		cuaHost.Stop()
	}
	if next != nil {
		// A regular launchd shutdown has only 4.5s total.
		core.DrainNextOrders(runningEngines, time.Second)
	}
	for _, e := range runningEngines {
		if err := e.Stop(); err != nil {
			slog.Error("shutdown error", "error", err)
		}
	}
	gateSup.Stop()
	if logCloser != nil {
		logCloser.Close()
	}
	if next != nil {
		clock.Close()
		next.Close()
	}
	instanceLock.Release()

	if restartReq != nil {
		if err := core.SaveRestartNotify(cfg.DataDir, *restartReq); err != nil {
			slog.Error("restart: save notify failed", "error", err)
		}
		execPath, err := os.Executable()
		if err != nil {
			slog.Error("restart: cannot determine executable path", "error", err)
			os.Exit(1)
		}
		// After self-update, os.Executable() may return the backup path (.old / .old-<n>).
		// Restart from the updated binary instead.
		execPath = core.BinaryFromBackupPath(execPath)
		slog.Info("restarting...", "path", execPath, "args", os.Args)
		if core.DesktopTray() && !restartReplacesImage {
			// exec(2) on macOS swaps this image in place and the tray goes with it; quitting it here is
			// [NSApp terminate:], which exited the whole app before the exec ran.
			quitDesktopTray()
		}
		dataDirLock.Release()
		if err := restartProcess(execPath); err != nil {
			slog.Error("restart: failed", "error", err)
			os.Exit(1)
		}
	}

	slog.Info("bye")
}

// errSkipProject: buildProject left the project out (all its platforms are disabled, its agent CLI is not installed, or its multi-workspace base_dir could not be
// created). Startup goes on without it, as it always did.
var errSkipProject = errors.New("project skipped")

// builtProject is what buildProject made, as far as it got (on an error the caller cleans up).
type builtProject struct {
	agent   core.Agent
	engine  *core.Engine
	workDir string // the effective work_dir (project state may override the configured one)
}

// buildProject creates one project's agent, platforms and Engine with all its settings. Nothing is
// started or registered with the process-wide services. Startup exits on an error (as before);
// hot loading only marks that project as failed.
func buildProject(cfg *config.Config, configPath string, rootOpts rootCLIOptions, proj config.ProjectConfig) (builtProject, error) {
	var b builtProject
	active := proj.ActivePlatforms()
	if len(active) == 0 { // every platform stopped with `module disable`: the role's files stay, it just doesn't run
		slog.Info("project not started: all its platforms are disabled", "project", proj.Name)
		return b, errSkipProject
	}
	// Inject project-level run_as_user / run_as_env into the agent's
	// opts map so agents that support isolation can pick them up
	// without needing their own top-level config plumbing.
	if proj.RunAsUser != "" {
		if proj.Agent.Options == nil {
			proj.Agent.Options = map[string]any{}
		}
		proj.Agent.Options["run_as_user"] = proj.RunAsUser
		if len(proj.RunAsEnv) > 0 {
			proj.Agent.Options["run_as_env"] = proj.RunAsEnv
		}
	}
	fixDisplayNameModels(&proj)
	agent, err := core.CreateAgent(proj.Agent.Type, buildAgentOptions(cfg.DataDir, proj))
	if errors.Is(err, core.ErrCLINotFound) { // #1662: the other roles still run; this one waits for its CLI
		slog.Error("project not started: its agent CLI is not installed", "project", proj.Name, "error", err)
		return b, errSkipProject
	}
	if err != nil {
		slog.Error("failed to create agent", "project", proj.Name, "error", err)
		return b, fmt.Errorf("create agent: %w", err)
	}
	b.agent = agent

	providerWiring := wireAgentProviders(agent, proj.Agent)

	var platforms []core.Platform
	for _, pc := range active {
		opts := make(map[string]any, len(pc.Options)+2)
		for k, v := range pc.Options {
			opts[k] = v
		}
		opts["cc_data_dir"] = cfg.DataDir
		opts["cc_project"] = proj.Name
		if pc.Type == "twitch" || pc.Type == "youtube" {
			opts["cc_livestream_broadcast"] = configuredLivestreamBroadcast(opts)
		}
		if pc.Type == "twitch" {
			opts["cc_save_twitch_refresh_token"] = func(previous, next string) error {
				return config.SaveTwitchRefreshToken(proj.Name, previous, next)
			}
		}
		if pc.Type == "cloud_web" {
			opts["cc_agent_type"] = proj.Agent.Type
			model, _ := proj.Agent.Options["model"].(string)
			if model == "" {
				if ms, ok := agent.(core.ModelSwitcher); ok {
					model = ms.GetModel()
				}
			}
			if model != "" {
				opts["cc_model"] = model
			}
		}
		p, err := core.CreatePlatform(pc.Type, opts)
		if err != nil {
			slog.Error("failed to create platform", "project", proj.Name, "type", pc.Type, "error", err)
			return b, fmt.Errorf("create platform %s: %w", pc.Type, err)
		}
		platforms = append(platforms, p)
	}

	workDir, _ := proj.Agent.Options["work_dir"].(string)
	projectState := core.NewProjectStateStore(projectStatePath(cfg.DataDir, proj.Name))
	effectiveWorkDir := applyProjectStateOverride(proj.Name, agent, workDir, projectState)
	startInitialRefreshIfReady(agent, providerWiring)
	sessionFile := sessionStorePath(cfg.DataDir, proj.Name, effectiveWorkDir)

	// Parse language setting
	var lang core.Language
	switch cfg.Language {
	case "zh", "chinese":
		lang = core.LangChinese
	case "zh-TW", "zh_TW", "zhtw":
		lang = core.LangTraditionalChinese
	case "ja", "japanese":
		lang = core.LangJapanese
	case "es", "spanish":
		lang = core.LangSpanish
	case "en", "english":
		lang = core.LangEnglish
	default:
		lang = core.LangAuto // auto-detect
	}

	opts := core.EngineOptions{
		Name: proj.Name, Agent: agent, Platforms: platforms, SessionStorePath: sessionFile, Lang: lang,
		BaseWorkDir:  workDir,
		ProjectState: projectState,
		DataDir:      cfg.DataDir,
	}
	// An early return still hands an engine to startProject, which stops it.
	bareEngine := func() *core.Engine {
		return core.NewEngine(proj.Name, agent, platforms, sessionFile, lang)
	}
	if proj.PublicProgressEnabled() {
		pp := &core.PublicProgressOptions{}
		if proj.PublicProgressThreadArchiveMins != nil {
			d := time.Duration(*proj.PublicProgressThreadArchiveMins) * time.Minute
			pp.ThreadArchiveAfter = &d
		}
		if proj.PublicProgressResultReadyArchiveMins != nil {
			d := time.Duration(*proj.PublicProgressResultReadyArchiveMins) * time.Minute
			pp.ResultReadyThreadArchiveAfter = &d
		}
		opts.PublicProgress = pp
	}

	// Wire multi-workspace mode
	if proj.Mode == "multi-workspace" {
		baseDir := proj.BaseDir
		if strings.HasPrefix(baseDir, "~/") {
			home, _ := os.UserHomeDir()
			baseDir = filepath.Join(home, baseDir[2:])
		}
		if err := os.MkdirAll(baseDir, 0o755); err != nil {
			slog.Error("failed to create base_dir", "path", baseDir, "err", err)
			b.engine = bareEngine()
			return b, errSkipProject
		}
		mw := &core.MultiWorkspaceOptions{
			BaseDir:             baseDir,
			BindingStorePath:    filepath.Join(cfg.DataDir, "workspace_bindings.json"),
			InitAllowLocalPaths: proj.WorkspaceInitAllowLocalPaths,
			SkipGit:             proj.SkipGit,
		}
		idleMins := cfg.WorkspaceIdleTimeoutMins
		if idleMins == nil && proj.WorkspaceIdleTimeoutMinsLegacy != nil {
			slog.Warn("workspace_idle_timeout_mins under [[projects]] is deprecated; move it to the top level of config.toml. Honoring the legacy value for backwards compatibility.",
				"project", proj.Name, "value", *proj.WorkspaceIdleTimeoutMinsLegacy)
			idleMins = proj.WorkspaceIdleTimeoutMinsLegacy
		}
		if idleMins != nil {
			var d time.Duration
			if mins := *idleMins; mins > 0 {
				d = time.Duration(mins) * time.Minute
			}
			mw.IdleTimeout = &d
		}
		opts.MultiWorkspace = mw
		slog.Info("multi-workspace mode enabled", "project", proj.Name, "base_dir", baseDir)
	}

	// Wire terminal observation (--observe / [projects.observe])
	observeEnabled := rootOpts.observe
	obsChan := rootOpts.observeChannel
	if proj.Observe != nil {
		if !observeEnabled && proj.Observe.Enabled {
			observeEnabled = true
		}
		if obsChan == "" && proj.Observe.Channel != "" {
			obsChan = proj.Observe.Channel
		}
	}
	if observeEnabled && obsChan == "" {
		// #2811: said and skipped; an error here took the whole bridge down at every start
		slog.Error("observe: no channel set, terminal sessions are not forwarded (use --observe-channel or set channel in [projects.observe])", "project", proj.Name)
		observeEnabled = false
	}
	if observeEnabled {
		hasSlack := false
		for _, p := range platforms {
			if p.Name() == "slack" {
				hasSlack = true
				break
			}
		}
		if !hasSlack {
			slog.Warn("observe requires a Slack platform; ignoring")
		} else {
			projectDir := resolveClaudeProjectDir(workDir)
			if projectDir == "" {
				slog.Warn("observe: could not find Claude Code project directory", "workDir", workDir)
			} else {
				opts.Observe = &core.ObserveOptions{ProjectDir: projectDir, SessionKey: fmt.Sprintf("slack:%s", obsChan)}
			}
		}
	}

	opts.Save = core.EngineSaveFuncs{
		CommandAdd: func(name, description, prompt, exec, workDir string) error {
			return config.AddCommand(config.CommandConfig{Name: name, Description: description, Prompt: prompt, Exec: exec, WorkDir: workDir})
		},
		CommandDel: func(name string) error {
			return config.RemoveCommand(name)
		},
		AliasAdd: func(name, command string) error {
			return config.AddAlias(config.AliasConfig{Name: name, Command: command})
		},
		AliasDel: func(name string) error {
			return config.RemoveAlias(name)
		},
		Display: func(mode *string, thinkingMessages *bool, thinkingMaxLen, toolMaxLen *int, toolMessages *bool) error {
			return config.SaveDisplayConfig(mode, thinkingMessages, thinkingMaxLen, toolMaxLen, toolMessages)
		},
	}

	// Wire shell configuration
	shell, shellFlag, shellProfile := config.EffectiveShell(cfg, &proj)
	opts.Shell = core.ShellOptions{Shell: shell, Flag: shellFlag, Profile: shellProfile}

	// Wire hooks
	if len(cfg.Hooks) > 0 {
		coreHooks := make([]core.HookConfig, len(cfg.Hooks))
		for i, h := range cfg.Hooks {
			coreHooks[i] = core.HookConfig{
				Event:   h.Event,
				Type:    h.Type,
				Command: h.Command,
				URL:     h.URL,
				Timeout: h.Timeout,
				Async:   h.Async,
			}
		}
		opts.Hooks = core.NewHookManager(proj.Name, coreHooks, shell, shellFlag, shellProfile)
	}

	// Wire local reference normalization / rendering
	opts.References = core.ReferenceRenderCfg{
		NormalizeAgents: proj.References.NormalizeAgents,
		RenderPlatforms: proj.References.RenderPlatforms,
		DisplayPath:     proj.References.DisplayPath,
		MarkerStyle:     proj.References.MarkerStyle,
		EnclosureStyle:  proj.References.EnclosureStyle,
	}

	// Wire streaming preview
	{
		spcfg := core.DefaultStreamPreviewCfg()
		if cfg.StreamPreview.Enabled != nil {
			spcfg.Enabled = *cfg.StreamPreview.Enabled
		}
		if cfg.StreamPreview.IntervalMs != nil {
			spcfg.IntervalMs = *cfg.StreamPreview.IntervalMs
		}
		if cfg.StreamPreview.MinDeltaChars != nil {
			spcfg.MinDeltaChars = *cfg.StreamPreview.MinDeltaChars
		}
		if cfg.StreamPreview.MaxChars != nil {
			spcfg.MaxChars = *cfg.StreamPreview.MaxChars
		}
		if cfg.StreamPreview.DisabledPlatforms != nil {
			spcfg.DisabledPlatforms = cfg.StreamPreview.DisabledPlatforms
		}
		opts.StreamPreview = spcfg
	}

	engine, err := core.NewEngineWithOptions(opts)
	b.engine = engine
	if err != nil {
		slog.Error("public progress initialization failed", "error", err)
		return b, fmt.Errorf("public progress: %w", err)
	}

	// Everything a config reload may change is applied by one function, shared with reloadConfigEntries.
	applyProjectSettings(engine, cfg, proj)

	// Wire speech-to-text if enabled
	if cfg.Speech.Enabled {
		speechCfg := core.SpeechCfg{
			Enabled:  true,
			Language: cfg.Speech.Language,
		}
		switch cfg.Speech.Provider {
		case "groq":
			apiKey := cfg.Speech.Groq.APIKey
			model := cfg.Speech.Groq.Model
			if model == "" {
				model = "whisper-large-v3-turbo"
			}
			if apiKey != "" {
				speechCfg.STT = core.NewOpenAIWhisper(apiKey, "https://api.groq.com/openai/v1", model)
			} else {
				slog.Warn("speech: groq provider enabled but api_key is empty")
			}
		case "qwen":
			apiKey := cfg.Speech.Qwen.APIKey
			baseURL := cfg.Speech.Qwen.BaseURL
			model := cfg.Speech.Qwen.Model
			if apiKey != "" {
				speechCfg.STT = core.NewQwenASR(apiKey, baseURL, model)
			} else {
				slog.Warn("speech: qwen provider enabled but api_key is empty")
			}
		case "gemini":
			apiKey := cfg.Speech.Gemini.APIKey
			model := cfg.Speech.Gemini.Model
			if apiKey != "" {
				speechCfg.STT = core.NewGeminiSTT(apiKey, model)
			} else {
				slog.Warn("speech: gemini provider enabled but api_key is empty")
			}
		default: // "openai" or unspecified
			apiKey := cfg.Speech.OpenAI.APIKey
			baseURL := cfg.Speech.OpenAI.BaseURL
			model := cfg.Speech.OpenAI.Model
			if apiKey != "" {
				speechCfg.STT = core.NewOpenAIWhisper(apiKey, baseURL, model)
			} else {
				slog.Warn("speech: openai provider enabled but api_key is empty")
			}
		}
		if speechCfg.STT != nil {
			engine.SetSpeechConfig(speechCfg)
			slog.Info("speech: enabled", "provider", cfg.Speech.Provider)
		}
	}

	// Wire text-to-speech if enabled
	ttsEffective := config.ResolveTTSConfigForProject(cfg.TTS, proj.Name)
	if ttsEffective.Enabled {
		ttsCfg := &core.TTSCfg{
			Enabled:      true,
			Voice:        ttsEffective.Voice,
			LanguageType: ttsEffective.LanguageType,
			Speed:        ttsEffective.Speed,
			MaxTextLen:   ttsEffective.MaxTextLen,
		}
		initMode := ttsEffective.TTSMode
		switch initMode {
		case "always", "voice_only":
		case "":
			initMode = "voice_only"
		default:
			slog.Warn("tts: invalid tts_mode in config, falling back to voice_only", "tts_mode", initMode)
			initMode = "voice_only"
		}
		ttsCfg.SetTTSMode(initMode)
		switch ttsEffective.Provider {
		case "qwen":
			apiKey := cfg.TTS.Qwen.APIKey
			baseURL := cfg.TTS.Qwen.BaseURL
			model := cfg.TTS.Qwen.Model
			if apiKey != "" {
				ttsCfg.TTS = core.NewQwenTTS(apiKey, baseURL, model, nil)
				ttsCfg.Provider = "qwen"
			} else {
				slog.Warn("tts: qwen provider enabled but api_key is empty")
			}
		case "minimax":
			apiKey := cfg.TTS.MiniMax.APIKey
			baseURL := cfg.TTS.MiniMax.BaseURL
			model := cfg.TTS.MiniMax.Model
			if apiKey == "" {
				localCfg, err := config.LoadMiniMaxLocalConfig(cfg.DataDir, cfg.TTS.MiniMax.ConfigFile)
				if err != nil {
					slog.Warn("tts: failed to load minimax local config", "error", err)
				} else {
					apiKey = localCfg.APIKey
					if baseURL == "" {
						if localCfg.BaseURL != "" {
							baseURL = localCfg.BaseURL
						} else if localCfg.APIHost != "" {
							baseURL = localCfg.APIHost
						}
					}
				}
			}
			if apiKey != "" {
				ttsCfg.TTS = core.NewMiniMaxTTS(apiKey, baseURL, model, nil)
				ttsCfg.Provider = "minimax"
			} else {
				slog.Warn("tts: minimax provider enabled but api_key is empty")
			}
		case "mimo":
			apiKey := cfg.TTS.Mimo.APIKey
			baseURL := cfg.TTS.Mimo.BaseURL
			model := cfg.TTS.Mimo.Model
			if apiKey != "" {
				ttsCfg.TTS = core.NewMimoTTS(apiKey, baseURL, model, nil)
				ttsCfg.Provider = "mimo"
			} else {
				slog.Warn("tts: mimo provider enabled but api_key is empty")
			}
		case "espeak":
			voice := ttsEffective.Voice
			if voice == "" {
				voice = "zh" // default to Chinese
			}
			ttsCfg.TTS = core.NewEspeakTTS("", voice)
			ttsCfg.Provider = "espeak"
		case "pico":
			voice := ttsEffective.Voice
			if voice == "" {
				voice = "zh-CN" // default to Chinese (Simplified)
			}
			ttsCfg.TTS = core.NewPicoTTS("", voice)
			ttsCfg.Provider = "pico"
		case "local":
			ttsCfg.TTS = core.NewLocalTTS(cfg.TTS.Local.BaseURL, time.Duration(cfg.TTS.Local.TimeoutSeconds)*time.Second, nil)
			ttsCfg.Provider = "local"
		case "edge":
			voice := ttsEffective.Voice
			if voice == "" {
				voice = "zh-CN-XiaoxiaoNeural" // default Chinese neural voice
			}
			ttsCfg.TTS = core.NewEdgeTTS(voice)
			ttsCfg.Provider = "edge"
		default: // "openai" or unspecified
			apiKey := cfg.TTS.OpenAI.APIKey
			baseURL := cfg.TTS.OpenAI.BaseURL
			model := cfg.TTS.OpenAI.Model
			if apiKey != "" {
				ttsCfg.TTS = core.NewOpenAITTS(apiKey, baseURL, model, nil)
				ttsCfg.Provider = "openai"
			} else {
				slog.Warn("tts: openai provider enabled but api_key is empty")
			}
		}
		if ttsCfg.TTS != nil {
			engine.SetTTSConfig(ttsCfg)
			engine.SetTTSSaveFunc(func(mode string) error {
				return config.SaveTTSMode(mode)
			})
			slog.Info("tts: enabled", "provider", ttsCfg.Provider, "voice", ttsCfg.Voice, "mode", initMode)
		}
	}

	// Set up save callback for auto-detected language
	if lang == core.LangAuto {
		engine.SetLanguageSaveFunc(func(l core.Language) error {
			return config.SaveLanguage(string(l))
		})
	}

	// Set up save callbacks for provider management
	projName := proj.Name
	engine.SetProviderSaveFunc(func(providerName string) error {
		return config.SaveActiveProvider(projName, providerName)
	})
	engine.SetProviderAddSaveFunc(func(p core.ProviderConfig) error {
		cp := config.ProviderConfig{
			Name: p.Name, APIKey: p.APIKey, BaseURL: p.BaseURL,
			Model: p.Model, Models: convertCoreModels(p.Models), Thinking: p.Thinking, Env: p.Env,
		}
		if p.CodexWireAPI != "" || len(p.CodexHTTPHeaders) > 0 {
			cp.Codex = &config.CodexProviderConfig{
				WireAPI: p.CodexWireAPI, HTTPHeaders: p.CodexHTTPHeaders,
			}
		}
		return config.AddProviderToConfig(projName, cp)
	})
	engine.SetProviderRemoveSaveFunc(func(name string) error {
		return config.RemoveProviderFromConfig(projName, name)
	})
	engine.SetProviderModelSaveFunc(func(providerName, model string) error {
		return config.SaveProviderModel(projName, providerName, model)
	})
	engine.SetProviderRefsSaveFunc(func(refs []string) error {
		return config.SaveProviderRefs(projName, refs)
	})
	engine.SetListGlobalProvidersFunc(func(agentType string) ([]core.ProviderConfig, error) {
		globals, err := config.ListGlobalProviders()
		if err != nil {
			return nil, err
		}
		var result []core.ProviderConfig
		for _, g := range globals {
			if len(g.AgentTypes) > 0 && !containsString(g.AgentTypes, agentType) {
				continue
			}
			result = append(result, configProviderToCore(g.ResolveForAgent(agentType)))
		}
		return result, nil
	})
	engine.SetModelSaveFunc(func(model string) error {
		return config.SaveAgentModel(projName, model)
	})
	engine.SetReasoningEffortSaveFunc(func(effort string) error {
		return config.SaveAgentReasoningEffort(projName, effort)
	})

	// Wire config reload
	capturedEngine := engine
	capturedProjName := projName
	startedPlatformEntries := toPlatformReloadEntries(proj.Platforms)
	engine.SetConfigReloadFunc(func() (*core.ConfigReloadResult, error) {
		return reloadConfigEntries(configPath, capturedProjName, capturedEngine, startedPlatformEntries)
	})

	// Wire /web command callbacks
	engine.SetWebSetupFunc(func() (int, string, bool, error) {
		mgmtToken := core.GenerateToken(16)
		bridgeToken := core.GenerateToken(16)
		result, err := config.EnableWebAdmin(mgmtToken, bridgeToken)
		if err != nil {
			return 0, "", false, err
		}
		return result.ManagementPort, result.ManagementToken, !result.AlreadyEnabled, nil
	})
	engine.SetWebStatusFunc(func() string {
		if cfg.Management.Enabled == nil || !*cfg.Management.Enabled {
			return ""
		}
		port := cfg.Management.Port
		if port == 0 {
			port = 9820
		}
		return fmt.Sprintf("http://localhost:%d", port)
	})
	b.workDir = effectiveWorkDir
	return b, nil
}

func runTopLevelCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	handler, ok := topLevelCommandHandlers[args[0]]
	if !ok {
		return false
	}
	handler(args[1:])
	return true
}

// rootConfigPath is the root --config flag, for subcommands that must find their own instance
// (`bothouse --config X update`).
var rootConfigPath string

type rootCLIOptions struct {
	headless       bool
	configPath     string
	force          bool
	observe        bool
	observeChannel string
	logMaxSize     string
	logMaxBackups  int
	showVersion    bool
	args           []string
}

func parseRootCLIOptions(args []string) (rootCLIOptions, error) {
	fs := flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = printUsage

	headless := fs.Bool("headless", false, "run without a desktop tray icon")
	configPath := fs.String("config", "", "path to config file (default: ./config.toml or ~/.bothouse/config.toml)")
	force := fs.Bool("force", false, "kill any existing instance with the same config before starting")
	observe := fs.Bool("observe", false, "observe native terminal Claude Code sessions and forward to Slack")
	observeChannel := fs.String("observe-channel", "", "Slack channel ID to forward terminal observations to (requires --observe)")
	logMaxSize := fs.String("log-max-size", "", "max bytes for the rotating log file (e.g. 10MB, 512K, 10485760); overrides CC_LOG_MAX_SIZE env var (default: 10MB)")
	logMaxBackups := fs.Int("log-max-backups", 0, "number of rotated log files to retain (.log.1 .. .log.N); overrides CC_LOG_MAX_BACKUPS env var (default: 3)")
	showVersion := fs.Bool("version", false, "print version and exit")

	if err := fs.Parse(args); err != nil {
		return rootCLIOptions{}, err
	}

	return rootCLIOptions{
		headless:       *headless,
		configPath:     *configPath,
		force:          *force,
		observe:        *observe,
		observeChannel: *observeChannel,
		logMaxSize:     *logMaxSize,
		logMaxBackups:  *logMaxBackups,
		showVersion:    *showVersion,
		args:           fs.Args(),
	}, nil
}

func validateNoExtraTopLevelArgs(args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("unknown top-level command: %s", args[0])
}

// sessionStorePath builds a unique filename from project name + work_dir.
// It checks for legacy session files (without the sessions/ subdirectory) in dataDir
// for backward compatibility; if found, uses that path. Otherwise uses dataDir/sessions/.
func sessionStorePath(dataDir, name, workDir string) string {
	var filename string
	if workDir == "" {
		filename = name + ".json"
	} else {
		abs, err := filepath.Abs(workDir)
		if err != nil {
			abs = workDir
		}
		h := sha256.Sum256([]byte(abs))
		short := hex.EncodeToString(h[:4])
		filename = fmt.Sprintf("%s_%s.json", name, short)
	}

	// Check legacy path in dataDir (without sessions/ subdirectory) for backward compatibility.
	// Also check for the older .sessions.json naming convention.
	for _, legacy := range []string{
		filepath.Join(dataDir, filename),
		filepath.Join(dataDir, strings.TrimSuffix(filename, ".json")+".sessions.json"),
	} {
		if _, err := os.Stat(legacy); err == nil {
			slog.Info("session: using legacy file in dataDir", "path", legacy)
			return legacy
		}
	}

	return filepath.Join(dataDir, "sessions", filename)
}

func projectStatePath(dataDir, projectName string) string {
	replacer := strings.NewReplacer(
		"\\", "_",
		"/", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
	)
	name := strings.TrimSpace(projectName)
	name = replacer.Replace(name)
	if name == "" {
		name = "project"
	}
	return filepath.Join(dataDir, "projects", name+".state.json")
}

func applyProjectStateOverride(projectName string, agent core.Agent, configuredWorkDir string, store *core.ProjectStateStore) string {
	effectiveWorkDir := configuredWorkDir
	if store == nil {
		return effectiveWorkDir
	}

	switcher, ok := agent.(core.WorkDirSwitcher)
	if !ok {
		return effectiveWorkDir
	}

	override := store.WorkDirOverride()
	if override == "" {
		return effectiveWorkDir
	}
	if abs, err := filepath.Abs(override); err == nil {
		override = abs
	}

	info, err := os.Stat(override)
	if err != nil || !info.IsDir() {
		slog.Warn("project_state: ignoring invalid work_dir override", "project", projectName, "work_dir", override)
		return effectiveWorkDir
	}

	switcher.SetWorkDir(override)
	slog.Info("project_state: applied work_dir override", "project", projectName, "work_dir", override)
	return override
}

// resolveClaudeProjectDir returns the Claude Code project directory for a given
// work directory, or "" if it doesn't exist.
func resolveClaudeProjectDir(workDir string) string {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	// Claude Code encodes paths by replacing os.PathSeparator with "-"
	// e.g. /home/leigh/workspace/cc-connect -> -home-leigh-workspace-cc-connect
	encoded := strings.ReplaceAll(workDir, string(os.PathSeparator), "-")
	dir := filepath.Join(homeDir, ".claude", "projects", encoded)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// resolveConfigPath determines which config file to use.
//
// Priority: subcommand's own --config → root --config → ./config.toml →
// ~/.cc-connect/config.toml. The root flag counts because `bothouse --config X
// provider list` names an instance just as `bothouse provider list --config X`
// does; before this it was read only by `update`, so the subcommand fell through
// to the default path and failed with "read config: open …config.toml: no such
// file" (#1384). An explicit subcommand flag still wins over the root one.
func resolveConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if rootConfigPath != "" {
		return rootConfigPath
	}
	if _, err := os.Stat("config.toml"); err == nil {
		return "config.toml"
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(ccconnect.DataDir(home), "config.toml")
	}
	return "config.toml"
}

func printUsage() {
	v := version
	if v == "" || v == "dev" {
		v = "dev"
	}

	// 检查是否有新版本可用并显示提示
	updateHint := getUpdateHintIfAvailable()

	fmt.Fprintf(os.Stderr, `
  bothouse %s%s

  Bridge your messaging platforms to local AI coding agents.
  Supports: Claude Code, Codex, Cursor, Gemini CLI, Qoder CLI, OpenCode
  Platforms: Feishu, Telegram, Slack, Discord, WeChat Work, Weixin, QQ, QQ Bot

  bothouse: https://github.com/zuiho-kai/bothouse (docs/GETTING_STARTED.md)

Usage:
  bothouse [flags]
  bothouse <command> [args]

Flags:
  --config <path>    Path to config file (default: ./config.toml or ~/.bothouse/config.toml)
  --headless         Run without a desktop tray icon
  --force            Kill any existing instance with the same config before starting
  --version          Print version and exit
  --help             Show this help message

Commands:
  setup              Configure bots (bothouse setup wizard; first run opens it in the browser)
    apply            One-shot config from JSON (for AI agents): setup apply -h lists every field
    clis             Local CLIs and whether they are logged in
    matrix           Third-party API providers × CLIs
    personas         Example personas

  web                Open the web admin (with no bots configured yet: the setup wizard)
  pet                Desktop pet on/off: dsh-pet's always-on-top window, driven by role events

  module             Platforms as optional modules (qq, discord, feishu, dsh, cloud_web, twitch, youtube)
    list             Which platforms are enabled / disabled / not configured
    add <platform>   Turn a platform back on, or show how to add it
    disable <platform>  Stop a platform, keeping its settings

  daemon             Manage bothouse as a background service (systemd/launchd/schtasks)
    install          Install and start the daemon service
    uninstall        Remove the daemon service
    start            Start the daemon
    stop             Stop the daemon
    restart          Restart the daemon
    status           Show daemon status
    logs             View daemon logs (-f to follow, -n N for last N lines)

  doctor             Run read-only diagnostics (processes, symlinks, channels, gate/rerank, config drift, LaunchAgent)
                     (--json for structured output, --fix for whitelisted safe reversible fixes)
    user-isolation   Audit run_as_user projects and emit an isolation report

  send               Send a message to an active session via internal API
                     (-m <text> | --stdin, -p <project>, -s <session>)

  identity           Signed caller identity of the current turn
  about              What bothouse is, how it compares, and this machine's roles/platforms
    token / show     Fetch this turn's signed token (who started the turn)
    pubkey           Print the bridge public key for guard hosts

  guard              Reference permission gate: verify caller token, check
                     policy, run the action as the mapped user, audit

  cron               Manage scheduled tasks
    add              Create a scheduled task (-c <expr> --prompt <text>)
    list             List scheduled tasks
    exec             Trigger a scheduled task immediately
    del              Delete a scheduled task by ID

  sessions           Browse session history
    list             List all sessions (pipe-friendly)
    show <id>        Show session messages (-n N for last N)
  session new        Reset this agent session after the current turn (--after-turn)

  report             Read-only reports from local data
    file-frequency   Files read most often (events.jsonl; Claude Code fallback)

  handoff            Manually hand the primary role to another connected bot
    status           Show the current primary role and the last switch record
    show             Print the stored handoff snapshot (works while stopped)
    switch           Switch the primary role (--to <project>; needs the running bridge)

  agent-sid          Print the agent session ID for the current session

  relay              Cross-project message relay
    send             Send a message to another project and get the response

  provider           Manage API providers for projects
    add              Add a provider (--project, --name, --api-key, ...)
    list             List providers (--project)
    remove           Remove a provider (--project, --name)
    import           Import providers from cc-switch
    ask-key          Ask the user for a role's API key in a popup (never printed)

  secret             Sensitive values the AI uses by name, never sees
    ask              Ask the user for a password/token/app secret in a popup (--name, --desc, --env)
    list             List secret names (no values)
    run              Run a command with a secret in $BH_SECRET, output masked

  feishu             Setup Feishu/Lark bot credentials
    setup            Smart setup (QR create or bind when --app is provided)
    new              Force QR onboarding to create a new bot
    bind             Bind existing app_id/app_secret

  weixin             Setup Weixin personal (ilink) via QR or token
    setup            QR login, or bind when --token is provided
    new              Force QR login
    bind             Bind existing ilink bot token

  config             Manage configuration
    example          Print a complete annotated config.toml example
    format           Format the config file (alias: fmt)
    path             Print the resolved config file path

  isolation          Manage per-channel memory and context isolation
    status           Show isolation state and rules
    enable/disable   Turn channel_isolation.enabled on or off in config.toml
    set / remove     Configure blocked roles for a channel

  computer           Computer use (desktop app; off until installed)
    install          Download the pinned cua-driver, check SHA-256, turn computer use on
    status           Show whether the driver is installed, its version and path

  update             Check for updates and upgrade the binary (--pre for beta)
  check-update       Check if a newer version is available
  config-example     (deprecated: use 'config example' instead)

Examples:
  bothouse                          Start (no config yet: opens the setup wizard)
  bothouse setup apply --json r.json  Configure bots from a JSON request
  bothouse --config /path/to.toml   Start with a specific config file
  bothouse daemon install           Install as a system service
  bothouse daemon logs -f           Follow daemon logs
  bothouse send -m "hello"          Send a message to the active session
  bothouse cron list                List all scheduled tasks
  bothouse feishu setup             Setup Feishu/Lark bot credentials
  bothouse weixin setup             Setup Weixin (ilink) with QR or --token
  bothouse update                   Update to the latest version
  bothouse config format            Format the config file
  bothouse config example > c.toml  Save example config to a file

`, v, updateHint)
}

func setupLogger(level string, w io.Writer) {
	var logLevel slog.Level
	switch level {
	case "debug":
		logLevel = slog.LevelDebug
	case "warn":
		logLevel = slog.LevelWarn
	case "error":
		logLevel = slog.LevelError
	default:
		logLevel = slog.LevelInfo
	}
	if w == nil {
		w = os.Stdout
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{
		Level: logLevel,
	})))
}

func toPlatformReloadEntries(ps []config.PlatformConfig) []core.PlatformReloadEntry {
	out := make([]core.PlatformReloadEntry, len(ps))
	for i, p := range ps {
		out[i] = core.PlatformReloadEntry{
			Type:     p.Type,
			Disabled: p.Disabled,
			Options:  p.Options,
		}
	}
	return out
}

func saveProjectSettingsFunc(name string, u core.ProjectSettingsUpdate) error {
	return config.SaveProjectSettings(name, config.ProjectSettingsUpdate{
		DisplayName: u.DisplayName, NameCustomized: u.NameCustomized,
		Language:          u.Language,
		AdminFrom:         u.AdminFrom,
		DisabledCommands:  u.DisabledCommands,
		WorkDir:           u.WorkDir,
		Mode:              u.Mode,
		AgentType:         u.AgentType,
		PlatformAllowFrom: u.PlatformAllowFrom,
		Users:             usersUpdateToConfig(u.Users),
	})
}

func usersUpdateToConfig(u *core.ProjectUsersUpdate) *config.UsersConfig {
	if u == nil {
		return nil
	}
	roles := make(map[string]config.RoleConfig, len(u.Roles))
	for _, r := range u.Roles {
		var rl *config.RateLimitConfig
		if r.RateLimit != nil {
			maxMsg := r.RateLimit.MaxMessages
			winSecs := int(r.RateLimit.Window / time.Second)
			rl = &config.RateLimitConfig{
				MaxMessages: &maxMsg,
				WindowSecs:  &winSecs,
			}
		}
		roles[r.Name] = config.RoleConfig{
			UserIDs:          append([]string(nil), r.UserIDs...),
			DisabledCommands: append([]string(nil), r.DisabledCommands...),
			RateLimit:        rl,
		}
	}
	return &config.UsersConfig{
		DefaultRole: u.DefaultRole,
		Roles:       roles,
	}
}

// publishHubTeamRuntime hands the channel host (DSH plugin, standalone channel page) the team scope of the
// team's lead role: the same team dir and memory index its role processes get in CC_TEAM_RUNTIME. With no lead
// it takes the first role in a team. Must run before the bridge starts a channel host.
func publishHubTeamRuntime(cfg *config.Config) {
	var first *config.ProjectConfig
	var firstDir string
	for i := range cfg.Projects {
		proj := &cfg.Projects[i]
		dir, _, inject := projectTeamStatus(cfg.DataDir, *proj) // inject: the configured lead (Engine.isTeamLead)
		if dir == "" {
			continue
		}
		if inject {
			core.SetHubTeamRuntime(proj.Name, dir, proj.MemoryIndex)
			return
		}
		if first == nil {
			first, firstDir = proj, dir
		}
	}
	if first != nil {
		core.SetHubTeamRuntime(first.Name, firstDir, first.MemoryIndex)
	}
}

// projectTeamStatus is the team status setup (SetTeam) of proj: what config.toml says, or, when it
// sets no team_status_dir, the defaults of a team made by the setup wizard
// (core.WizardTeamDefaults), so that team's lead gets the team board and workspaces on install and
// on upgrade without editing config.toml (#587). A single role is its own lead.
func projectTeamStatus(dataDir string, proj config.ProjectConfig) (dir, name string, inject bool) {
	if proj.TeamStatusDir != "" {
		return proj.TeamStatusDir, proj.TeamName, proj.TeamStatusInject
	}
	dir, wizardName, lead, ok := core.WizardTeamDefaults(dataDir, proj.Name)
	if !ok {
		// a role added by hand that names a wizard team's lead in team_lead_bot is in that team (#2487)
		for _, pc := range proj.Platforms {
			lb, _ := pc.Options["team_lead_bot"].(string)
			if d, in := core.WizardTeamOfLead(dataDir, pc.Type, strings.TrimSpace(lb)); in && !pc.Disabled {
				return d, proj.TeamName, proj.TeamStatusInject
			}
		}
		return "", proj.TeamName, proj.TeamStatusInject
	}
	name = proj.TeamName
	if name == "" {
		name = wizardName
	}
	return dir, name, lead || proj.TeamStatusInject
}

// teamMemberCount is how many configured projects share proj's team status dir (0 = no team dir).
func teamMemberCount(dataDir string, projs []config.ProjectConfig, proj config.ProjectConfig) int {
	dir, _, _ := projectTeamStatus(dataDir, proj)
	if dir == "" {
		return 0
	}
	n := 0
	for _, p := range projs {
		if d, _, _ := projectTeamStatus(dataDir, p); d == dir {
			n++
		}
	}
	return n
}

// configuredLeadCandidates is the config.toml lead flags for core.SeedConfiguredLead.
// team_status_inject marks the primary role; a wizard team's fallback role is injected by
// projectTeamStatus's wizard defaults, so both layouts produce exactly one candidate.
func configuredLeadCandidates(dataDir string, projs []config.ProjectConfig) []core.LeadCandidate {
	out := make([]core.LeadCandidate, 0, len(projs))
	for _, proj := range projs {
		_, name, inject := projectTeamStatus(dataDir, proj)
		out = append(out, core.LeadCandidate{Project: proj.Name, Name: name, Lead: inject})
	}
	return out
}

// applyGlobalRuntimeSettings applies process-global hot-reloadable settings once at startup
// and once per config reload (not per project).
func applyGlobalRuntimeSettings(cfg *config.Config) {
	core.SetAuxDigestEndpoint(cfg.AuxModels.Resolve("digest"))
	blp := cfg.Relay.BotLoopProtection
	blpEnabled := blp.Enabled == nil || *blp.Enabled
	core.ConfigureBotLoopProtection(blpEnabled, blp.MaxRounds, time.Duration(blp.WindowSecs)*time.Second)
	if err := team.LoadExitRulesFile(cfg.Team.ExitRulesFile); err != nil {
		slog.Warn("config: failed to load [team] exit_rules_file; keeping previous rules", "path", cfg.Team.ExitRulesFile, "error", err)
	}
	if err := core.SetSealDigestPromptFile(cfg.SessionSeal.PromptFile); err != nil {
		slog.Warn("config: failed to load [session_seal] prompt_file; keeping previous prompt", "path", cfg.SessionSeal.PromptFile, "error", err)
	}
}

// applyProjectSettings applies every setting that may change while the bridge runs. buildProject
// calls it once at startup and reloadConfigEntries calls it on every reload, so a setting cannot be
// wired in one path and forgotten in the other. Each value is set unconditionally (an option
// removed from the config goes back to its default). Settings that need a restart (work dir,
// platforms, hooks, shell, speech, TTS, stream preview, references) stay in buildProject; the
// save/callback funcs are wired there too because they never change.
func applyProjectSettings(engine *core.Engine, cfg *config.Config, proj config.ProjectConfig) {
	// Display (includes legacy quiet → display mapping), indicators and injected notes.
	mode, tm, tool, tmlen, toollen, showCtx, showFooter, hideAgentFooter := config.EffectiveDisplay(cfg, &proj)
	historyMaxLen := config.EffectiveHistoryMaxLen(cfg, &proj)
	engine.SetDisplayConfig(core.DisplayCfg{
		Mode:             mode,
		CardMode:         config.EffectiveCardMode(cfg, &proj),
		ThinkingMessages: tm,
		ThinkingMaxLen:   tmlen,
		ToolMaxLen:       toollen,
		ToolMessages:     tool,
		HistoryMaxLen:    &historyMaxLen,
		HideAgentFooter:  hideAgentFooter,
	})
	engine.SetShowContextIndicator(showCtx)
	engine.SetShowWorkdirIndicator(proj.ShowWorkdirIndicator == nil || *proj.ShowWorkdirIndicator)
	engine.SetShowQuotaIndicator(proj.ShowQuotaIndicator == nil || *proj.ShowQuotaIndicator)
	engine.SetShowQuotaStatus(proj.ShowQuotaStatus == nil || *proj.ShowQuotaStatus)
	engine.SetSubagentPolicyEnabled(proj.InjectSubagentPolicy != nil && *proj.InjectSubagentPolicy)
	engine.SetAgentIdentityEnabled(proj.AgentIdentityEnabled())
	engine.SetQueuedNoticeEnabled(proj.QueuedNotice == nil || *proj.QueuedNotice)
	engine.SetTeamModeRulesEnabled(proj.InjectTeamRules == nil || *proj.InjectTeamRules)
	engine.SetReplyFooterEnabled(showFooter)
	engine.SetAttachmentSendEnabled(cfg.AttachmentSend != "off")
	engine.SetFilterExternalSessions(proj.FilterExternalSessions != nil && *proj.FilterExternalSessions)
	engine.SetInjectSender(proj.InjectSenderEnabled())
	if cfg.InstantReply.Enabled != nil && *cfg.InstantReply.Enabled {
		engine.SetInstantReply(core.InstantReplyCfg{Enabled: true, Content: cfg.InstantReply.Content})
	} else {
		engine.SetInstantReply(core.InstantReplyCfg{})
	}

	// Commands, aliases and who may use what.
	engine.ClearCommands("config")
	for _, c := range cfg.Commands {
		engine.AddCommand(c.Name, c.Description, c.Prompt, c.Exec, c.WorkDir, "config")
	}
	engine.ClearAliases()
	for _, a := range cfg.Aliases {
		engine.AddAlias(a.Name, a.Command)
	}
	engine.SetBannedWords(cfg.BannedWords)
	engine.SetDisabledCommands(proj.DisabledCommands)
	engine.SetAdminFrom(proj.AdminFrom)
	if proj.Users != nil {
		engine.SetUserRoles(buildUserRoleManager(proj.Users))
	} else {
		engine.SetUserRoles(nil)
	}

	// Limits: incoming and outgoing rate, turn timeouts, queue depth.
	{
		maxMsg, windowSecs := 20, 60
		if cfg.RateLimit.MaxMessages != nil {
			maxMsg = *cfg.RateLimit.MaxMessages
		}
		if cfg.RateLimit.WindowSecs != nil {
			windowSecs = *cfg.RateLimit.WindowSecs
		}
		engine.SetRateLimitCfg(core.RateLimitCfg{MaxMessages: max(maxMsg, 0), Window: time.Duration(windowSecs) * time.Second})
	}
	{
		var defaults core.OutgoingRateLimitCfg
		if cfg.OutgoingRateLimit.MaxPerSecond != nil {
			defaults.MaxPerSecond = *cfg.OutgoingRateLimit.MaxPerSecond
		}
		if cfg.OutgoingRateLimit.Burst != nil {
			defaults.Burst = *cfg.OutgoingRateLimit.Burst
		}
		overrides := make(map[string]core.OutgoingRateLimitCfg)
		for name, pc := range cfg.OutgoingRateLimit.Platforms {
			var o core.OutgoingRateLimitCfg
			if pc.MaxPerSecond != nil {
				o.MaxPerSecond = *pc.MaxPerSecond
			}
			if pc.Burst != nil {
				o.Burst = *pc.Burst
			}
			overrides[name] = o
		}
		engine.SetOutgoingRateLimitCfg(defaults, overrides)
	}
	eventIdle := core.DefaultEventIdleTimeout
	if cfg.IdleTimeoutMins != nil {
		eventIdle = time.Duration(max(*cfg.IdleTimeoutMins, 0)) * time.Minute
	}
	engine.SetEventIdleTimeout(eventIdle)
	// Absolute per-turn wall-clock cap; 0 = disabled.
	var maxTurn time.Duration
	if cfg.MaxTurnTimeMins != nil && *cfg.MaxTurnTimeMins > 0 {
		maxTurn = time.Duration(*cfg.MaxTurnTimeMins) * time.Minute
	}
	engine.SetMaxTurnTime(maxTurn)
	engine.SetMaxQueuedMessages(derefInt(cfg.Queue.MaxDepth))              // <= 0 = the default depth
	core.SetTeamReviewTiers(cfg.TeamReview.Simple, cfg.TeamReview.Complex) // bridge-wide; each load re-applies
	core.SetTeamReviewDisabled(cfg.TeamReview.Disabled)
	core.SetTeamWatchCheckAfter(time.Duration(derefInt(cfg.TeamWatchCheckMins)) * time.Minute)                                                                   // bridge-wide; <= 0 = the default
	core.SetTeamWatchCheckBounds(time.Duration(derefInt(cfg.TeamWatchCheckMinMins))*time.Minute, time.Duration(derefInt(cfg.TeamWatchCheckMaxMins))*time.Minute) // bounds of a workspace's own estimate; <= 0 = 3 / 30
	// #1860: off unless [proactive] enabled = true. #1866: min_gap (default on) keeps the 11-20
	// two-hour rhythm while nobody answers, in one place instead of each role's script.
	engine.SetProactiveOutbox(cfg.Proactive.Enabled != nil && *cfg.Proactive.Enabled,
		cfg.Proactive.MinGap == nil || *cfg.Proactive.MinGap)
	engine.SetProactiveProgress(cfg.Proactive.Progress != nil && *cfg.Proactive.Progress) // #2524
	core.SetTeamReviewModels(cfg.TeamReview.SimpleModel, cfg.TeamReview.ComplexModel)
	core.SetModelAliases(cfg.ModelAliases) // bridge-wide [model_aliases]; each load re-applies
	core.SetAcceptModels(cfg.TeamReview.AcceptModels)

	// Session lifetime and context.
	if proj.AutoCompress.Enabled != nil && *proj.AutoCompress.Enabled {
		minGap := 30 * time.Minute
		if proj.AutoCompress.MinGapMins != nil {
			minGap = time.Duration(*proj.AutoCompress.MinGapMins) * time.Minute
		}
		maxTokens := derefInt(proj.AutoCompress.MaxTokens)
		if maxTokens <= 0 {
			maxTokens = 12000
		}
		engine.SetAutoCompressConfig(true, maxTokens, minGap)
	} else {
		engine.SetAutoCompressConfig(false, 0, 0)
	}
	wireColdCacheFresh(engine, proj)
	wireImageFresh(engine, proj)
	resetIdle, defaulted := resolveResetOnIdle(proj.ResetOnIdleMins)
	engine.SetResetOnIdle(resetIdle)
	if defaulted {
		slog.Info("project: reset_on_idle_mins not set, applying default — set reset_on_idle_mins = 0 to opt out, see docs/usage.md",
			"project", proj.Name, "default_minutes", defaultResetOnIdleMins)
	}
	// Set explicitly even when the option is absent: a reload may remove it after timers were
	// scheduled, and those stale idle-close timers must not fire later.
	var agentIdle time.Duration
	if proj.AgentSessionIdleTimeoutMins != nil && *proj.AgentSessionIdleTimeoutMins > 0 {
		agentIdle = time.Duration(*proj.AgentSessionIdleTimeoutMins) * time.Minute
	}
	engine.SetAgentSessionIdleTimeout(agentIdle)

	// Models, gate and routing.
	engine.SetSessionModels(proj.SessionModels)
	engine.SetSessionInstructions(proj.SessionInstructions)
	engine.SetWorkspaceRouting(proj.ResolveWorkspaceRouting(cfg.WorkspaceRouting))
	engine.SetGate(proj.GateURL, proj.GateTimeoutMs, proj.GateFallback)
	engine.SetGateLocal(proj.GateLocalEnabled())
	engine.SetGateBurstWindow(proj.GateBurstWindowMs)
	engine.SetGateSenderSilence(proj.GateSenderSilenceEnabled(), proj.GateSenderSilenceMs, proj.GateSenderSilenceMax)
	core.SetSecretary(engine, proj.Secretary)
	engine.SetModelTiers(proj.ChatModel, proj.TaskModel, proj.ChatEffort, proj.TaskEffort, proj.ModelTierStickyMins)
	core.SetDispatchTiers(engine, proj.ChatModel, proj.WorkModel, proj.TaskModel, proj.HardModel)
	engine.SetFallbackModels(proj.FallbackModels)

	// Team.
	engine.SetTeam(projectTeamStatus(cfg.DataDir, proj))
	core.SetTeamMembers(engine, teamMemberCount(cfg.DataDir, cfg.Projects, proj))
	engine.SetChannelBoard(proj.ChannelBoard)
	engine.SetMemoryIndex(proj.MemoryIndex)
	engine.SetTeamExperience(proj.TeamExperienceDir, proj.PersonalAgents)
	engine.SetLifePage(proj.LifePage)
	engine.SetTaskForum(proj.TaskForumEnabled())
	engine.SetMentionAssigner(proj.MentionAssignerEnabled())
	engine.SetKeepRunning(proj.KeepRunningEnabled())
	engine.SetMentionHumanGate(proj.MentionHumanGateEnabled())
	engine.SetTeamBoard(proj.TeamBoardEnabled())
	engine.SetTaskReviewAfter(time.Duration(proj.TeamReviewAfterSeconds) * time.Second)
	engine.SetTeamWorkspaces(proj.TeamWorkspacesEnabled())
	engine.SetMemberWorkspaces(proj.MemberWorkspacesEnabled())
	engine.SetMemberWorkspacesSaver(saveMemberWorkspaces)
	engine.SetChannelIsolationEnabled(cfg.ChannelIsolation.Enabled)
	engine.SetDispatchMode(proj.DispatchMode)
}

func reloadConfigEntries(configPath, projName string, engine *core.Engine, started []core.PlatformReloadEntry) (*core.ConfigReloadResult, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("reload config: %w", err)
	}

	result := &core.ConfigReloadResult{}

	// Re-apply process-global hot-reloadable settings.
	applyGlobalRuntimeSettings(cfg)
	core.SetLocalGatePort(cfg.Gate.Port)
	if err := syncConfiguredGateTeam(cfg); err != nil {
		return nil, fmt.Errorf("reload gate team: %w", err)
	}
	if globalAPIServer != nil {
		globalAPIServer.SetMaxAttachmentSize(resolveMaxAttachmentSize(cfg))
	}

	// Find the matching project
	var proj *config.ProjectConfig
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projName {
			proj = &cfg.Projects[i]
			break
		}
	}
	if proj == nil {
		return nil, fmt.Errorf("project %q not found in config", projName)
	}

	applyProjectSettings(engine, cfg, *proj)
	result.DisplayUpdated = true
	result.CommandsUpdated = len(cfg.Commands)

	// Reload providers
	if ps, ok := engine.GetAgent().(core.ProviderSwitcher); ok {
		providers := make([]core.ProviderConfig, len(proj.Agent.Providers))
		for i, p := range proj.Agent.Providers {
			providers[i] = configProviderToCore(p)
		}
		ps.SetProviders(providers)
		result.ProvidersUpdated = len(providers)

		if active, _ := proj.Agent.Options["provider"].(string); active != "" {
			ps.SetActiveProvider(active)
		}
	}

	slog.Info("config reloaded", "project", projName)
	// platform options the setup wizard rewrites on running roles (allow_bots, team_lead_bot, …)
	result.RestartKeys = core.ReloadPlatformEntries(engine, toPlatformReloadEntries(proj.Platforms), started)
	return result, nil
}

func buildRoleInputs(uc *config.UsersConfig) (string, []core.RoleInput) {
	var roles []core.RoleInput
	for name, rc := range uc.Roles {
		var rlCfg *core.RateLimitCfg
		if rc.RateLimit != nil {
			rlCfg = core.DefaultRoleRateLimit(rc.RateLimit.MaxMessages, rc.RateLimit.WindowSecs)
		}
		roles = append(roles, core.RoleInput{
			Name:             name,
			UserIDs:          rc.UserIDs,
			DisabledCommands: rc.DisabledCommands,
			RateLimit:        rlCfg,
		})
	}
	return core.NormalizeDefaultRole(uc.DefaultRole), roles
}

func buildUserRoleManager(uc *config.UsersConfig) *core.UserRoleManager {
	defaultRole, roles := buildRoleInputs(uc)
	urm := core.NewUserRoleManager()
	urm.Configure(defaultRole, roles)
	return urm
}

func configProviderToCore(p config.ProviderConfig) core.ProviderConfig {
	c := core.ProviderConfig{
		Name: p.Name, APIKey: p.APIKey, BaseURL: p.BaseURL,
		Model: p.Model, Models: convertProviderModels(p.Models),
		Thinking: p.Thinking, Env: p.Env, APIFormat: p.APIFormat,
	}
	if p.Codex != nil {
		c.CodexWireAPI = p.Codex.WireAPI
		c.CodexHTTPHeaders = p.Codex.HTTPHeaders
	}
	return c
}

func convertProviderModels(ms []config.ProviderModelConfig) []core.ModelOption {
	if len(ms) == 0 {
		return nil
	}
	opts := make([]core.ModelOption, len(ms))
	for i, m := range ms {
		opts[i] = core.ModelOption{Name: m.Model, Alias: m.Alias}
	}
	return opts
}

func buildAgentOptions(dataDir string, proj config.ProjectConfig) map[string]any {
	opts := make(map[string]any, len(proj.Agent.Options)+2)
	for k, v := range proj.Agent.Options {
		opts[k] = v
	}
	opts["cc_data_dir"] = dataDir
	opts["cc_project"] = proj.Name
	return opts
}

func wireAgentProviders(agent core.Agent, agentCfg config.AgentConfig) providerWiringResult {
	result := providerWiringResult{canStartInitialRefresh: true}
	active, _ := agentCfg.Options["provider"].(string)
	result.explicitProviderRequested = active != ""

	ps, ok := agent.(core.ProviderSwitcher)
	if !ok || len(agentCfg.Providers) == 0 {
		return result
	}

	providers := make([]core.ProviderConfig, len(agentCfg.Providers))
	for i, p := range agentCfg.Providers {
		providers[i] = configProviderToCore(p)
	}
	ps.SetProviders(providers)
	if result.explicitProviderRequested {
		result.activeProviderApplied = ps.SetActiveProvider(active)
		result.canStartInitialRefresh = result.activeProviderApplied
	}
	return result
}

func startInitialRefreshIfReady(agent core.Agent, result providerWiringResult) {
	if !result.canStartInitialRefresh {
		return
	}
	if starter, ok := agent.(initialModelRefreshStarter); ok {
		starter.StartInitialModelRefresh()
	}
}

func configProviderToGlobal(p config.ProviderConfig) core.GlobalProviderInfo {
	info := core.GlobalProviderInfo{
		Name:        p.Name,
		APIKey:      p.APIKey,
		BaseURL:     p.BaseURL,
		Model:       p.Model,
		Thinking:    p.Thinking,
		Env:         p.Env,
		AgentTypes:  p.AgentTypes,
		Endpoints:   p.Endpoints,
		AgentModels: p.AgentModels,
	}
	for _, m := range p.Models {
		info.Models = append(info.Models, struct {
			Model string `json:"model"`
			Alias string `json:"alias,omitempty"`
		}{Model: m.Model, Alias: m.Alias})
	}
	if len(p.AgentModelLists) > 0 {
		info.AgentModelLists = make(map[string][]core.GlobalModelEntry, len(p.AgentModelLists))
		for at, ml := range p.AgentModelLists {
			entries := make([]core.GlobalModelEntry, len(ml))
			for i, m := range ml {
				entries[i] = core.GlobalModelEntry{Model: m.Model, Alias: m.Alias}
			}
			info.AgentModelLists[at] = entries
		}
	}
	if p.Codex != nil {
		info.Codex = &core.GlobalCodexConfig{
			WireAPI:     p.Codex.WireAPI,
			HTTPHeaders: p.Codex.HTTPHeaders,
		}
	}
	return info
}

func globalProviderToConfig(info core.GlobalProviderInfo) config.ProviderConfig {
	p := config.ProviderConfig{
		Name:        info.Name,
		APIKey:      info.APIKey,
		BaseURL:     info.BaseURL,
		Model:       info.Model,
		Thinking:    info.Thinking,
		Env:         info.Env,
		AgentTypes:  info.AgentTypes,
		Endpoints:   info.Endpoints,
		AgentModels: info.AgentModels,
	}
	for _, m := range info.Models {
		p.Models = append(p.Models, config.ProviderModelConfig{Model: m.Model, Alias: m.Alias})
	}
	if len(info.AgentModelLists) > 0 {
		p.AgentModelLists = make(map[string][]config.ProviderModelConfig, len(info.AgentModelLists))
		for at, ml := range info.AgentModelLists {
			entries := make([]config.ProviderModelConfig, len(ml))
			for i, m := range ml {
				entries[i] = config.ProviderModelConfig{Model: m.Model, Alias: m.Alias}
			}
			p.AgentModelLists[at] = entries
		}
	}
	if info.Codex != nil {
		p.Codex = &config.CodexProviderConfig{
			WireAPI:     info.Codex.WireAPI,
			HTTPHeaders: info.Codex.HTTPHeaders,
		}
	}
	return p
}

func convertCoreModels(ms []core.ModelOption) []config.ProviderModelConfig {
	if len(ms) == 0 {
		return nil
	}
	out := make([]config.ProviderModelConfig, len(ms))
	for i, m := range ms {
		out[i] = config.ProviderModelConfig{Model: m.Name, Alias: m.Alias}
	}
	return out
}

func buildHeartbeatConfig(hc config.HeartbeatConfig) core.HeartbeatConfig {
	cfg := core.HeartbeatConfig{
		IntervalMins: 30,
		OnlyWhenIdle: true,
		Silent:       true,
		TimeoutMins:  30,
		SessionKey:   hc.SessionKey,
		Prompt:       hc.Prompt,
	}
	if hc.Enabled != nil {
		cfg.Enabled = *hc.Enabled
	}
	if hc.IntervalMins != nil {
		cfg.IntervalMins = *hc.IntervalMins
	}
	if hc.OnlyWhenIdle != nil {
		cfg.OnlyWhenIdle = *hc.OnlyWhenIdle
	}
	if hc.Silent != nil {
		cfg.Silent = *hc.Silent
	}
	if hc.TimeoutMins != nil {
		cfg.TimeoutMins = *hc.TimeoutMins
	}
	return cfg
}

// buildImageGenerator wires the gallery even when new generation is disabled.
// Picture files default to <data_dir>/images and survive a configuration change.
//
// data_dir is handed over as the root out_dir must stay under: the route that serves a picture
// has no token, so the directory it can reach is what keeps it from serving any picture on this
// machine (review 1032, 06:33).
func buildImageGenerator(cfg *config.Config) *core.ImageGenerator {
	ic := cfg.ImageGen
	return core.NewImageGenerator(core.ImageGenConfig{
		Enabled:  ic.Enabled,
		Provider: ic.Provider,
		APIKey:   ic.OpenAI.APIKey,
		BaseURL:  ic.OpenAI.BaseURL,
		Model:    ic.OpenAI.Model,
		Size:     ic.OpenAI.Size,
		Quality:  ic.OpenAI.Quality,
		OutDir:   ic.OutDir,
		DataDir:  cfg.DataDir,
	})
}

func derefInt(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

// wireImageFresh applies [projects.image_fresh].
func wireImageFresh(engine *core.Engine, proj config.ProjectConfig) {
	c := proj.ImageFresh
	if c.Enabled == nil || !*c.Enabled {
		engine.SetImageFresh(false, 0)
		return
	}
	mb := core.DefaultImageFreshMB // source: see its comment in core/backfill.go
	if c.MaxMB != nil && *c.MaxMB > 0 {
		mb = *c.MaxMB
	}
	engine.SetImageFresh(true, int(mb*1e6))
}

// coldCacheFreshSettings resolves [projects.cold_cache_fresh].
// Codex resumes across idle periods by default. The size limit applies independently.
func coldCacheFreshSettings(proj config.ProjectConfig) (enabled bool, idleMins, minTokens, maxTokens int) {
	c := proj.ColdCacheFresh
	if c.Enabled != nil && !*c.Enabled {
		return false, 0, 0, 0
	}
	idleMins, minTokens, maxTokens = 60, 80000, 300000
	if c.Enabled == nil && !proj.ColdCacheIdleDefault() {
		idleMins = 0
	}
	if c.IdleMins != nil && *c.IdleMins > 0 {
		idleMins = *c.IdleMins
	}
	if c.MinTokens != nil && *c.MinTokens > 0 {
		minTokens = *c.MinTokens
	}
	if c.MaxContextTokens != nil && *c.MaxContextTokens > 0 {
		maxTokens = *c.MaxContextTokens
	}
	return true, idleMins, minTokens, maxTokens
}

// wireColdCacheFresh applies [projects.cold_cache_fresh].
func wireColdCacheFresh(engine *core.Engine, proj config.ProjectConfig) {
	enabled, idle, minTokens, maxTokens := coldCacheFreshSettings(proj)
	if !enabled {
		engine.SetColdCacheFresh(false, 0, 0, 0)
		return
	}
	if t := proj.AgentSessionIdleTimeoutMins; idle > 0 && t != nil && *t > idle {
		slog.Warn("cold_cache_fresh: idle_mins is below agent_session_idle_timeout_mins; a still-running process is reused without the check",
			"project", proj.Name, "idle_mins", idle, "agent_session_idle_timeout_mins", *t)
	}
	warnColdCacheFreshUnsupported(engine.GetAgent(), proj)
	engine.SetColdCacheFresh(true, time.Duration(idle)*time.Minute, minTokens, maxTokens)
}

// warnColdCacheFreshUnsupported logs a role whose agent cannot read its session
// logs: core.Engine.freshOnColdCache then resumes every idle session without a
// word. jingyu's move from codex to a DSH launcher under type = "acp" on
// 2026-10-21 lost the feature that way for 5 days
// (~/.claude/reviews/idle-fresh-plan-1026.md section 2).
func warnColdCacheFreshUnsupported(agent core.Agent, proj config.ProjectConfig) bool {
	if agent == nil {
		return false
	}
	if _, ok := agent.(core.SessionHandoffReader); ok {
		return false
	}
	slog.Warn("cold_cache_fresh: this agent cannot read its session logs, so idle sessions are always resumed, never started fresh",
		"project", proj.Name, "agent", proj.Agent.Type, "agent_name", agent.Name())
	return true
}

// pluginUsageLogSources holds sources of agents compiled in by build tag.
var pluginUsageLogSources []core.UsageLogSource

// usageLogSources lists the CLI session logs the usage page reads.
// configuredModels lists every model the config names for a role: its own, the per-chat
// ones, the workspace ones, the chat/task tier and the fallbacks.
func configuredModels(projects []config.ProjectConfig) []string {
	var out []string
	for _, p := range projects {
		m, _ := p.Agent.Options["model"].(string)
		out = append(out, m, p.WorkspaceModel, p.WorkspaceDSModel, p.ChatModel, p.TaskModel)
		out = append(out, p.FallbackModels...)
		for _, m := range p.SessionModels {
			out = append(out, m)
		}
	}
	return out
}

func usageLogSources(projects []config.ProjectConfig) []core.UsageLogSource {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	claudeDir := filepath.Join(home, ".claude")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		claudeDir = d
	}
	codexHome := codexhome.Dir() // #2396: where Codex itself keeps it (on Windows not under %USERPROFILE%)
	sources := []core.UsageLogSource{core.ClaudeCodeUsageSource{Dir: filepath.Join(claudeDir, "projects")}}
	for _, h := range codexUsageHomes(codexHome, projects) {
		sources = append(sources, core.CodexUsageSource{Home: h})
	}
	sources = append(sources, &core.DSHUsageSource{Homes: dshUsageHomes(home, projects)})
	return append(sources, pluginUsageLogSources...)
}

// codexUsageHomes: the default CODEX_HOME plus every other one a role runs
// Codex with (codex_home option or CODEX_HOME in its env), each listed once.
func codexUsageHomes(def string, projects []config.ProjectConfig) []string {
	homes := []string{def}
	seen := map[string]bool{filepath.Clean(def): true}
	for _, p := range projects {
		h := core.CodexHomeFromOptions(p.Agent.Options)
		if h == "" {
			continue
		}
		h = expandHome(h)
		if seen[filepath.Clean(h)] {
			continue
		}
		seen[filepath.Clean(h)] = true
		homes = append(homes, h)
	}
	return homes
}

// dshUsageHomes: $DSH_HOME (else ~/.dsh, DSH's default) plus every DSH_HOME a role sets in its agent env.
func dshUsageHomes(home string, projects []config.ProjectConfig) []string {
	def := os.Getenv("DSH_HOME")
	if def == "" {
		def = filepath.Join(home, ".dsh")
	}
	homes := []string{def}
	for _, p := range projects {
		if h := core.DSHHomeFromOptions(p.Agent.Options); h != "" {
			homes = append(homes, expandHome(h))
		}
	}
	return homes
}

// coreGitHubEvents maps [webhook.github] onto the core settings.
func coreGitHubEvents(c config.GitHubEventsConfig) core.GitHubEventsConfig {
	out := core.GitHubEventsConfig{
		Secret: c.Secret, BotLogin: c.BotLogin,
		BatchIntervalMins: c.BatchIntervalMins, BatchMax: c.BatchMax,
		ImmediatePerHour: c.ImmediatePerHour, ImmediateMergeSecs: c.ImmediateMergeSecs,
	}
	for _, r := range c.Repos {
		repo := core.GitHubRepoConfig{Repo: r.Repo, Project: r.Project, SessionKey: r.SessionKey}
		for _, rule := range r.Rules {
			repo.Rules = append(repo.Rules, core.GitHubRule{
				Event: rule.Event, Bot: rule.Bot, Branch: rule.Branch, Label: rule.Label,
				Mention: rule.Mention, Keyword: rule.Keyword, Tier: rule.Tier,
				Project: rule.Project, SessionKey: rule.SessionKey,
			})
		}
		out.Repos = append(out.Repos, repo)
	}
	return out
}

// teamHookCLI is the hook CLI of a team member's agent: its type, except Grok, which bothouse runs over ACP
// (type "acp", cmd .../grok) and whose hooks are written with --cli grok (#2482).
func teamHookCLI(agentType string, opts map[string]any) string {
	if cmd, _ := opts["cmd"].(string); agentType == "acp" && filepath.Base(cmd) == "grok" {
		return "grok"
	}
	return agentType
}
