package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #2353: install.sh prints Chinese. Under `set -u` a bare "$rc：" makes some shells read the full-width colon as part
// of the variable name and stop the install with "rc：: unbound variable". A variable right before a non-ASCII
// character must be written ${name}.
func TestInstallShBracesVariablesBeforeNonASCII(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bad := regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*[^\x00-\x7f]`)
	for i, line := range strings.Split(string(b), "\n") {
		if m := bad.FindString(line); m != "" {
			t.Errorf("install.sh:%d: %q — write ${name} before a non-ASCII character", i+1, m)
		}
	}
}
