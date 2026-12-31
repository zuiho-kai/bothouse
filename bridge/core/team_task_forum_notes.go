package core

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core/team"
)

const (
	// taskForumNotesMaxScanBytes bounds how much of a Where file is scanned for
	// "## 总目标" and "## 用户原话". Handoff notes place these sections near the
	// top; large non-note files (such as active log files) stop after this prefix.
	taskForumNotesMaxScanBytes = 256 << 10 // 256 KiB

	// taskForumNotesMaxSectionBytes bounds each cached section string. Task forum
	// cards are truncated to the platform post limit (~2000 runes), so 64 KiB
	// keeps well above any renderable content while capping retained memory.
	taskForumNotesMaxSectionBytes = 64 << 10 // 64 KiB

	// taskForumNotesCacheMaxEntries and taskForumNotesCacheMaxBytes bound the
	// process-wide stat cache so closed or rotated paths cannot grow memory.
	taskForumNotesCacheMaxEntries = 256
	taskForumNotesCacheMaxBytes   = 4 << 20 // 4 MiB
)

var (
	taskForumGoalHeadingBytes     = []byte("总目标")
	taskForumOriginalHeadingBytes = []byte("用户原话")

	// taskForumNotesBufPool holds prefix buffers with one extra byte so cutAtRune
	// can inspect the boundary byte when a file exceeds taskForumNotesMaxScanBytes.
	taskForumNotesBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, taskForumNotesMaxScanBytes+1)
			return &b
		},
	}

	taskForumNotesCacheInst = newTaskForumNotesCache(taskForumNotesCacheMaxEntries, taskForumNotesCacheMaxBytes)

	// taskForumNotesReadBytes counts actual file bytes read by scanTaskForumNotes
	// for benchmark and regression verification.
	taskForumNotesReadBytes atomic.Int64
)

type taskForumNotesEntry struct {
	info     os.FileInfo
	stamp    boardFileStamp
	goal     string
	original string
	bytes    int
	lastUsed uint64
}

type taskForumNotesCache struct {
	mu         sync.Mutex
	open       func(string) (*os.File, error)
	maxEntries int
	maxBytes   int
	totalBytes int
	clock      uint64
	entries    map[string]*taskForumNotesEntry
}

func newTaskForumNotesCache(maxEntries, maxBytes int) *taskForumNotesCache {
	return &taskForumNotesCache{
		open:       os.Open,
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		entries:    make(map[string]*taskForumNotesEntry),
	}
}

func (c *taskForumNotesCache) delete(path string) {
	c.mu.Lock()
	if old, ok := c.entries[path]; ok {
		c.totalBytes -= old.bytes
		delete(c.entries, path)
	}
	c.mu.Unlock()
}

func (c *taskForumNotesCache) stats() (entries, totalBytes int) {
	c.mu.Lock()
	entries, totalBytes = len(c.entries), c.totalBytes
	c.mu.Unlock()
	return entries, totalBytes
}

func (c *taskForumNotesCache) lookup(path string, info os.FileInfo) (goal, original string, hit bool) {
	stamp := newFileStamp(info)
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[path]; ok && e.stamp == stamp && os.SameFile(e.info, info) {
		c.clock++
		e.lastUsed = c.clock
		return e.goal, e.original, true
	}
	return "", "", false
}

func (c *taskForumNotesCache) store(path string, info os.FileInfo, goal, original string) {
	entryBytes := len(path) + len(goal) + len(original)
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[path]; ok {
		c.totalBytes -= old.bytes
		delete(c.entries, path)
	}
	if entryBytes > c.maxBytes || c.maxEntries <= 0 {
		return
	}
	c.clock++
	c.entries[path] = &taskForumNotesEntry{
		info:     info,
		stamp:    newFileStamp(info),
		goal:     goal,
		original: original,
		bytes:    entryBytes,
		lastUsed: c.clock,
	}
	c.totalBytes += entryBytes
	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxBytes {
		var victimKey string
		var victimUsed uint64
		first := true
		for k, v := range c.entries {
			if first || v.lastUsed < victimUsed {
				victimKey = k
				victimUsed = v.lastUsed
				first = false
			}
		}
		if first {
			break
		}
		c.totalBytes -= c.entries[victimKey].bytes
		delete(c.entries, victimKey)
	}
}

// readTaskForumNotes returns the "总目标" and "用户原话" sections from a board
// item's Where file using a bounded stat cache and a bounded prefix read.
func readTaskForumNotes(where string) (goal, original string) {
	return taskForumNotesCacheInst.read(where)
}

func (c *taskForumNotesCache) read(where string) (goal, original string) {
	path := team.ExpandHome(strings.TrimSpace(where))
	if path == "" || !filepath.IsAbs(path) {
		return "", ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		c.delete(path)
		return "", ""
	}
	if goal, original, hit := c.lookup(path, info); hit {
		return goal, original
	}
	goal, original, scannedInfo, err := c.scan(path)
	if err != nil {
		// Not cached: the stamp would still match once reads work again.
		slog.Warn("task forum: cannot read the notes file", "path", path, "error", err)
		c.delete(path)
		return "", ""
	}
	c.store(path, scannedInfo, goal, original)
	return goal, original
}

// scan reads at most taskForumNotesMaxScanBytes of path and extracts both sections with
// notesSection, so cards and other notes readers agree on what a section is.
func (c *taskForumNotesCache) scan(path string) (goal, original string, info os.FileInfo, err error) {
	f, err := c.open(path)
	if err != nil {
		return "", "", nil, err
	}
	defer f.Close()
	if info, err = f.Stat(); err != nil {
		return "", "", nil, err
	}
	bufp := taskForumNotesBufPool.Get().(*[]byte)
	defer taskForumNotesBufPool.Put(bufp)
	n, err := io.ReadFull(f, *bufp)
	taskForumNotesReadBytes.Add(int64(n))
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", "", nil, err
	}
	prefix := cutAtRune((*bufp)[:n], taskForumNotesMaxScanBytes)
	// Logs and media name neither section; skip copying the prefix for them.
	if !bytes.Contains(prefix, taskForumGoalHeadingBytes) && !bytes.Contains(prefix, taskForumOriginalHeadingBytes) {
		return "", "", info, nil
	}
	if bytes.IndexByte(prefix, 0) >= 0 {
		return "", "", info, nil
	}
	notes := string(prefix)
	// Cloned, or a cached section would keep the whole prefix alive.
	section := func(head []byte) string {
		return strings.Clone(cutAtRune(notesSection(notes, string(head)), taskForumNotesMaxSectionBytes))
	}
	return section(taskForumGoalHeadingBytes), section(taskForumOriginalHeadingBytes), info, nil
}

// cutAtRune returns at most limit bytes of s without splitting a UTF-8 sequence.
func cutAtRune[T ~string | ~[]byte](s T, limit int) T {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
