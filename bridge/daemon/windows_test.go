//go:build windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrictPowerShellStopsOnCmdletErrors(t *testing.T) {
	script := strictPowerShell("Write-Output 'ok'")
	if !strings.HasPrefix(script, "$ErrorActionPreference = 'Stop'\n") {
		t.Fatalf("strictPowerShell() missing stop prelude:\n%s", script)
	}
	if !strings.Contains(script, "Write-Output 'ok'") {
		t.Fatalf("strictPowerShell() missing original script:\n%s", script)
	}
}

func TestBuildWindowsTaskScript(t *testing.T) {
	cfg := Config{
		BinaryPath: `C:\Program Files\bothouse\bothouse.exe`,
		WorkDir:    `C:\Users\me\.bothouse`,
		LogFile:    `C:\Users\me\.bothouse\logs\bothouse.log`,
		LogMaxSize: 10 * 1024 * 1024,
		EnvPATH:    `C:\Program Files\nodejs;C:\Users\me\AppData\Local\Programs`,
		EnvExtra: map[string]string{
			"HTTPS_PROXY": "http://127.0.0.1:7890",
			"http_proxy":  "http://127.0.0.1:7890",
		},
	}

	script := buildWindowsTaskScript(cfg)
	for _, want := range []string{
		`$env:CC_LOG_FILE = 'C:\Users\me\.bothouse\logs\bothouse.log'`,
		`$env:CC_LOG_MAX_SIZE = '10485760'`,
		`$env:PATH = 'C:\Program Files\nodejs;C:\Users\me\AppData\Local\Programs'`,
		`$env:HTTPS_PROXY = 'http://127.0.0.1:7890'`,
		`$env:http_proxy = 'http://127.0.0.1:7890'`,
		`Set-Location -LiteralPath 'C:\Users\me\.bothouse'`,
		`while ($true) {`,
		`& 'C:\Program Files\bothouse\bothouse.exe'`,
		`if ($exitCode -eq 0) { exit 0 }`,
		`if ($exitCode -eq 75) { continue }`,
		`$env:CC_SUPERVISED = '1'`,
		`Start-Sleep -Seconds 10`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
}

func TestWindowsTaskActionRunsHidden(t *testing.T) {
	got := windowsTaskAction(`C:\Users\me\.bothouse\bothouse-daemon.ps1`)
	for _, want := range []string{
		`powershell.exe`,
		`-WindowStyle Hidden`,
		`-NoProfile`,
		`-NonInteractive`,
		`-ExecutionPolicy Bypass`,
		`-File "C:\Users\me\.bothouse\bothouse-daemon.ps1"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("windowsTaskAction() missing %q: %q", want, got)
		}
	}
}

func TestWindowsTaskCreateUsesLimitedInteractivePrincipal(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })

	var script string
	runPowerShell = func(s string) (string, error) {
		script = s
		return "", nil
	}

	if err := createWindowsTask(`C:\Users\me\.bothouse\bothouse-daemon.ps1`, false); err != nil {
		t.Fatalf("createWindowsTask() error = %v", err)
	}
	for _, want := range []string{
		`New-ScheduledTaskAction`,
		`Register-ScheduledTask`,
		`-LogonType Interactive`,
		`-RunLevel Limited`,
		`-WindowStyle Hidden`,
		`C:\Users\me\.bothouse\bothouse-daemon.ps1`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("create script missing %q:\n%s", want, script)
		}
	}
}

func TestWindowsTaskMatchesActionRequiresExactAction(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })

	var script string
	runPowerShell = func(s string) (string, error) {
		script = s
		return "true", nil
	}

	if !windowsTaskMatchesAction(`C:\Users\me\.bothouse\bothouse-daemon.ps1`) {
		t.Fatal("windowsTaskMatchesAction() = false, want true")
	}
	for _, want := range []string{
		`$expectedArgs = '-WindowStyle Hidden -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "C:\Users\me\.bothouse\bothouse-daemon.ps1"'`,
		`$action.Execute -ieq 'powershell.exe'`,
		`$action.Arguments -eq $expectedArgs`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("reuse check script missing %q:\n%s", want, script)
		}
	}
}

func TestPowerShellLiteralEscapesSingleQuotes(t *testing.T) {
	got := powerShellLiteral(`C:\Users\O'Brien\.bothouse`)
	want := `'C:\Users\O''Brien\.bothouse'`
	if got != want {
		t.Fatalf("powerShellLiteral() = %q, want %q", got, want)
	}
}

func TestPowerShellLiteralEscapesUnicodeSingleQuotes(t *testing.T) {
	got := powerShellLiteral(`C:\O’Brien‘x‚y‛z'w`)
	want := `'C:\O’’Brien‘‘x‚‚y‛‛z''w'`
	if got != want {
		t.Fatalf("powerShellLiteral() = %q, want %q", got, want)
	}
}

func TestPowerShellLiteralRoundTripsInUTF8Script(t *testing.T) {
	powershell, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skipf("find powershell.exe: %v", err)
	}
	value := `C:\Users\张三\O’Brien`
	script := "\ufeff[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)\n" +
		"$x = " + powerShellLiteral(value) + "\nWrite-Output $x\n"
	path := filepath.Join(t.TempDir(), "literal.ps1")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("write PowerShell script: %v", err)
	}
	out, err := exec.Command(powershell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path).CombinedOutput()
	if err != nil {
		t.Fatalf("run PowerShell script: %v\n%s", err, out)
	}
	if got := strings.TrimSuffix(string(out), "\r\n"); got != value {
		t.Fatalf("PowerShell output = %q, want %q", got, value)
	}
}

