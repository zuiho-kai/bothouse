//go:build !windows

package cursor

import "strconv"

// escapeArg approximates Windows quoting on non-Windows so unit tests of the
// length helper stay meaningful in CI (Ubuntu). Real CreateProcess limits only
// apply on Windows builds.
func escapeArg(s string) string {
	if s == "" {
		return `""`
	}
	need := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\v', '"':
			need = true
		}
	}
	if !need {
		return s
	}
	return strconv.Quote(s)
}
