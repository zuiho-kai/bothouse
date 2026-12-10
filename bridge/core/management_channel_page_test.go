package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// snapshotStore: a WizardStore that only answers Snapshot, with the given projects.
type snapshotStore struct {
	WizardStore
	projects []string
}

func (s snapshotStore) Snapshot() (WizardSnapshot, error) {
	var snap WizardSnapshot
	for _, p := range s.projects {
		snap.Projects = append(snap.Projects, WizardExistingProject{Name: p})
	}
	return snap, nil
}

func getChannelPageOffer(t *testing.T, m *ManagementServer) map[string]bool {
	t.Helper()
	w := httptest.NewRecorder()
	m.handleSetupChannelPage(w, httptest.NewRequest(http.MethodGet, "/setup/channel-page", nil))
	var got struct {
		Data map[string]bool `json:"data"` // mgmtJSON wraps the answer in {"ok":…,"data":…}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Data == nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body.String(), err)
	}
	return got.Data
}

// Old users (roles already configured) are offered 直接在这里用 too, not preselected, with a 新功能 notice
// that stays closed once closed; a fresh install is unchanged (offered, preselected, first run).
func TestChannelPageOfferedToOldUsers(t *testing.T) {
	channelPageTestHome(t)
	t.Setenv("PATH", "/nonexistent") // no local dsh: DSH does not serve the channels

	fresh := getChannelPageOffer(t, &ManagementServer{wizardStore: snapshotStore{}})
	if !fresh["offered"] || !fresh["fresh"] || !fresh["first_run"] || fresh["notice"] {
		t.Fatalf("fresh install: %v", fresh)
	}

	old := &ManagementServer{wizardStore: snapshotStore{projects: []string{"discord-bot"}}}
	got := getChannelPageOffer(t, old)
	if !got["offered"] || got["fresh"] || got["first_run"] || !got["notice"] {
		t.Fatalf("old user: %v", got)
	}

	w := httptest.NewRecorder()
	old.handleSetupChannelPage(w, httptest.NewRequest(http.MethodPost, "/setup/channel-page", strings.NewReader(`{"dismiss":true}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body.String())
	}
	if got := getChannelPageOffer(t, old); !got["offered"] || got["notice"] {
		t.Fatalf("after dismiss: %v", got)
	}

	markChannelPage() // a user who already uses the page gets no notice either
	if got := getChannelPageOffer(t, &ManagementServer{wizardStore: snapshotStore{projects: []string{"x"}}}); got["notice"] {
		t.Fatalf("page in use: %v", got)
	}
}

// DSH serves the channels: neither the box nor the notice.
func TestChannelPageNotOfferedBesideDSH(t *testing.T) {
	channelPageTestHome(t)
	writeTestFile(t, dshMembersFile(), "[]")
	got := getChannelPageOffer(t, &ManagementServer{wizardStore: snapshotStore{projects: []string{"dsh-role"}}})
	if got["offered"] || got["notice"] || got["first_run"] {
		t.Fatalf("DSH user: %v", got)
	}
}
