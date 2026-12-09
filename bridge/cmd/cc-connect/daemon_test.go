package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestParseDaemonInstallArgs_ConfigSetsWorkDir(t *testing.T) {
	want := t.TempDir()
	cfg, force, err := parseDaemonInstallArgs([]string{"--config", filepath.Join(want, "config.toml")})
	if err != nil {
		t.Fatalf("parseDaemonInstallArgs returned error: %v", err)
	}
	if force {
		t.Fatalf("force = true, want false")
	}

	if cfg.WorkDir != want {
		t.Fatalf("cfg.WorkDir = %q, want %q", cfg.WorkDir, want)
	}
}

func TestParseDaemonInstallArgs_ConfigEqualsFormSetsWorkDir(t *testing.T) {
	want := t.TempDir()
	cfg, _, err := parseDaemonInstallArgs([]string{"--config=" + filepath.Join(want, "config.toml")})
	if err != nil {
		t.Fatalf("parseDaemonInstallArgs returned error: %v", err)
	}

	if cfg.WorkDir != want {
		t.Fatalf("cfg.WorkDir = %q, want %q", cfg.WorkDir, want)
	}
}

func TestParseDaemonInstallArgs_NoCaptureSecretsFlag(t *testing.T) {
	os.Unsetenv("CC_DAEMON_NO_CAPTURE_SECRETS")

	cfg, _, err := parseDaemonInstallArgs([]string{"--no-capture-secrets"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !cfg.NoCaptureSecrets {
		t.Fatal("flag should set NoCaptureSecrets=true")
	}

	cfg2, _, err := parseDaemonInstallArgs(nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg2.NoCaptureSecrets {
		t.Fatal("default must be false when flag and env are unset")
	}
}

func TestParseDaemonInstallArgs_NoCaptureSecretsEnv(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE", "yes", "on"} {
		t.Run("truthy="+v, func(t *testing.T) {
			t.Setenv("CC_DAEMON_NO_CAPTURE_SECRETS", v)
			cfg, _, err := parseDaemonInstallArgs(nil)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !cfg.NoCaptureSecrets {
				t.Fatalf("env=%q should opt out", v)
			}
		})
	}
	for _, v := range []string{"0", "false", "", "no", "off"} {
		t.Run("falsy="+v, func(t *testing.T) {
			t.Setenv("CC_DAEMON_NO_CAPTURE_SECRETS", v)
			cfg, _, err := parseDaemonInstallArgs(nil)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if cfg.NoCaptureSecrets {
				t.Fatalf("env=%q should NOT opt out", v)
			}
		})
	}
}

func TestParseDaemonInstallArgs_NoCaptureSecretsFlagAndEnvCombine(t *testing.T) {
	// OR semantics: env=truthy + flag=present → still true.
	t.Setenv("CC_DAEMON_NO_CAPTURE_SECRETS", "1")
	cfg, _, err := parseDaemonInstallArgs([]string{"--no-capture-secrets", "--force"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !cfg.NoCaptureSecrets {
		t.Fatal("flag+env both should leave NoCaptureSecrets=true")
	}
	// env=truthy without flag → still true.
	cfg2, _, err := parseDaemonInstallArgs([]string{"--force"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !cfg2.NoCaptureSecrets {
		t.Fatal("env=1 alone should opt out")
	}
}

func TestParseDaemonInstallArgs_WorkDirOverridesConfig(t *testing.T) {
	want := t.TempDir()
	cfg, force, err := parseDaemonInstallArgs([]string{
		"--config", filepath.Join(t.TempDir(), "config.toml"),
		"--work-dir", want,
		"--force",
	})
	if err != nil {
		t.Fatalf("parseDaemonInstallArgs returned error: %v", err)
	}
	if !force {
		t.Fatalf("force = false, want true")
	}

	if cfg.WorkDir != want {
		t.Fatalf("cfg.WorkDir = %q, want %q", cfg.WorkDir, want)
	}
}

// `cc-connect daemon install` with no flags, run from any folder, uses ~/.cc-connect (the config
// the wizard and setup apply write), not the current directory.
func TestDefaultDaemonWorkDirIsUserConfigDir(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	t.Chdir(t.TempDir()) // no config.toml here
	if got, want := defaultDaemonWorkDir(), filepath.Join(home, ".bothouse"); got != want {
		t.Fatalf("work dir = %q, want %q", got, want)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("config.toml", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got, _ := filepath.EvalSymlinks(defaultDaemonWorkDir())
	want, _ := filepath.EvalSymlinks(dir)
	if got != want {
		t.Fatalf("with ./config.toml: work dir = %q, want %q", got, want)
	}
}

func TestParseDaemonInstallArgs_AbsolutePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(cwd, "sub")
	dataDir := t.TempDir()
	t.Setenv("BOTHOUSE_DATA_DIR", dataDir)
	logFile := filepath.Join(cwd, "bothouse.log")
	for _, tt := range []struct {
		name    string
		args    []string
		workDir string
		logFile string
	}{
		{"relative config", []string{"--config", "config.toml"}, cwd, ""},
		{"relative current dir", []string{"--work-dir", "."}, cwd, ""},
		{"relative subdir", []string{"--work-dir=sub"}, workDir, ""},
		{"relative log file stays relative to the work dir", []string{"--work-dir", workDir, "--log-file", "bothouse.log"}, workDir, "bothouse.log"},
		{"relative log file with default work dir", []string{"--log-file=bothouse.log"}, dataDir, "bothouse.log"},
		{"absolute paths", []string{"--work-dir", workDir, "--log-file", logFile}, workDir, logFile},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _, err := parseDaemonInstallArgs(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.WorkDir != tt.workDir || !filepath.IsAbs(cfg.WorkDir) {
				t.Errorf("WorkDir = %q, want %q", cfg.WorkDir, tt.workDir)
			}
			if cfg.LogFile != tt.logFile {
				t.Errorf("LogFile = %q, want %q", cfg.LogFile, tt.logFile)
			}
		})
	}
}

func TestDaemonUsage_WorkDirDefault(t *testing.T) {
	out := captureStdout(t, printDaemonUsage)
	if strings.Contains(out, "default: current dir") {
		t.Error("daemon help still says 'default: current dir'")
	}
	const want = "Directory containing config.toml (default: ./ if it has config.toml, else the data dir, usually ~/.bothouse)"
	if !strings.Contains(out, want) {
		t.Errorf("daemon help is missing %q", want)
	}
}
