package core

import (
	"context"
	"net/http"
)

// handleSetupChannelPage (/setup/channel-page) is the wizard's 直接在这里用 (#2590).
//
// GET: offered = no role is configured and DSH does not serve the channels, so the wizard offers the page;
// first_run = offered and not picked yet, so the desktop window shows the wizard instead of the channels.
// POST starts the page and returns its address.
func (m *ManagementServer) handleSetupChannelPage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		offered := m.noRolesYet() && !ChannelPageYieldsToDSH()
		mgmtJSON(w, http.StatusOK, map[string]any{"offered": offered, "first_run": offered && !ChannelPageWanted()})
	case http.MethodPost:
		if ChannelPageYieldsToDSH() {
			mgmtError(w, http.StatusConflict, "DSH serves this machine's channels")
			return
		}
		// Not r.Context(): a window closed while the page starts must not lose track of it.
		page, err := StartChannelPage(context.Background(), m.configFilePath)
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"url": page.URL})
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) noRolesYet() bool {
	if m.wizardStore == nil {
		return false
	}
	snap, err := m.wizardStore.Snapshot()
	return err == nil && len(snap.Projects) == 0
}
