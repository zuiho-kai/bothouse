package core

import (
	"net/http"
	"testing"
)

// #2190 审查 12: in setup mode (no project, nothing hot-loads) a reload restarts the bridge, so the
// projects `setup apply` just wrote are loaded; before it answered 200 and loaded nothing.
func TestReloadInSetupModeRestarts(t *testing.T) {
	drain := func() {
		for {
			select {
			case <-RestartCh:
			default:
				return
			}
		}
	}
	drain()
	t.Cleanup(drain)
	m := NewManagementServer(0, "tok", nil)
	r, code := mgmtPostHandler(t, m.handleReload, "/api/v1/reload", nil)
	if code != http.StatusOK || !r.OK {
		t.Fatalf("code %d ok %v err %q", code, r.OK, r.Error)
	}
	select {
	case <-RestartCh:
	default:
		t.Fatal("setup-mode reload did not ask for a restart")
	}
	// a restart already asked for: not a second one, and not a success
	RestartCh <- RestartRequest{}
	r, code = mgmtPostHandler(t, m.handleReload, "/api/v1/reload", nil)
	if code != http.StatusConflict || r.OK {
		t.Fatalf("restart pending: code %d ok %v", code, r.OK)
	}
}

func TestReloadWithHotLoadDoesNotRestart(t *testing.T) {
	m := NewManagementServer(0, "tok", nil)
	m.SetHotLoadFunc(func() HotLoadResult { return HotLoadResult{Added: []string{"p"}} })
	select {
	case <-RestartCh:
	default:
	}
	r, code := mgmtPostHandler(t, m.handleReload, "/api/v1/reload", nil)
	if code != http.StatusOK || !r.OK {
		t.Fatalf("code %d ok %v err %q", code, r.OK, r.Error)
	}
	select {
	case <-RestartCh:
		t.Fatal("a bridge that hot-loads must not restart on reload")
	default:
	}
}
