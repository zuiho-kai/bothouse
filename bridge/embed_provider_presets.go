package ccconnect

import _ "embed"

// ProviderPresetsJSON is the built-in recommended provider list; the management API serves it
// before the remote copy is refreshed.
//
//go:embed provider-presets.json
var ProviderPresetsJSON []byte
