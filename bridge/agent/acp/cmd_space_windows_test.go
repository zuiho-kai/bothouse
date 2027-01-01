//go:build windows

package acp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression (#3706): launching a .cmd/.bat ACP command when either the script path or a --patch
// argument contains spaces must pass every argument intact to the batch file, not truncate at spaces.
func TestACPCmdShimWithSpacesInScriptAndPatchArgs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Agent Workspace")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(root, "args.txt")
	script := filepath.Join(root, "dsh shim.cmd")
	// %~1, %~2, ... expand positionally and unquoted by cmd, preserving embedded spaces.
	bat := "@echo off\r\n" +
		">\"" + outFile + "\" (\r\n" +
		"echo(%~1\r\n" +
		"echo(%~2\r\n" +
		"echo(%~3\r\n" +
		"echo(%~4\r\n" +
		")\r\n" +
		"exit /b 0\r\n"
	if err := os.WriteFile(script, []byte(bat), 0o755); err != nil {
		t.Fatal(err)
	}

	patchPath := filepath.Join(root, "no-auto-compact.patch.yml")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := newACPExecCommand(ctx, script, "--profile", "acp", "--patch", patchPath)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("starting .cmd with spaces failed: %v\n%s", err, out)
	}
	gotBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("batch script did not run to write args file: %v", err)
	}
	// cmd.exe writes console-codepage output; all fixture strings are ASCII so plain trim works.
	raw := strings.ReplaceAll(string(gotBytes), "\r", "")
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	want := []string{"--profile", "acp", "--patch", patchPath}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("batch script received wrong args:\n got = %q\n want = %q", lines, want)
	}
}

func TestNewACPExecCommandSkipsNonBatchOnWindows(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agent.exe")
	cmd := newACPExecCommand(context.Background(), exe, "--profile", "acp")
	if cmd.Path != exe || strings.EqualFold(filepath.Base(cmd.Path), "cmd.exe") {
		t.Fatalf("non-batch command must not be wrapped in cmd.exe: path=%q", cmd.Path)
	}
}
