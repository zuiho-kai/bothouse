//go:build windows

package codexhome

import "golang.org/x/sys/windows"

// profileDir: the profile folder Windows has on record (FOLDERID_Profile), as the dirs crate Codex uses reads it.
func profileDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return ""
	}
	return p
}
