// Package codexhome finds the directory Codex CLI keeps its login and config in, the way Codex itself does.
//
// Codex (codex-rs find_codex_home) takes $CODEX_HOME, else <home>/.codex, and its home comes from the Rust
// dirs crate: $HOME on macOS and Linux, but on Windows the profile folder Windows has on record for the user
// (SHGetKnownFolderPath FOLDERID_Profile), not %USERPROFILE%. Go's os.UserHomeDir and Node's os.homedir read
// %USERPROFILE%, so when that variable points elsewhere bothouse looked for auth.json in a folder Codex never
// uses and showed 需登录 for a Codex that was logged in (#2396; on winlocal with USERPROFILE and HOME pointed
// at an empty folder `codex login status` still answered "Logged in using ChatGPT").
package codexhome

import (
	"os"
	"path/filepath"
	"strings"
)

// Dir is Codex's own directory: $CODEX_HOME, else <the user's profile folder>/.codex; "" when neither is known.
func Dir() string {
	if h := strings.TrimSpace(os.Getenv("CODEX_HOME")); h != "" {
		return h
	}
	if h := Profile(); h != "" {
		return filepath.Join(h, ".codex")
	}
	return ""
}

// Profile is the home folder Codex resolves (see the package comment); "" when none is known.
func Profile() string {
	if h := profileDir(); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}
