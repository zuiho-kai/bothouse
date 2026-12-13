package codex

import (
	"slices"
	"testing"

	"github.com/chenhg5/cc-connect/scope"
)

func TestScopeFenceArgs(t *testing.T) {
	sc := scope.Scope{WorkDir: "/w", AddDirs: []string{"/b"}, RoleDir: "/role", Mode: "full-auto"}
	got := scopeFenceArgs(sc, []string{"BOARD_DIR=/board"})
	want := []string{"-c", `sandbox_workspace_write.writable_roots=["/b","/role","/board"]`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	sc.Mode = "yolo"
	if got := scopeFenceArgs(sc, nil); got != nil {
		t.Errorf("yolo: got %q, want nothing", got)
	}
	if got := scopeFenceArgs(scope.Scope{WorkDir: "/w", Mode: "full-auto"}, nil); got != nil {
		t.Errorf("outside a channel folder: got %q, want nothing", got)
	}
}
