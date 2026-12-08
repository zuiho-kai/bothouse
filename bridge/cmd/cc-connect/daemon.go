package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/daemon"
)

func runDaemon(args []string) {
	if len(args) == 0 {
		printDaemonUsage()
		os.Exit(1)
	}
	if isHelpArg(args[0]) {
		printDaemonUsage()
		return
	}
	// Every subcommand drives the service manager or reads its state: answer --help, and refuse
	// arguments it does not take, before touching launchd/systemd.
	sub, rest := args[0], args[1:]
	allowed := map[string][]string{
		"uninstall": nil, "start": nil, "stop": nil, "status": nil, "restart": {"--force"},
	}
	if want, ok := allowed[sub]; ok {
		for _, a := range rest {
			if isHelpArg(a) {
				printDaemonUsage()
				return
			}
			known := false
			for _, w := range want {
				known = known || a == w
			}
			if !known {
				fmt.Fprintf(os.Stderr, "daemon %s: unknown argument %q\n\n", sub, a)
				printDaemonUsage()
				os.Exit(2)
			}
		}
	}
	if sub == "autostart" {
		for _, a := range rest {
			if isHelpArg(a) {
				printDaemonUsage()
				return
			}
		}
		if len(rest) > 1 || (len(rest) == 1 && rest[0] != "on" && rest[0] != "off") {
			fmt.Fprintf(os.Stderr, "daemon autostart: want on, off, or nothing (show current)\n\n")
			printDaemonUsage()
			os.Exit(2)
		}
	}
	if sub == "install" || sub == "logs" {
		for _, a := range rest {
			if isHelpArg(a) {
				printDaemonUsage()
				return
			}
		}
	}

	switch sub {
	case "install":
		daemonInstall(rest)
	case "uninstall":
		daemonUninstall()
	case "start":
		daemonStart()
	case "stop":
		daemonStop()
	case "restart":
		daemonRestart(rest)
	case "status":
		daemonStatus()
	case "logs":
		daemonLogs(rest)
	case "autostart":
		daemonAutostart(rest)
	default:
		fmt.Fprintf(os.Stderr, "Unknown daemon command: %s\n\n", args[0])
		printDaemonUsage()
		os.Exit(1)
	}
}

// ── install ─────────────────────────────────────────────────

func daemonInstall(args []string) {
	cfg, force, err := parseDaemonInstallArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := daemon.Resolve(&cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	configPath := cfg.WorkDir + "/config.toml"
	if _, err := os.Stat(configPath); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: config.toml not found in %s\n", cfg.WorkDir)
		fmt.Fprintf(os.Stderr, "  Use --work-dir to specify the config directory or --config to point to the config file\n")
		os.Exit(1)
	}

	mgr, err := daemon.NewManager()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	st, _ := mgr.Status()
	if st != nil && st.Installed && !force {
		fmt.Fprintf(os.Stderr, "Service already installed. Use --force to reinstall.\n")
		os.Exit(1)
	}

	if err := mgr.Install(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Install failed: %v\n", err)
		// AI agents running this inside their own sandbox hit this most often; tell them the way out.
		start := "nohup bothouse > ~/.bothouse/run.log 2>&1 &"
		if runtime.GOOS == "windows" {
			start = `$env:CC_LOG_FILE="$HOME\.bothouse\run.log"; Start-Process bothouse -WindowStyle Hidden; Remove-Item Env:CC_LOG_FILE`
		}
		fmt.Fprintf(os.Stderr, "If you are an AI agent in a sandbox that cannot install system services: start it with\n  %s\nand ask the user to run 'bothouse daemon install' in their own terminal so it keeps running.\n", start)
		os.Exit(1)
	}

	if err := daemon.SaveMeta(&daemon.Meta{
		LogFile:     cfg.LogFile,
		LogMaxSize:  cfg.LogMaxSize,
		WorkDir:     cfg.WorkDir,
		BinaryPath:  cfg.BinaryPath,
		InstalledAt: daemon.NowISO(),
	}); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to save metadata: %v\n", err)
	}

	fmt.Println("bothouse daemon installed and started.")
	fmt.Println()
	fmt.Printf("  Platform:  %s\n", mgr.Platform())
	fmt.Printf("  Binary:    %s\n", cfg.BinaryPath)
	fmt.Printf("  WorkDir:   %s\n", cfg.WorkDir)
	fmt.Printf("  Log:       %s\n", cfg.LogFile)
	if on, err := mgr.Autostart(); err == nil && on {
		fmt.Println("  Autostart: on (kept from the existing install; switch it with 'bothouse daemon autostart off' or in the panel under Settings)")
	} else {
		fmt.Println("  Autostart: off by default; turn it on with 'bothouse daemon autostart on' or in the panel under Settings → Start at login")
		fmt.Println("             开机自启默认关，可运行 bothouse daemon autostart on 或在面板设置里打开")
	}
	fmt.Printf("  LogMax:    %d MB\n", cfg.LogMaxSize/1024/1024)
	fmt.Println()
	fmt.Println("Commands:")
	fmt.Println("  bothouse daemon status    - Check status")
	fmt.Println("  bothouse daemon logs -f   - Follow logs")
	fmt.Println("  bothouse daemon restart   - Restart")
	fmt.Println("  bothouse daemon stop      - Stop")
	fmt.Println("  bothouse daemon uninstall - Remove")
	fmt.Println("  bothouse daemon autostart on|off - Start at boot/login")

	// Check linger for user-mode systemd
	if strings.Contains(mgr.Platform(), "user") {
		enabled, user := daemon.CheckLinger()
		if !enabled {
			fmt.Println()
			fmt.Println("⚠️  Warning: Linger is not enabled for this user.")
			fmt.Println("   bothouse will stop when your last login session ends (e.g., SSH disconnect).")
			fmt.Println("   To keep it running persistently, run:")
			fmt.Printf("     sudo loginctl enable-linger %s\n", user)
		}
	}
}

