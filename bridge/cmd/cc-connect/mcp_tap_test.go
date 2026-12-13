package main

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestParseMCPTapArgsUsesParentDesktopFlagOnly(t *testing.T) {
	// Even if desktop tray is enabled in this process, mcp-tap must require --desktop from parent.
	prev := core.DesktopTray()
	core.SetDesktopTray(true)
	t.Cleanup(func() { core.SetDesktopTray(prev) })

	cli, desktop, help, err := parseMCPTapArgs([]string{"--cli", "claudecode"})
	if err != nil || help || cli != "claudecode" || desktop {
		t.Fatalf("without --desktop: cli=%q desktop=%v help=%v err=%v", cli, desktop, help, err)
	}

	cli, desktop, help, err = parseMCPTapArgs([]string{"--cli=acp", "--desktop"})
	if err != nil || help || cli != "acp" || !desktop {
		t.Fatalf("with --desktop: cli=%q desktop=%v help=%v err=%v", cli, desktop, help, err)
	}

	cli, desktop, help, err = parseMCPTapArgs([]string{"--desktop", "--no-desktop"})
	if err != nil || help || desktop {
		t.Fatalf("with --no-desktop: cli=%q desktop=%v help=%v err=%v", cli, desktop, help, err)
	}
}
