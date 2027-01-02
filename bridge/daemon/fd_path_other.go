//go:build !darwin && !linux

package daemon

import "os"

// RegularFilePathOfFD returns "" on platforms without fd-to-path inspection.
func RegularFilePathOfFD(_ *os.File) string {
	return ""
}
