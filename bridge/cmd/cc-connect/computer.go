package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

const computerUsage = `Usage: bothouse computer <command>

Computer use (bots operate apps on this Mac in the background). Off until installed.

Commands:
  install     Download cua-driver ` + core.ComputerDriverVersion + ` (pinned, SHA-256 checked) into the bridge's data folder.
              Needs the Bothouse desktop app on macOS. Restart the bridge afterwards.
  status      Show whether computer use is available, and why not.
  uninstall   Stop the driver and delete it with its data folder.

The system permissions (Accessibility, Screen Recording) belong to Bothouse: grant them to
Bothouse once in System Settings > Privacy & Security.
`

func runComputer(args []string) {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Print(computerUsage)
		return
	}
	cfg, err := config.LoadPermissive(resolveConfigPath(""))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}
	switch args[0] {
	case "install":
		if !core.IsDesktopApp() {
			fmt.Fprintln(os.Stderr, "bothouse computer: computer use needs the Bothouse desktop app on macOS (this bothouse was installed from the command line). Install the desktop app, then run `bothouse computer install` from it.")
			os.Exit(1)
		}
		if err := core.InstallComputerDriver(context.Background(), cfg.DataDir, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "bothouse computer install: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Restart the bridge so it starts the driver: bothouse daemon restart (or quit and reopen Bothouse).")
	case "status":
		fmt.Println(strings.Join(core.ComputerDriverStatus(cfg.DataDir), "\n"))
	case "uninstall":
		if err := core.UninstallComputerDriver(cfg.DataDir); err != nil {
			fmt.Fprintf(os.Stderr, "bothouse computer uninstall: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("Computer use driver removed: " + core.ComputerDriverRoot(cfg.DataDir))
	default:
		fmt.Fprint(os.Stderr, computerUsage)
		os.Exit(1)
	}
}
