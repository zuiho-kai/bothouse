//go:build darwin && cgo && nextmac

package core

import "testing"

func bindWorkspaceCLI(t *testing.T, lead, worker *Engine) {
	t.Helper()
	runtime, err := OpenEmbeddedNext(lead.dataDir, embeddedScript(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	clock := NewNextClock(runtime)
	t.Cleanup(clock.Close)
	lead.timerScheduler.UseNextClock(clock)
	t.Cleanup(lead.timerScheduler.Stop)
	BindNextRuntime(lead, runtime)
	BindNextRuntime(worker, runtime)
}

func TestCUJ_NextAskInTurnCLI(t *testing.T) {
	checkAskInTurnCLI(t, askFixture(t, bindWorkspaceCLI))
}

func TestCUJ_NextAskBgWakeCLI(t *testing.T) {
	checkAskBgWakeCLI(t, askFixture(t, bindWorkspaceCLI))
}

func TestCUJ_NextThCLI(t *testing.T) {
	checkThCLI(t, askFixture(t, bindWorkspaceCLI))
}

func TestCUJ_NextWorkspaceBatchCLI(t *testing.T) {
	checkWorkspaceBatchCLI(t, bindWorkspaceCLI)
}