// defaultDaemonWorkDir: without --config / --work-dir the service uses the config a plain
// `cc-connect` would use (resolveConfigPath: ./config.toml, else config.toml in the data dir).
// It used to take the current directory only, so the `cc-connect daemon install` that setup
// apply's next_steps and AGENTS.md give failed with "config.toml not found" unless run from
// ~/.cc-connect.
func defaultDaemonWorkDir() string {
	p := resolveConfigPath("")
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Dir(p)
}

func parseDaemonInstallArgs(args []string) (daemon.Config, bool, error) {
	var cfg daemon.Config
	var force bool

	// Env-based opt-out: CC_DAEMON_NO_CAPTURE_SECRETS=1 / true / yes / on
	// triggers --no-capture-secrets without the CLI flag, for CI / container
	// scenarios where the global env is the right configuration surface.
	if isTruthyEnv(os.Getenv("CC_DAEMON_NO_CAPTURE_SECRETS")) {
		cfg.NoCaptureSecrets = true
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--force":
			force = true
		case arg == "--no-capture-secrets":
			cfg.NoCaptureSecrets = true
		case arg == "--log-file":
			value, next, err := daemonInstallFlagValue(args, i, "--log-file")
			if err != nil {
				return daemon.Config{}, false, err
			}
			cfg.LogFile = value
			i = next
		case strings.HasPrefix(arg, "--log-file="):
			cfg.LogFile = strings.TrimPrefix(arg, "--log-file=")
		case arg == "--log-max-size":
			value, next, err := daemonInstallFlagValue(args, i, "--log-max-size")
			if err != nil {
				return daemon.Config{}, false, err
			}
			mb, err := strconv.Atoi(value)
			if err != nil {
				return daemon.Config{}, false, fmt.Errorf("invalid value for --log-max-size: %s", value)
			}
			cfg.LogMaxSize = int64(mb) * 1024 * 1024
			i = next
		case strings.HasPrefix(arg, "--log-max-size="):
			value := strings.TrimPrefix(arg, "--log-max-size=")
			mb, err := strconv.Atoi(value)
			if err != nil {
				return daemon.Config{}, false, fmt.Errorf("invalid value for --log-max-size: %s", value)
			}
			cfg.LogMaxSize = int64(mb) * 1024 * 1024
		case arg == "--work-dir":
			value, next, err := daemonInstallFlagValue(args, i, "--work-dir")
			if err != nil {
				return daemon.Config{}, false, err
			}
			cfg.WorkDir = value
			i = next
		case strings.HasPrefix(arg, "--work-dir="):
			cfg.WorkDir = strings.TrimPrefix(arg, "--work-dir=")
		case arg == "--config" || arg == "-config":
			value, next, err := daemonInstallFlagValue(args, i, arg)
			if err != nil {
				return daemon.Config{}, false, err
			}
			cfg.WorkDir = filepath.Dir(value)
			i = next
		case strings.HasPrefix(arg, "--config="):
			cfg.WorkDir = filepath.Dir(strings.TrimPrefix(arg, "--config="))
		case strings.HasPrefix(arg, "-config="):
			cfg.WorkDir = filepath.Dir(strings.TrimPrefix(arg, "-config="))
		default:
			return daemon.Config{}, false, fmt.Errorf("unknown flag: %s", arg)
		}
	}

	if cfg.WorkDir == "" {
		cfg.WorkDir = defaultDaemonWorkDir()
	}
	if !filepath.IsAbs(cfg.WorkDir) {
		abs, err := filepath.Abs(cfg.WorkDir)
		if err != nil {
			return daemon.Config{}, false, fmt.Errorf("resolve daemon work directory %q: %w", cfg.WorkDir, err)
		}
		cfg.WorkDir = abs
	}
	// A relative --log-file is left as given: the service starts in WorkDir (now absolute) and
	// resolves it there, as before, including drive-relative Windows paths and symlinked "..".

	return cfg, force, nil
}

