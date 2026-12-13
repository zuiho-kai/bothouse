package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"
)

// channelPageNoticeOff: the user closed the 新功能 notice of 直接在这里用, so it is not shown again.
const channelPageNoticeOff = "standalone.notice-off"

// handleSetupChannelPage (/setup/channel-page) is the wizard's 直接在这里用 (#2590).
//
// GET: offered = DSH does not serve the channels, so the wizard offers the page (a machine with roles too:
// an old user sees it, not preselected); fresh = no role is configured yet, so it comes preselected;
// first_run = fresh, offered and not picked yet, so the desktop window shows the wizard instead of the channels;
// notice = offered to a machine with roles that never used the page and did not close the 新功能 notice;
// running = the channels are served now (channelsServed).
// POST starts the page and returns its address; POST {"dismiss":true} closes the notice for good.
func (m *ManagementServer) handleSetupChannelPage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// #2811: the page this machine chats on is down: the window that asks gets it back, not a blank chat.
		restoreChannelPage()
		offered := !ChannelPageYieldsToDSH()
		fresh := m.noRolesYet()
		wanted := ChannelPageWanted()
		if offered && wanted && !channelsServed() {
			// the window waits for this answer: a page that does not come up soon leaves it its start button
			ctx, cancel := context.WithTimeout(context.Background(), cloudWebTestTimeout)
			if _, err := StartChannelPage(ctx, m.configFilePath); err != nil {
				slog.Warn("channel page: not started for the window", "error", err)
			}
			cancel()
		}
		mgmtJSON(w, http.StatusOK, map[string]any{
			"offered": offered, "fresh": fresh,
			"first_run": offered && fresh && !wanted,
			"notice":    offered && !fresh && !wanted && !channelPageNoticeClosed(),
			// #2703: something serves the channels now (dsh web or the page); without it the desktop window
			// shows its start button instead of the proxy's 「DSH 没有在运行」 text.
			"running": channelsServed(),
		})
	case http.MethodPost:
		var body struct {
			Dismiss bool `json:"dismiss"`
		}
		if b, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(b) > 0 {
			_ = json.Unmarshal(b, &body)
		}
		if body.Dismiss {
			if err := closeChannelPageNotice(); err != nil {
				mgmtError(w, http.StatusInternalServerError, err.Error())
				return
			}
			mgmtJSON(w, http.StatusOK, map[string]any{"notice": false})
			return
		}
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

// channelsServed: the /dsh mount has something to show, a dsh web or the standalone page (handleDSHProxy).
func channelsServed() bool {
	// A dsh web counts only when it has the channels: without them it answers the chat with a 404 (#2811).
	if _, _, err := runningDSHWeb(); err == nil && ChannelPageYieldsToDSH() {
		return true
	}
	p, ok := recordedChannelPage()
	return ok && processAlive(p.PID)
}

func (m *ManagementServer) noRolesYet() bool {
	if m.wizardStore == nil {
		return false
	}
	snap, err := m.wizardStore.Snapshot()
	return err == nil && len(snap.Projects) == 0
}

func channelPageNoticeClosed() bool {
	_, err := os.Stat(channelPagePath(channelPageNoticeOff))
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func closeChannelPageNotice() error {
	if err := os.MkdirAll(collabDataDir(), 0o700); err != nil {
		return err
	}
	err := os.WriteFile(channelPagePath(channelPageNoticeOff), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600)
	if err != nil {
		slog.Warn("channel page: notice not closed", "error", err)
	}
	return err
}
