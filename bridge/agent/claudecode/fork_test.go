package claudecode

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestStartForkedSessionPassesForkSession(t *testing.T) {
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Skip("true is unavailable")
	}
	a := &Agent{cmd: bin, workDir: t.TempDir()}
	s, err := a.StartForkedSession(context.Background(), "original")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(s.(*claudeSession).cmd.Args, " ")
	_ = s.Close()
	if !strings.Contains(args, "--resume original --fork-session") {
		t.Fatalf("args %q: want --resume original --fork-session", args)
	}
	plain, err := a.StartSession(context.Background(), "original")
	if err != nil {
		t.Fatal(err)
	}
	args = strings.Join(plain.(*claudeSession).cmd.Args, " ")
	_ = plain.Close()
	if strings.Contains(args, "--fork-session") {
		t.Fatalf("plain resume forks: %q", args)
	}
	if _, err := a.StartForkedSession(context.Background(), core.ContinueSession); err == nil {
		t.Fatal("forked a session that was never saved")
	}
}
