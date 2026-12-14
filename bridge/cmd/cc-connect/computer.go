package main

import (
	"fmt"
	"os"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

const computerUsage = `Usage: bothouse computer <install|status> [--config <path>] [--data-dir <dir>]

Computer use (the bothouse_computer_* tools, desktop app only) is off until you install its driver.

  install   Download the pinned cua-driver release, check its SHA-256 and install it into
            <data_dir>/agent-tools. The desktop app starts it and lists the tools from its
            next start on.
  status    Show whether the driver is installed, its version and path.`

func runComputer(args []string) {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println(computerUsage)
		if len(args) == 0 {
			os.Exit(1)
		}
		return
	}
	sub := args[0]
	var cfgPath, dataDir string
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--config":
			if i+1 < len(args) {
				i++
				cfgPath = args[i]
			}
		case "--data-dir":
			if i+1 < len(args) {
				i++
				dataDir = args[i]
			}
		case "-h", "--help", "help":
			fmt.Println(computerUsage)
			return
		default:
			fmt.Fprintf(os.Stderr, "computer: unknown argument %q (see bothouse computer --help)\n", args[i])
			os.Exit(2)
		}
	}
	if sub != "install" && sub != "status" {
		fmt.Fprintf(os.Stderr, "computer: unknown subcommand %q\n\n%s\n", sub, computerUsage)
		os.Exit(2)
	}
	if dataDir == "" {
		if cfgPath == "" {
			cfgPath = rootConfigPath
		}
		cfg, err := config.Load(resolveConfigPath(cfgPath))
		if err != nil {
			fmt.Fprintf(os.Stderr, "computer: cannot read config: %v\n", err)
			os.Exit(1)
		}
		dataDir = cfg.DataDir
	}
	switch sub {
	case "status":
		if info, ok := core.CuaDriverInstalled(dataDir); ok {
			fmt.Printf("computer use: installed\nversion: %s\nsha256: %s\npath: %s\n", info.Version, info.SHA256, info.Path)
			return
		}
		fmt.Printf("computer use: not installed (off)\npinned version: %s\nrun `bothouse computer install` to turn it on\n", core.CuaDriverVersion)
	case "install":
		fmt.Printf("installing cua-driver %s into %s ...\n", core.CuaDriverVersion, dataDir)
		info, err := core.InstallCuaDriver(dataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "computer install failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("installed cua-driver %s\nsha256: %s\npath: %s\nrestart bothouse to turn computer use on\n", info.Version, info.SHA256, info.Path)
	}
}
