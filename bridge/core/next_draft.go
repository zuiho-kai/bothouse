package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A running job may be interrupted before its author returns a manifest.
// Copy only editable project files as optional reference, never as outputs.
// A disappearing or partial draft must not block the new revision.
func copyNextDraft(old, dir string) bool {
	root, err := os.OpenRoot(old)
	if err != nil {
		return false
	}
	defer root.Close()
	left := DefaultMaxAttachmentSize
	copied := false
	_ = fs.WalkDir(root.FS(), "project", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, mode, err := nextProjectFile(root, strings.TrimPrefix(path, "project/"), left)
		if err != nil {
			return nil
		}
		target := filepath.Join(dir, "draft", path)
		if os.MkdirAll(filepath.Dir(target), 0700) != nil || os.WriteFile(target, data, mode) != nil {
			return fs.SkipAll
		}
		copied = true
		left -= int64(len(data))
		if left == 0 {
			return fs.SkipAll
		}
		return nil
	})
	return copied
}
