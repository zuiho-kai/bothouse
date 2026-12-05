package core

import (
	"os"
	"strings"
	"testing"
)

// #2366: the channel page and the DSH-hosted plugin get BOTHOUSE_BIN = this bridge, so their `bothouse setup …`
// never lands on an older bothouse found on PATH (or none: the Mac app's binary is not on PATH).
func TestChannelPluginEnvNamesThisBridge(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	want := "BOTHOUSE_BIN=" + exe
	for name, env := range map[string][]string{"channel page": channelPageEnv(""), "dsh web / desktop": dshPluginEnv(t.TempDir())} {
		found := false
		for _, kv := range env {
			if kv == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s env has no %s: %s", name, want, strings.Join(env[max(0, len(env)-6):], " "))
		}
	}
}
