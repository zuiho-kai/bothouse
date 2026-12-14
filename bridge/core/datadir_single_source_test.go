package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #2002: a path built as ~/.bothouse instead of from ccconnect.DataDir both writes to the wrong
// place and, on a machine that has only ~/.cc-connect, creates ~/.bothouse — which moves the bridge
// to an empty data directory from its next start (two configs, #1997). New code goes through
// ccconnect.DataDir; the entries below compare or fall back to the old name on purpose.
func TestDataDirHasOneSource(t *testing.T) {
	allowed := map[string]bool{
		"legacy_data.go":     true, // compares the data dir against the default
		"setup_dsh_embed.go": true, // legacy fallback for an earlier release's dsh directory
	}
	re := regexp.MustCompile(`filepath\.Join\(home, "\.bothouse"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || allowed[f] {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if re.MatchString(line) && !strings.Contains(line, "dshLegacyFallback") {
				t.Errorf("%s:%d builds ~/.bothouse itself; use ccconnect.DataDir(home): %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestDSHWebStateFollowsLegacyDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BOTHOUSE_DATA_DIR", "")
	if err := os.Mkdir(filepath.Join(home, ".cc-connect"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, want := dshWebStatePath(), filepath.Join(home, ".cc-connect", "dsh-web.json"); got != want {
		t.Fatalf("dshWebStatePath = %s, want %s", got, want)
	}
	if _, err := os.Stat(filepath.Join(home, ".bothouse")); !os.IsNotExist(err) {
		t.Fatalf("~/.bothouse must not be created: %v", err)
	}
}

// #2471: a second bothouse with its own config.toml (the JiuwenSwarm app) next to a live ~/.bothouse
// must not read or write that bridge's dsh-web.json; an upgrade without a config in ~/.bothouse still does.
func TestDSHLegacyFallbackSkipsAnotherLiveBridge(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	app := filepath.Join(home, "app", "data")
	t.Setenv("BOTHOUSE_DATA_DIR", app)
	legacy := filepath.Join(home, ".bothouse")
	for _, d := range []string{app, legacy} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(legacy, "dsh-web.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// upgrade: ~/.bothouse has no config of its own, its record is still read
	if got := dshWebStatePath(); got != filepath.Join(legacy, "dsh-web.json") {
		t.Fatalf("upgrade case: dshWebStatePath = %s, want the legacy record", got)
	}
	for _, d := range []string{app, legacy} {
		if err := os.WriteFile(filepath.Join(d, "config.toml"), []byte(""), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := dshWebStatePath(), filepath.Join(app, "dsh-web.json"); got != want {
		t.Fatalf("two bridges: dshWebStatePath = %s, want %s", got, want)
	}
}