func TestBuildWindowsTaskScript_DropsInvalidEnvName(t *testing.T) {
	cfg := Config{
		BinaryPath: "x", WorkDir: "y", LogFile: "l", LogMaxSize: 1, EnvPATH: "p",
		EnvExtra: map[string]string{"FOO BAR": "v", "OK": "ok"},
	}
	script := buildWindowsTaskScript(cfg)
	if strings.Contains(script, "FOO BAR") {
		t.Errorf("invalid env name leaked: %s", script)
	}
	if !strings.Contains(script, "$env:OK = 'ok'") {
		t.Errorf("valid env missing: %s", script)
	}
}

func TestBuildWindowsTaskScript_DropsEmptyValue(t *testing.T) {
	cfg := Config{
		BinaryPath: "x", WorkDir: "y", LogFile: "l", LogMaxSize: 1, EnvPATH: "p",
		EnvExtra: map[string]string{"EMPTY": "", "OK": "ok"},
	}
	script := buildWindowsTaskScript(cfg)
	if strings.Contains(script, "$env:EMPTY") {
		t.Errorf("empty value should be skipped: %s", script)
	}
}

func TestWindowsTaskInstallWritesUTF8BOM(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "张三")
	t.Setenv("BOTHOUSE_DATA_DIR", dir)

	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(string) (string, error) { return "", nil }

	cfg := Config{
		BinaryPath: filepath.Join(dir, "bothouse.exe"),
		WorkDir:    dir,
		LogFile:    filepath.Join(dir, "bothouse.log"),
		EnvExtra:   map[string]string{"CUSTOM_LABEL": "中文"},
	}
	if err := (&schtasksManager{}).Install(cfg); err != nil {
		t.Fatalf("Install: %v", err)
	}
	data, err := os.ReadFile(windowsTaskScriptPath())
	if err != nil {
		t.Fatalf("read task script: %v", err)
	}
	body, ok := strings.CutPrefix(string(data), "\ufeff")
	if !ok {
		t.Fatalf("task script prefix = % x, want ef bb bf", data[:min(3, len(data))])
	}
	if want := buildWindowsTaskScript(cfg); body != want {
		t.Fatalf("task script body = %q, want %q", body, want)
	}
}

// TestSchtasksInstall_TightensExistingScriptFrom0644 covers the upgrade
// path: os.WriteFile would truncate-in-place and keep the old POSIX
// mode of a script left by an earlier cc-connect version. While
// Windows real access is governed by ACLs, the POSIX bits are still
// expected to reflect intent.
func TestSchtasksInstall_TightensExistingScriptFrom0644(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())

	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(script string) (string, error) { return "", nil }

	if err := os.MkdirAll(DefaultDataDir(), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	scriptPath := windowsTaskScriptPath()
	if err := os.WriteFile(scriptPath, []byte("$env:OLD = 'leftover'\r\n"), 0o644); err != nil {
		t.Fatalf("seed legacy script: %v", err)
	}
	if info, _ := os.Stat(scriptPath); info.Mode().Perm() != 0o644 {
		t.Fatalf("precondition: seeded file mode = %o, want 0644", info.Mode().Perm())
	}

	mgr := &schtasksManager{}
	cfg := Config{
		BinaryPath: "C:\\cc.exe",
		WorkDir:    t.TempDir(),
		LogFile:    "C:\\cc.log",
		LogMaxSize: 1024,
		EnvPATH:    "C:\\bin",
		EnvExtra:   map[string]string{"CUSTOM_TOKEN": "captured"},
	}
	if err := mgr.Install(cfg); err != nil {
		t.Fatalf("Install: %v", err)
	}
	info, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("script mode after reinstall = %o, want 0600", info.Mode().Perm())
	}
}

func TestSchtasksAutostartReportsQueryFailure(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(string) (string, error) { return "execution policy blocked", errors.New("exit status 1") }
	if on, err := (&schtasksManager{}).Autostart(); err == nil || on {
		t.Fatalf("Autostart() = %v, %v; want false and an error", on, err)
	}
}

func TestSchtasksAutostartMissingTaskIsOff(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(string) (string, error) { return "false", nil }
	if on, err := (&schtasksManager{}).Autostart(); err != nil || on {
		t.Fatalf("Autostart() = %v, %v; want false, nil", on, err)
	}
	if s := windowsAutostartQueryPS(); strings.Contains(s, "exit 1") {
		t.Fatalf("missing task should print false, not exit 1:\n%s", s)
	}
}

func TestSchtasksStatusMissingTaskIsNotInstalled(t *testing.T) {
	orig := runPowerShell
	t.Cleanup(func() { runPowerShell = orig })
	runPowerShell = func(script string) (string, error) {
		if strings.Contains(script, "{ exit 1 }") {
			return "", errors.New("exit status 1")
		}
		return "false", nil
	}
	st, err := (&schtasksManager{}).Status()
	if err != nil || st.Installed || st.Running {
		t.Fatalf("Status() = %+v, %v; want not installed, nil", st, err)
	}
}
