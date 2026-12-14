package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A name on the removed list that contrib/lead still has would be written and deleted on every sync.
func TestLeadRuntimeRemovedNamesAreGone(t *testing.T) {
	for _, name := range leadRuntimeRemoved {
		if name != filepath.Base(name) || strings.ContainsAny(name, "*?[") {
			t.Errorf("%q: plain names only", name)
		}
		if _, err := os.Lstat(filepath.Join("..", "contrib", "lead", name)); !os.IsNotExist(err) {
			t.Errorf("%s is still in contrib/lead", name)
		}
	}
}