func daemonInstallFlagValue(args []string, index int, flagName string) (string, int, error) {
	next := index + 1
	if next >= len(args) {
		return "", index, fmt.Errorf("missing value for %s", flagName)
	}
	return args[next], next, nil
}

// isTruthyEnv accepts the conventional opt-in values for boolean env vars.
// Anything else, including "0" / "false" / "" / unset, is treated as false.
func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// ── uninstall ───────────────────────────────────────────────

func daemonUninstall() {
	mgr, err := daemon.NewManager()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	st, _ := mgr.Status()
	if st != nil && !st.Installed {
		fmt.Println("Service is not installed.")
		return
	}

	if err := mgr.Uninstall(); err != nil {
		fmt.Fprintf(os.Stderr, "Uninstall failed: %v\n", err)
		os.Exit(1)
	}

	daemon.RemoveMeta()
	fmt.Println("bothouse daemon uninstalled.")
}

// ── start / stop / restart ──────────────────────────────────

func daemonStart() {
	mgr := mustManager()
	requireInstalled(mgr)
	if err := mgr.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Start failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("bothouse daemon started.")
}

func daemonStop() {
	mgr := mustManager()
	requireInstalled(mgr)
	if err := mgr.Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "Stop failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("bothouse daemon stopped.")
}

