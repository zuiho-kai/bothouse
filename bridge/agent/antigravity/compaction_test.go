package antigravity

import (
	"slices"
	"testing"
)

func TestCompactionEnv(t *testing.T) {
	t.Setenv(compactOverrideEnv, "")
	if got := compactionEnv([]string{"A=1"}); !slices.Equal(got, []string{compactOverrideEnv + "=200000", "A=1"}) {
		t.Fatalf("default not set: %v", got)
	}
	own := []string{compactOverrideEnv + "=400K"}
	if got := compactionEnv(own); !slices.Equal(got, own) {
		t.Fatalf("configured value must win: %v", got)
	}
	t.Setenv(compactOverrideEnv, "300000")
	if got := compactionEnv(nil); len(got) != 0 {
		t.Fatalf("the bridge's own environment must win: %v", got)
	}
}
