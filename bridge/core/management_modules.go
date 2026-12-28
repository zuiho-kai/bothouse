package core

// 接入应用 (#150): one page that answers "which chat apps can this household reach right now".
// Only reads state. Adding or removing a platform stays in the setup wizard (the add-platform
// deep link this page hands out); turning a module off stays `bothouse module disable` (#812),
// so this file has no writer and no second source of truth for config.toml.

import (
	"net/http"
)

// PlatformModule is one row of the 接入应用 page.
//
// State is "enabled" when at least one configured entry is active, "disabled"
// when every configured entry is disabled, and "not_configured" when none are found.
type PlatformModule struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	State    string   `json:"state"`
	Enabled  []string `json:"enabled,omitempty"`  // projects with an active section
	Disabled []string `json:"disabled,omitempty"` // projects whose sections are all disabled
	// AddPath is the setup wizard's add-platform entry for this module (SetupWizard add mode).
	AddPath         string                 `json:"add_path"`
	LivestreamRooms []LivestreamRoomConfig `json:"livestream_rooms,omitempty"`
}

// LivestreamRoomConfig exposes a configured room identity without platform credentials.
type LivestreamRoomConfig struct {
	Runtime         *LivestreamStatus `json:"runtime,omitempty"`
	Project         string            `json:"project"`
	DisplayName     string            `json:"display_name,omitempty"`
	Agent           string            `json:"agent"`
	Kind            string            `json:"kind"`
	ID              string            `json:"id"`
	Login           string            `json:"login,omitempty"`
	PublicModel     string            `json:"public_model,omitempty"`
	PublicModelPort int64             `json:"public_model_port,omitempty"`
	Disabled        bool              `json:"disabled"`
}

// moduleRowOrder is the order the page lists apps in: the three chat apps the owner named, then
// DSH itself (the shell the plugins load into).
var moduleRowOrder = []string{"qq", "discord", "feishu", "dsh", "twitch", "youtube"}

// moduleRowLabels are the display names; QQ and 飞书 are not translated (the wizard shows them
// as-is too, bridge/web/src/pages/Setup/SetupWizard.tsx platform cards).
var moduleRowLabels = map[string]string{
	"qq":      "QQ",
	"discord": "Discord",
	"feishu":  "飞书 / Lark",
	"dsh":     "DSH",
	"twitch":  "Twitch",
	"youtube": "YouTube Live",
}

// SetPlatformModules wires the read-only module listing to config.ModuleStates (cmd/cc-connect,
// the only package that imports both config and core).
func (m *ManagementServer) SetPlatformModules(fn func() map[string]PlatformModule) {
	m.platformModules = fn
}

func (m *ManagementServer) configuredModuleRows(names []string) []PlatformModule {
	fromConfig := map[string]PlatformModule{}
	if m.platformModules != nil {
		fromConfig = m.platformModules()
	}
	rows := make([]PlatformModule, 0, len(names))
	for _, name := range names {
		if name == "twitch" && twitchSetup == nil || name == "youtube" && checkYouTubeSetup == nil {
			continue
		}
		row, ok := fromConfig[name]
		if !ok {
			row = PlatformModule{Name: name}
		}
		row.Name = name
		row.Label = moduleRowLabels[name]
		switch {
		case len(row.Enabled) > 0:
			row.State = "enabled"
		case len(row.Disabled) > 0:
			row.State = "disabled"
		default:
			row.State = "not_configured"
		}
		// The wizard takes the module name as its platform parameter (addPlatformMode).
		row.AddPath = "/setup?add=1&platform=" + name
		rows = append(rows, row)
	}
	return rows
}

// platformModuleRows adds the DSH web and desktop profiles to the config.toml rows.
func (m *ManagementServer) platformModuleRows() []PlatformModule {
	rows := m.configuredModuleRows(moduleRowOrder)
	// A working DSH profile can still be reported when the other profile is broken.
	for i := range rows {
		if rows[i].Name != "dsh" {
			continue
		}
		enabled, disabled, _ := ListDSHModuleProfiles()
		switch {
		case len(enabled) > 0:
			rows[i].State = "enabled"
		case len(disabled) > 0:
			rows[i].State = "disabled"
		default:
			rows[i].State = "not_configured"
		}
		// DSH is configured on its own page (setup wizard's DSH step), not by a platform param.
		rows[i].AddPath = "/setup?add=1&platform=dsh"
	}
	return rows
}

// handleModules answers GET /api/v1/modules with one row per app the panel shows.
func (m *ManagementServer) handleModules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	rows := m.platformModuleRows()
	configured := 0
	for _, row := range rows {
		if row.State != "not_configured" {
			configured++
		}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"modules": rows,
		// the page's empty state says this instead of drawing four blank cards
		"configured": configured,
	})
}
