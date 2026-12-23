package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func TestSetupDirRefusal(t *testing.T) {
	if mode := os.Getenv("TEST_SETUP_DIR_ENTRY"); mode != "" {
		path := os.Getenv("TEST_SETUP_DIR_CONFIG")
		if mode == "web" {
			core.RegisterWebAssets(fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("test")}})
			rootConfigPath = path
			runWeb([]string{"--no-browser"})
		} else {
			startSetupWizard(path, func() {})
		}
		t.Fatal("setup entry accepted an owned directory")
	}
	dir := t.TempDir()
	lock, err := core.AcquireDataDirLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("data_dir = "+strconv.Quote(dir)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"root", "web"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSetupDirRefusal$")
			cmd.Env = append(os.Environ(), "TEST_SETUP_DIR_ENTRY="+mode, "TEST_SETUP_DIR_CONFIG="+path)
			output, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(output), "data directory is already in use") {
				t.Fatalf("%s refusal: %v\n%s", mode, err, output)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != ".instance.lock" {
				t.Fatalf("rejected setup wrote shared state: %v, %v", entries, err)
			}
			t.Logf("%s: %s", mode, output)
		})
	}
}

func TestSetupDirLock(t *testing.T) {
	for _, proceed := range []bool{false, true} {
		t.Run(strconv.FormatBool(proceed), func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(configPath, []byte("data_dir = "+strconv.Quote(dir)+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			oldRun := runSetupOnlyFn
			t.Cleanup(func() { runSetupOnlyFn = oldRun })
			oldConfigPath := config.ConfigPath
			t.Cleanup(func() { config.ConfigPath = oldConfigPath })
			runSetupOnlyFn = func(*config.Config, string, func()) bool {
				if contender, err := core.AcquireDataDirLock(dir); err == nil {
					contender.Release()
					t.Fatal("wizard entered without directory ownership")
				}
				_, err := (configWizardStore{}).ApplyProjects(func(core.WizardSnapshot) ([]core.WizardProjectWrite, error) {
					return []core.WizardProjectWrite{{Name: "probe", AgentType: "codex", PlatformType: "discord"}}, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				return proceed
			}
			got, lock := startSetupWizard(configPath, func() {})
			if got != proceed {
				t.Fatalf("continue = %v, want %v", got, proceed)
			}
			finalConfig, err := config.Load(configPath)
			if err != nil || finalConfig.DataDir != dir {
				t.Fatalf("wizard changed the locked data directory: cfg=%+v, err=%v", finalConfig, err)
			}
			if proceed {
				if lock == nil {
					t.Fatal("continuation lost directory lock")
				}
				defer lock.Release()
				if contender, err := core.AcquireDataDirLock(dir); err == nil {
					contender.Release()
					t.Fatal("directory unlocked during in-process continuation")
				}
				lock.Release()
			}
			next, err := core.AcquireDataDirLock(dir)
			if err != nil {
				t.Fatalf("wizard retained released directory: %v", err)
			}
			next.Release()
		})
	}
}

// M2: the first-run config enables the web admin on this machine only, with a token.
func TestBootstrapSetupConfigLoopbackWithToken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := bootstrapSetupConfig(p); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForSetup(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Management.Enabled == nil || !*cfg.Management.Enabled || cfg.Management.Host != "127.0.0.1" || len(cfg.Management.Token) < 16 {
		t.Fatalf("management = %+v", cfg.Management)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("config perm = %v", fi.Mode().Perm())
	}
}