func daemonRestart(args []string) {
	force := false
	for _, a := range args {
		if a == "--force" {
			force = true
		}
	}

	mgr := mustManager()
	requireInstalled(mgr)

	if force {
		if meta, err := daemon.LoadMeta(); err == nil {
			configPath := meta.WorkDir + "/config.toml"
			KillExistingInstance(configPath)
		}
	}

	if err := mgr.Restart(); err != nil {
		fmt.Fprintf(os.Stderr, "Restart failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("bothouse daemon restarted.")
}

func requireInstalled(mgr daemon.Manager) {
	st, _ := mgr.Status()
	if st == nil || !st.Installed {
		fmt.Fprintln(os.Stderr, "Service is not installed. Run first:")
		fmt.Fprintln(os.Stderr, "  bothouse daemon install")
		os.Exit(1)
	}
}

// ── autostart ───────────────────────────────────────────────

// daemonAutostart shows or switches start-at-boot/login for the installed
// service: the same switch as the panel's Settings → Start at login, for
// machines with no browser (a Linux server over SSH).
func daemonAutostart(args []string) {
	mgr := mustManager()
	requireInstalled(mgr)
	if len(args) == 1 {
		if err := mgr.SetAutostart(args[0] == "on"); err != nil {
			fmt.Fprintf(os.Stderr, "Autostart failed: %v\n", err)
			os.Exit(1)
		}
	}
	on, err := mgr.Autostart()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	state := "off"
	if on {
		state = "on"
	}
	fmt.Printf("Autostart: %s (%s)\n", state, mgr.Platform())
	if on && strings.Contains(mgr.Platform(), "user") {
		if enabled, user := daemon.CheckLinger(); !enabled {
			fmt.Println()
			fmt.Println("⚠️  Linger is off: a user service only starts at boot after you log in.")
			fmt.Println("   To start it at boot without logging in, run:")
			fmt.Printf("     sudo loginctl enable-linger %s\n", user)
		}
	}
}

// ── status ──────────────────────────────────────────────────

func daemonStatus() {
	mgr := mustManager()
	st, err := mgr.Status()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("bothouse daemon status")
	fmt.Println()

	if !st.Installed {
		fmt.Println("  Status:    Not installed")
		fmt.Printf("  Platform:  %s\n", st.Platform)
		fmt.Println()
		fmt.Println("  Run: bothouse daemon install")
		return
	}

	statusStr := "Stopped"
	if st.Running {
		statusStr = "Running"
	}
	fmt.Printf("  Status:    %s\n", statusStr)
	fmt.Printf("  Platform:  %s\n", st.Platform)
	if st.PID > 0 {
		fmt.Printf("  PID:       %d\n", st.PID)
	}

	if meta, err := daemon.LoadMeta(); err == nil {
		fmt.Printf("  Log:       %s\n", meta.LogFile)
		fmt.Printf("  WorkDir:   %s\n", meta.WorkDir)
		if t, err := time.Parse(time.RFC3339, meta.InstalledAt); err == nil {
			fmt.Printf("  Installed: %s\n", t.Format("2006-01-02 15:04:05"))
		}
	}
}

// ── logs ────────────────────────────────────────────────────

func daemonLogs(args []string) {
	follow := false
	lines := 100
	logFile := ""

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f", "--follow":
			follow = true
		case "-n":
			i++
			if i < len(args) {
				if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
					lines = n
				}
			}
		case "--log-file":
			i++
			if i < len(args) {
				logFile = args[i]
			}
		}
	}

	if logFile == "" {
		if meta, err := daemon.LoadMeta(); err == nil {
			logFile = meta.LogFile
		} else {
			logFile = daemon.DefaultLogFile()
		}
	}

	if _, err := os.Stat(logFile); err != nil {
		fmt.Fprintf(os.Stderr, "Log file not found: %s\n", logFile)
		os.Exit(1)
	}

	if !follow {
		printLastLines(logFile, lines)
		return
	}

	printLastLines(logFile, lines)
	followFile(logFile)
}

func printLastLines(path string, n int) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading log: %v\n", err)
		return
	}

	allLines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	start := 0
	if len(allLines) > n {
		start = len(allLines) - n
	}
	for _, line := range allLines[start:] {
		fmt.Println(line)
	}
}

func followFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()

	_, _ = f.Seek(0, io.SeekEnd)
	reader := bufio.NewReader(f)

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			fmt.Print(line)
		}
		if err == io.EOF {
			time.Sleep(300 * time.Millisecond)
			reader.Reset(f)
			continue
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return
		}
	}
}

// ── helpers ─────────────────────────────────────────────────

func mustManager() daemon.Manager {
	mgr, err := daemon.NewManager()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return mgr
}

func printDaemonUsage() {
	fmt.Println(`Usage: bothouse daemon <command> [flags]

Commands:
  install     Install and start as system service
  uninstall   Remove system service
  start       Start the service
  stop        Stop the service
  restart     Restart the service
  status      Show service status
  logs        View log output
  autostart   Show, or switch with on|off, start at boot/login

Install flags:
  --config PATH         Path to config.toml (uses its parent as work dir)
  --log-file PATH       Log file path (default: ~/.bothouse/logs/bothouse.log)
  --log-max-size N      Max log file size in MB (default: 10)
  --work-dir DIR        Directory containing config.toml (default: ./ if it has config.toml, else the data dir, usually ~/.bothouse)
  --force               Overwrite existing installation
  --no-capture-secrets  Do not capture config.toml ${ENV} placeholders into
                        the service file. Also enabled by setting
                        CC_DAEMON_NO_CAPTURE_SECRETS=1 in the environment.

Restart flags:
  --force               Kill existing process before restarting

Logs flags:
  -f, --follow          Follow log output (like tail -f)
  -n N                  Number of lines to show (default: 100)
  --log-file PATH       Custom log file path

Supported platforms:
  Linux (root)     - systemd system service (/etc/systemd/system/)
  Linux (non-root) - systemd user service (~/.config/systemd/user/)
  macOS            - launchd LaunchAgent
  Windows          - Task Scheduler task (schtasks)`)
}
