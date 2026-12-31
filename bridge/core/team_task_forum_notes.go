package core

import (
	"bufio"
	"bytes"
	"io"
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

	// taskForumNotesReadBufBytes is the pooled reader buffer size for streaming scans.
	taskForumNotesReadBufBytes = 32 << 10 // 32 KiB

	// taskForumNotesCacheMaxEntries and taskForumNotesCacheMaxBytes bound the
	// process-wide stat cache so closed or rotated paths cannot grow memory.
	taskForumNotesCacheMaxEntries = 256
	taskForumNotesCacheMaxBytes   = 4 << 20 // 4 MiB
)

var (
	taskForumGoalHeadingBytes     = []byte("总目标")
	taskForumOriginalHeadingBytes = []byte("用户原话")

	taskForumNotesReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, taskForumNotesReadBufBytes)
		},
	}

	taskForumNotesCacheInst = newTaskForumNotesCache(taskForumNotesCacheMaxEntries, taskForumNotesCacheMaxBytes)

	// taskForumNotesReadBytes counts actual file bytes read by scanTaskForumNotesFile
	// for benchmark and regression verification.
	taskForumNotesReadBytes atomic.Int64
)

type taskForumNotesEntry struct {
	info     os.FileInfo
	size     int64
	modNano  int64
	goal     string
	original string
	bytes    int
	lastUsed uint64
}

type taskForumNotesCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	totalBytes int
	clock      uint64
	entries    map[string]*taskForumNotesEntry
}

func newTaskForumNotesCache(maxEntries, maxBytes int) *taskForumNotesCache {
	return &taskForumNotesCache{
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
	size := info.Size()
	modNano := info.ModTime().UnixNano()
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[path]; ok && e.size == size && e.modNano == modNano && os.SameFile(e.info, info) {
		c.clock++
		e.lastUsed = c.clock
		return e.goal, e.original, true
	}
	return "", "", false
}

func (c *taskForumNotesCache) store(path string, info os.FileInfo, goal, original string) {
	entryBytes := len(path) + len(goal) + len(original)
	modNano := info.ModTime().UnixNano()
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
		size:     info.Size(),
		modNano:  modNano,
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
// item's Where file using a bounded stat cache and streaming prefix scan.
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
	goal, original, scannedInfo, ok := scanTaskForumNotesFileWithInfo(path)
	if !ok {
		c.delete(path)
		return "", ""
	}
	c.store(path, scannedInfo, goal, original)
	return goal, original
}

type notesCountingReader struct {
	r io.Reader
	n int64
}

func (cr *notesCountingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.n += int64(n)
	return n, err
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func appendCappedSection(b *strings.Builder, chunk []byte, limit int) {
	if len(chunk) == 0 || b.Len() >= limit {
		return
	}
	rem := limit - b.Len()
	if len(chunk) > rem {
		chunk = chunk[:rem]
	}
	b.Write(chunk)
}

func trimIncompleteUTF8Tail(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size != 1 {
			break
		}
		// Only drop trailing bytes that could be a truncated multi-byte UTF-8 sequence.
		if s[len(s)-1] < utf8.RuneSelf {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

// scanTaskForumNotesFile streams at most taskForumNotesMaxScanBytes from path
// with a pooled buffer, stopping early once both target sections finish or a
// NUL byte indicates binary data.
func scanTaskForumNotesFile(path string) (goal, original string) {
	goal, original, _, _ = scanTaskForumNotesFileWithInfo(path)
	return goal, original
}

func scanTaskForumNotesFileWithInfo(path string) (goal, original string, info os.FileInfo, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", nil, false
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return "", "", nil, false
	}

	cr := notesCountingReader{r: io.LimitReader(f, taskForumNotesMaxScanBytes)}
	defer func() {
		if cr.n > 0 {
			taskForumNotesReadBytes.Add(cr.n)
		}
	}()

	br := taskForumNotesReaderPool.Get().(*bufio.Reader)
	br.Reset(&cr)
	defer func() {
		br.Reset(nil)
		taskForumNotesReaderPool.Put(br)
	}()

	const (
		secNone = iota
		secGoal
		secOriginal
	)

	var (
		goalBuf, origBuf strings.Builder
		seenGoal         bool
		seenOrig         bool
		current          = secNone
		lineNum          = 0
		lineHasMore      = false
	)

	for {
		chunk, readErr := br.ReadSlice('\n')
		if len(chunk) > 0 {
			if bytes.IndexByte(chunk, 0) >= 0 {
				return "", "", info, true
			}
			isFull := readErr == bufio.ErrBufferFull
			if !lineHasMore {
				isHeading := len(chunk) >= 3 && chunk[0] == '#' && chunk[1] == '#' && isASCIIWhitespace(chunk[2])
				if isHeading {
					if current == secGoal {
						seenGoal = true
					} else if current == secOriginal {
						seenOrig = true
					}
					if seenGoal && seenOrig {
						break
					}
					current = secNone
					if !isFull {
						title := bytes.TrimSpace(chunk[2:])
						if !seenGoal && bytes.Equal(title, taskForumGoalHeadingBytes) {
							current = secGoal
						} else if !seenOrig && bytes.Equal(title, taskForumOriginalHeadingBytes) {
							current = secOriginal
						}
					}
					lineHasMore = isFull
					if !isFull {
						lineNum++
					}
					if readErr != nil && !isFull {
						break
					}
					continue
				}
				if lineNum == 0 && !isFull {
					title := bytes.TrimSpace(chunk)
					if bytes.Equal(title, taskForumGoalHeadingBytes) {
						current = secGoal
						lineNum++
						if readErr != nil {
							break
						}
						continue
					}
					if bytes.Equal(title, taskForumOriginalHeadingBytes) {
						current = secOriginal
						lineNum++
						if readErr != nil {
							break
						}
						continue
					}
				}
			}
			switch current {
			case secGoal:
				appendCappedSection(&goalBuf, chunk, taskForumNotesMaxSectionBytes)
			case secOriginal:
				appendCappedSection(&origBuf, chunk, taskForumNotesMaxSectionBytes)
			}
			lineHasMore = isFull
			if !isFull {
				lineNum++
			}
		}
		if readErr != nil && readErr != bufio.ErrBufferFull {
			break
		}
	}

	if goalBuf.Len() > 0 {
		goal = strings.TrimSpace(trimIncompleteUTF8Tail(goalBuf.String()))
	}
	if origBuf.Len() > 0 {
		original = strings.TrimSpace(trimIncompleteUTF8Tail(origBuf.String()))
	}
	return goal, original, info, true
}
