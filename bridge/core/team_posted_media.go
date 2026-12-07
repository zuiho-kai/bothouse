package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// A task's deliverable can reach the chat channel twice: the lead releases a file the workspace
// submitted ahead of its report (ws-pass <file>), then the report hands the same file back and its
// release posts every attachment it carries. What a task has posted in a chat channel is kept by
// content, and an exit leaves out what that task already posted there.
const (
	postedMediaFile = "posted-media.json"
	postedMediaKeep = exitImageOwnerKeep // same retention as the exit image owners
)

var postedMediaMu sync.Mutex

func mediaSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func postedMediaKey(chat string, board int) string { return chat + "#" + strconv.Itoa(board) }

// loadPostedMedia: "<chat>#<board>" -> content hash -> when it was posted. Callers hold postedMediaMu.
func loadPostedMedia(dataDir string) map[string]map[string]time.Time {
	posted := map[string]map[string]time.Time{}
	if b, err := os.ReadFile(filepath.Join(dataDir, teamReportDir, postedMediaFile)); err == nil {
		_ = json.Unmarshal(b, &posted)
	}
	return posted
}

// postedMedia returns the hashes task board already posted in chat.
func postedMedia(dataDir, chat string, board int) map[string]bool {
	out := map[string]bool{}
	if dataDir == "" || chat == "" || board <= 0 {
		return out
	}
	postedMediaMu.Lock()
	defer postedMediaMu.Unlock()
	for sum := range loadPostedMedia(dataDir)[postedMediaKey(chat, board)] {
		out[sum] = true
	}
	return out
}

// notePostedMedia records that task board posted these contents in chat.
func notePostedMedia(dataDir, chat string, board int, sums ...string) {
	if dataDir == "" || chat == "" || board <= 0 || len(sums) == 0 {
		return
	}
	postedMediaMu.Lock()
	defer postedMediaMu.Unlock()
	now := time.Now()
	posted := loadPostedMedia(dataDir)
	for k, m := range posted {
		for sum, at := range m {
			if now.Sub(at) > postedMediaKeep {
				delete(m, sum)
			}
		}
		if len(m) == 0 {
			delete(posted, k)
		}
	}
	k := postedMediaKey(chat, board)
	if posted[k] == nil {
		posted[k] = map[string]time.Time{}
	}
	for _, s := range sums {
		posted[k][s] = now
	}
	b, err := json.Marshal(posted)
	if err != nil {
		return
	}
	path := filepath.Join(dataDir, teamReportDir, postedMediaFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		slog.Warn("posted media: dir failed", "error", err)
		return
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		slog.Warn("posted media: save failed", "error", err)
	}
}

// unpostedFiles drops the files in posted and marks the rest with their content hash, so the
// record names the original also when the file is re-encoded to fit the upload line.
func unpostedFiles(files []FileAttachment, posted map[string]bool) []FileAttachment {
	var out []FileAttachment
	for _, f := range files {
		f.sum = mediaSum(f.Data)
		if posted[f.sum] {
			slog.Info("team exit: file already posted for this task; not posted again", "file", f.FileName)
			continue
		}
		out = append(out, f)
	}
	return out
}

func unpostedImages(images []ImageAttachment, posted map[string]bool) []ImageAttachment {
	var out []ImageAttachment
	for _, img := range images {
		if posted[mediaSum(img.Data)] {
			slog.Info("team exit: image already posted for this task; not posted again", "file", img.FileName)
			continue
		}
		out = append(out, img)
	}
	return out
}
