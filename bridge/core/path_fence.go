package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolvePath returns the absolute path with every symbolic link resolved. A path that does not
// exist yet is resolved through its nearest existing parent. It fails when the path is relative or
// a part of it cannot be resolved; callers must treat unresolved paths as outside any fence.
func ResolvePath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("path is not absolute: " + path)
	}
	path = filepath.Clean(path)
	rest := ""
	for cur := path; ; {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		// Lstat tells a missing entry from a dangling link: only a truly missing entry may be
		// skipped, a link that points nowhere could be made to point anywhere later.
		if _, lerr := os.Lstat(cur); !errors.Is(lerr, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// PathInsideDirs reports whether path is one of dirs or below one of them after resolving
// symbolic links on both sides (ResolvePath).
func PathInsideDirs(path string, dirs []string) (bool, error) {
	real, err := ResolvePath(path)
	if err != nil {
		return false, err
	}
	for _, d := range dirs {
		realDir, err := ResolvePath(d)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(foldPathOS(realDir), foldPathOS(real))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true, nil
		}
	}
	return false, nil
}

func foldPathOS(p string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}
