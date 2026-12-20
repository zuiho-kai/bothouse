package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func nextProject(name string) bool { return strings.EqualFold(filepath.Ext(name), ".zip") }

const nextProjectAuthor = `Implement a runnable multi-file project under project/ here. Do NOT create the ZIP. The bridge will package only your listed files. Include all required modules and launch instructions. Exclude inputs, private paths, live data, credentials, caches and unrelated files. Return ONLY JSON {"files":["main.py","lib/module.py","README.md"]} using your actual output paths relative to project/ with forward slashes, no hidden files.`

const nextProjectReview = `Inspect all packaged files for completeness and privacy. The bridge already extracted the exact archive contents under project/ here. Run the extracted project, not the ZIP itself. In the SAME command, name the entry point literally as project/<path>, test it and hash the ZIP, not the entry point. Do not rely on any unshipped code. `

// Build both the review tree and ZIP from the same bytes in a fresh directory.
// Never walk the author workspace or accept an author-supplied archive.
func nextProjectSnapshot(dir, artifact, reply string, inputs ...nextInput) (string, error) {
	var manifest struct {
		Files []string `json:"files"`
	}
	reply = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(reply), "```json"), "```"))
	if json.Unmarshal([]byte(reply), &manifest) != nil || len(manifest.Files) == 0 {
		return "", errors.New("missing project manifest")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	review, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+"-review-")
	if err != nil {
		return "", err
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	// Stable ordering and no timestamps let the repair loop detect a repeat.
	slices.Sort(manifest.Files)
	left := DefaultMaxAttachmentSize
	for _, name := range manifest.Files {
		data, mode, err := nextProjectFile(root, name, left)
		if err != nil {
			return "", err
		}
		if len(inputs) > 0 && originalUpload(inputs, fmt.Sprintf("%x", sha256.Sum256(data))) {
			return "", errOriginalUpload
		}
		left -= int64(len(data))
		path := filepath.Join(review, "project", name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return "", err
		}
		// Exclusive creation also rejects aliases on case-insensitive volumes.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			return "", err
		}
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		entry, err := z.CreateHeader(h)
		if err == nil {
			_, err = io.MultiWriter(f, entry).Write(data)
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	return review, os.WriteFile(filepath.Join(review, artifact), archive.Bytes(), 0600)
}

func nextProjectFile(root *os.Root, name string, left int64) ([]byte, os.FileMode, error) {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00\r\n") || strings.HasPrefix(name, ".") || strings.Contains(name, "/.") {
		return nil, 0, errors.New("invalid project path")
	}
	path := filepath.Join("project", name)
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() {
			return nil, 0, errors.New("invalid project directory")
		}
	}
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > left {
		return nil, 0, errors.New("invalid project file")
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if !nextProjectSingleLink(f, info) {
		return nil, 0, errors.New("linked project file")
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, 0, errors.New("cannot capture project file")
	}
	return data, 0600 | info.Mode().Perm()&0100, nil
}
