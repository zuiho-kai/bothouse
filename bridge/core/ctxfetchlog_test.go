package core

import (
	"os"
	"strings"
	"testing"
)

func TestLogCtxFetch(t *testing.T) {
	dir := t.TempDir()
	LogCtxFetch(dir, "[#AB12cd34]", "maomao", "sess1")
	LogCtxFetch(dir, "ab12cd34", "", "")
	b, err := os.ReadFile(CtxFetchLogFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"id":"ab12cd34"`) || !strings.Contains(lines[0], `"project":"maomao"`) || !strings.Contains(lines[0], `"session":"sess1"`) {
		t.Fatalf("bad log: %q", b)
	}
}
