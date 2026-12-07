package main

import (
	"os"
	"path/filepath"
	"testing"

	ccconnect "github.com/chenhg5/cc-connect"
)

func isolateSocketEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CC_DATA_DIR", "")
	t.Setenv(ccconnect.DataDirEnv, "")
	old := rootConfigPath
	rootConfigPath = ""
	t.Cleanup(func() { rootConfigPath = old })
	t.Chdir(t.TempDir())
	return home
}

func writeDataDirConfig(t *testing.T, dataDir string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	body := "data_dir = \"" + dataDir + "\"\n[[projects]]\nname = \"p\"\n[projects.agent]\ntype = \"claudecode\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveSocketPathUsesConfigDataDir(t *testing.T) {
	home := isolateSocketEnv(t)
	cfgData := filepath.Join(t.TempDir(), "custom")
	rootConfigPath = writeDataDirConfig(t, cfgData)
	if got, want := resolveSocketPath(""), filepath.Join(cfgData, "run", "api.sock"); got != want {
		t.Fatalf("config data_dir: got %q want %q", got, want)
	}
	if got := resolveSocketPath(""); got == filepath.Join(home, ".bothouse", "run", "api.sock") {
		t.Fatalf("fell back to home dir: %q", got)
	}
}

func TestResolveSocketPathPrecedence(t *testing.T) {
	isolateSocketEnv(t)
	cfgData := filepath.Join(t.TempDir(), "cfg")
	rootConfigPath = writeDataDirConfig(t, cfgData)

	envData := filepath.Join(t.TempDir(), "env")
	t.Setenv(ccconnect.DataDirEnv, envData)
	if got, want := resolveSocketPath(""), filepath.Join(envData, "run", "api.sock"); got != want {
		t.Fatalf("BOTHOUSE_DATA_DIR over config: got %q want %q", got, want)
	}

	ccData := filepath.Join(t.TempDir(), "cc")
	t.Setenv("CC_DATA_DIR", ccData)
	if got, want := resolveSocketPath(""), filepath.Join(ccData, "run", "api.sock"); got != want {
		t.Fatalf("CC_DATA_DIR over BOTHOUSE_DATA_DIR: got %q want %q", got, want)
	}

	flagData := filepath.Join(t.TempDir(), "flag")
	if got, want := resolveSocketPath(flagData), filepath.Join(flagData, "run", "api.sock"); got != want {
		t.Fatalf("--data-dir first: got %q want %q", got, want)
	}
}

func TestResolveSocketPathBothouseDataDirEnvOnly(t *testing.T) {
	isolateSocketEnv(t)
	envData := filepath.Join(t.TempDir(), "env")
	t.Setenv(ccconnect.DataDirEnv, envData)
	if got, want := resolveSocketPath(""), filepath.Join(envData, "run", "api.sock"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestResolveSocketPathDefaultHome(t *testing.T) {
	home := isolateSocketEnv(t)
	if got, want := resolveSocketPath(""), filepath.Join(home, ".bothouse", "run", "api.sock"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
