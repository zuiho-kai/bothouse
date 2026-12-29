package core

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRefreshAgentHookScriptsDanglingCodeMaps(t *testing.T) {
	useRepoHooks(t)
	data := t.TempDir()
	cm := AgentCodeMapsDir(data)
	target := filepath.Join(data, "missing-maps")
	if err := os.Symlink(target, cm); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	dir := AgentHooksDir(data)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(dir, "run.py")
	if err := os.WriteFile(run, []byte("# stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	const version = "v0.1.111-16-g840d85ee3"
	if ok, err := RefreshAgentHookScripts(data, version); err != nil || !ok {
		t.Fatalf("refresh failed: %v %v", ok, err)
	}
	if dest, err := os.Readlink(cm); err != nil || dest != target {
		t.Fatalf("codemaps link changed: %q %v", dest, err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected missing target, got %v", err)
	}
	want, err := fs.ReadFile(AgentHookFS, "contrib/hooks/run.py")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(run); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("run.py was not refreshed: %v", err)
	}
	if stamp, err := os.ReadFile(filepath.Join(dir, agentHooksVersionFile)); err != nil || string(stamp) != version+"\n" {
		t.Fatalf("unexpected hook version: %q %v", stamp, err)
	}
}

func TestRefreshAgentHookScripts(t *testing.T) {
	useRepoHooks(t)
	data := t.TempDir()
	// not installed: nothing written
	if ok, err := RefreshAgentHookScripts(data, "v0.1.62"); ok || err != nil {
		t.Fatalf("not installed: got %v %v", ok, err)
	}
	if _, err := InstallAgentHookScripts(data); err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(AgentHooksDir(data), "bash-guard.py")
	stale := []byte("# stale 11-06 copy\n")
	os.WriteFile(guard, stale, 0o755)
	// dev builds keep what is on disk
	for _, v := range []string{"dev", "v0.1.61-dev1283"} {
		if ok, _ := RefreshAgentHookScripts(data, v); ok {
			t.Fatalf("%s should not refresh", v)
		}
	}
	if ok, err := RefreshAgentHookScripts(data, "v0.1.62"); !ok || err != nil {
		t.Fatalf("release upgrade: got %v %v", ok, err)
	}
	if b, _ := os.ReadFile(guard); string(b) == string(stale) {
		t.Fatal("stale guard not replaced")
	}
	// same version again: no rewrite
	os.WriteFile(guard, stale, 0o755)
	if ok, _ := RefreshAgentHookScripts(data, "v0.1.62"); ok {
		t.Fatal("same version rewrote")
	}
	if ok, _ := RefreshAgentHookScripts(data, "v0.1.63"); !ok {
		t.Fatal("next release did not refresh")
	}
	// #2386: a deployed develop build (git describe) refreshes too
	os.WriteFile(guard, stale, 0o755)
	if ok, _ := RefreshAgentHookScripts(data, "v0.1.102-155-gf0cb47b76"); !ok {
		t.Fatal("deployed develop build did not refresh")
	}
	if b, _ := os.ReadFile(guard); string(b) == string(stale) {
		t.Fatal("stale guard not replaced by the develop build")
	}
}
