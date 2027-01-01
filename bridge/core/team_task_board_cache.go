package core

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/chenhg5/cc-connect/core/team"
)

const (
	// closureOriginalDirName is the subdirectory under the board directory holding
	// externalized closure_original markdown files.
	closureOriginalDirName = "closure-originals"

	// boardCacheMaxEntries bounds the number of cached (dir, file) pairs so tests
	// using many temporary directories cannot accumulate unbounded entries.
	boardCacheMaxEntries = 64
)

// FileStamp identifies a file or directory version across stat calls.
type FileStamp struct {
	exists    bool
	size      int64
	modNano   int64
	dev       uint64
	ino       uint64
	ctimeNano int64
}

// Exists reports whether the path existed when the stamp was taken.
func (s FileStamp) Exists() bool { return s.exists }

type boardFileStamp = FileStamp

// StatFileStamp returns the FileStamp of path, or a zero stamp if it does not exist.
func StatFileStamp(path string) (FileStamp, error) {
	return statBoardFile(path)
}

// NewFileStamp builds a FileStamp from an existing os.FileInfo.
func NewFileStamp(fi os.FileInfo) FileStamp {
	return newFileStamp(fi)
}

func statBoardFile(path string) (boardFileStamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return boardFileStamp{}, nil
		}
		return boardFileStamp{}, err
	}
	return newFileStamp(fi), nil
}

func newFileStamp(fi os.FileInfo) boardFileStamp {
	stamp := boardFileStamp{
		exists:  true,
		size:    fi.Size(),
		modNano: fi.ModTime().UnixNano(),
	}
	fillPlatformFileStamp(&stamp, fi)
	return stamp
}

type rawRowSpan struct {
	offset int64
	length int
}

type boardFileSnapshot struct {
	dir        string
	name       string
	stamp      boardFileStamp
	items      []teamTaskBoardItem
	byID       map[int]int
	rawSpans   map[int]rawRowSpan
	askStamps  map[int]boardFileStamp
	rawJSONErr error

	closedOnce  sync.Once
	closedIDs   map[int]bool
	doneIDsOnce sync.Once
	doneIDs     map[int]bool
}

// itemRefByID returns a shallow read-only copy of the latest row for id.
// Callers must not mutate slice or map fields on the returned item.
func (s *boardFileSnapshot) itemRefByID(id int) (teamTaskBoardItem, bool) {
	if s == nil || id <= 0 {
		return teamTaskBoardItem{}, false
	}
	idx, ok := s.byID[id]
	if !ok || idx < 0 || idx >= len(s.items) {
		return teamTaskBoardItem{}, false
	}
	return s.items[idx], true
}

func (s *boardFileSnapshot) closedIDSet() map[int]bool {
	if s == nil {
		return emptyClosedBoardIDs
	}
	s.closedOnce.Do(func() {
		closed := make(map[int]bool, len(s.byID))
		for id, idx := range s.byID {
			if id <= 0 || idx < 0 || idx >= len(s.items) {
				continue
			}
			it := s.items[idx]
			if !it.notCompleted() || (it.AutoPruned != "" && (it.ReviewAccepted != "" || it.ClosureFinal)) {
				closed[id] = true
			}
		}
		for changed := true; changed; {
			changed = false
			for id, idx := range s.byID {
				if id <= 0 || closed[id] || idx < 0 || idx >= len(s.items) {
					continue
				}
				it := s.items[idx]
				if !it.notCompleted() {
					continue
				}
				if ref := boardItemSupersededByID(it); ref > 0 && ref != id && closed[ref] {
					closed[id] = true
					changed = true
				}
			}
		}
		s.closedIDs = closed
	})
	return s.closedIDs
}

var emptyClosedBoardIDs = map[int]bool{}

type boardFileCacheEntry struct {
	mu       sync.RWMutex
	snap     *boardFileSnapshot
	lastUsed atomic.Int64
}

type boardFileCacheStore struct {
	mu      sync.Mutex
	entries map[string]*boardFileCacheEntry
	clock   atomic.Int64
}

var teamTaskBoardCache = &boardFileCacheStore{
	entries: make(map[string]*boardFileCacheEntry),
}

func init() {
	team.SetBoardWriteHook(invalidateTeamTaskBoardCache)
}

func (c *boardFileCacheStore) entryFor(dir, name string) *boardFileCacheEntry {
	key := dir + "\x00" + name
	tick := c.clock.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ent, ok := c.entries[key]; ok {
		ent.lastUsed.Store(tick)
		return ent
	}
	if len(c.entries) >= boardCacheMaxEntries {
		var oldestKey string
		var oldestTick int64
		for k, v := range c.entries {
			lu := v.lastUsed.Load()
			if oldestKey == "" || lu < oldestTick {
				oldestKey = k
				oldestTick = lu
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	ent := &boardFileCacheEntry{}
	ent.lastUsed.Store(tick)
	c.entries[key] = ent
	return ent
}

// invalidateTeamTaskBoardCache drops cached snapshots for dir after a local write.
func invalidateTeamTaskBoardCache(dir string) {
	if dir == "" {
		return
	}
	prefix := filepath.Clean(dir) + "\x00"
	teamTaskBoardCache.mu.Lock()
	var targets []*boardFileCacheEntry
	for k, ent := range teamTaskBoardCache.entries {
		if strings.HasPrefix(k, prefix) {
			targets = append(targets, ent)
		}
	}
	teamTaskBoardCache.mu.Unlock()
	for _, ent := range targets {
		ent.mu.Lock()
		ent.snap = nil
		ent.mu.Unlock()
	}
}

func teamTaskAskPath(dir string, id int) string {
	return filepath.Join(dir, "asks", strconv.Itoa(id)+".md")
}

func askStampsMatch(dir string, stamps map[int]boardFileStamp) bool {
	for id, prev := range stamps {
		cur, err := statBoardFile(teamTaskAskPath(dir, id))
		if err != nil || cur != prev {
			return false
		}
	}
	return true
}

func refreshAskTexts(snap *boardFileSnapshot) *boardFileSnapshot {
	if snap == nil || len(snap.askStamps) == 0 {
		return snap
	}
	updated := &boardFileSnapshot{
		dir:        snap.dir,
		name:       snap.name,
		stamp:      snap.stamp,
		items:      slices.Clone(snap.items),
		byID:       snap.byID,
		rawSpans:   snap.rawSpans,
		askStamps:  make(map[int]boardFileStamp, len(snap.askStamps)),
		rawJSONErr: snap.rawJSONErr,
	}
	for i := range updated.items {
		if updated.items[i].Ask == nil {
			continue
		}
		id := updated.items[i].ID
		path := teamTaskAskPath(snap.dir, id)
		st, err := statBoardFile(path)
		if err == nil {
			updated.askStamps[id] = st
		}
		if st.exists {
			updated.items[i].askText = readTeamTaskAsk(snap.dir, id)
		} else {
			updated.items[i].askText = ""
		}
	}
	return updated
}

// parseTeamTaskBoardFile reads and parses a board JSONL file once, keeping typed items
// immutable inside the snapshot while tracking raw JSON syntax errors and byte spans
// independently of typed schema constraints.
func parseTeamTaskBoardFile(dir, name string) ([]teamTaskBoardItem, map[int]int, map[int]rawRowSpan, map[int]boardFileStamp, error, error) {
	path := filepath.Join(dir, name)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil, nil, nil, nil
		}
		return nil, nil, nil, nil, nil, err
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)
	var (
		items      []teamTaskBoardItem
		byID       map[int]int
		rawSpans   map[int]rawRowSpan
		askStamps  map[int]boardFileStamp
		rawJSONErr error
		offset     int64
	)
	for {
		lineStart := offset
		line, readErr := readBoundedLine(reader, teamBoardMaxRowBytes)
		offset += int64(len(line))
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return items, byID, rawSpans, askStamps, rawJSONErr, readErr
		}
		if len(line) == 0 && errors.Is(readErr, io.EOF) {
			break
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		var it teamTaskBoardItem
		if uErr := json.Unmarshal(trimmed, &it); uErr == nil {
			if it.ID > 0 {
				if rawSpans == nil {
					rawSpans = make(map[int]rawRowSpan)
				}
				rawSpans[it.ID] = rawRowSpan{offset: lineStart, length: len(trimmed)}
				it.boardDir = dir
				if it.Ask != nil {
					st, sErr := statBoardFile(teamTaskAskPath(dir, it.ID))
					if askStamps == nil {
						askStamps = make(map[int]boardFileStamp)
					}
					if sErr == nil {
						askStamps[it.ID] = st
					}
					if st.exists {
						it.askText = readTeamTaskAsk(dir, it.ID)
					}
				}
				if byID == nil {
					byID = make(map[int]int)
				}
				byID[it.ID] = len(items)
				items = append(items, it)
			}
		} else {
			// Typed struct decode failed: distinguish truly malformed JSON from valid JSON
			// carrying legacy/untyped field values (e.g., string at_ts).
			var rawObj map[string]any
			if rErr := json.Unmarshal(trimmed, &rawObj); rErr != nil {
				if rawJSONErr == nil {
					rawJSONErr = rErr
				}
			} else if rawObj != nil {
				if num, ok := rawObj["id"].(float64); ok && int(num) > 0 {
					if rawSpans == nil {
						rawSpans = make(map[int]rawRowSpan)
					}
					rawSpans[int(num)] = rawRowSpan{offset: lineStart, length: len(trimmed)}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
	}
	return items, byID, rawSpans, askStamps, rawJSONErr, nil
}

// readBoundedLine reads one newline-delimited record while capping line size at maxBytes
// (matching bufio.Scanner's ErrTooLong semantics for oversized rows).
func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return nil, bufio.ErrTooLong
		}
		if len(buf) == 0 && !errors.Is(err, bufio.ErrBufferFull) {
			return frag, err
		}
		buf = append(buf, frag...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return buf, err
		}
	}
}

// loadTeamTaskBoardSnapshot returns a cached immutable snapshot of <dir>/<name>, refreshing
// it whenever the file's identity (exists, size, mtime, dev/ino/ctime) or any referenced
// ask file changes. Concurrent misses on the same file share a single parse.
func loadTeamTaskBoardSnapshot(dir, name string) (*boardFileSnapshot, error) {
	if dir == "" {
		return nil, nil
	}
	cleanDir := filepath.Clean(dir)
	path := filepath.Join(cleanDir, name)
	stamp, err := statBoardFile(path)
	if err != nil {
		return nil, err
	}
	ent := teamTaskBoardCache.entryFor(cleanDir, name)

	// Fast path: read-lock hit when neither the board file nor any ask file changed.
	ent.mu.RLock()
	snap := ent.snap
	ent.mu.RUnlock()
	if !stamp.exists {
		if snap != nil {
			ent.mu.Lock()
			if ent.snap == snap {
				ent.snap = nil
			}
			ent.mu.Unlock()
		}
		return nil, nil
	}
	if snap != nil && snap.stamp == stamp && askStampsMatch(cleanDir, snap.askStamps) {
		return snap, nil
	}

	// Slow path: serialize refreshes per file to avoid thundering-herd full parses.
	ent.mu.Lock()
	defer ent.mu.Unlock()

	stampBefore, err := statBoardFile(path)
	if err != nil {
		return nil, err
	}
	if !stampBefore.exists {
		ent.snap = nil
		return nil, nil
	}
	if ent.snap != nil && ent.snap.stamp == stampBefore {
		if askStampsMatch(cleanDir, ent.snap.askStamps) {
			return ent.snap, nil
		}
		ent.snap = refreshAskTexts(ent.snap)
		return ent.snap, nil
	}

	items, byID, rawSpans, askStamps, rawJSONErr, parseErr := parseTeamTaskBoardFile(cleanDir, name)
	fresh := &boardFileSnapshot{
		dir:        cleanDir,
		name:       name,
		stamp:      stampBefore,
		items:      items,
		byID:       byID,
		rawSpans:   rawSpans,
		askStamps:  askStamps,
		rawJSONErr: rawJSONErr,
	}
	if parseErr != nil {
		return fresh, parseErr
	}
	// Only cache if the file did not change mid-read; otherwise return the read snapshot
	// without pinning a potentially stale stamp.
	if stampAfter, sErr := statBoardFile(path); sErr == nil && stampAfter == stampBefore {
		ent.snap = fresh
	}
	return fresh, nil
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneTeamTaskBoardItem(it teamTaskBoardItem) teamTaskBoardItem {
	if it.Ask != nil {
		cp := *it.Ask
		it.Ask = &cp
	}
	it.WaitKind = cloneStringPtr(it.WaitKind)
	it.WatchPR = slices.Clone(it.WatchPR)
	it.PRNews = slices.Clone(it.PRNews)
	it.WaitTask = slices.Clone(it.WaitTask)
	it.WaitNews = slices.Clone(it.WaitNews)
	it.DependsOn = slices.Clone(it.DependsOn)
	if it.Milestones != nil {
		cp := *it.Milestones
		cp.Items = slices.Clone(cp.Items)
		cp.Reports = slices.Clone(cp.Reports)
		it.Milestones = &cp
	}
	it.ClosureChanges = slices.Clone(it.ClosureChanges)
	it.GoalSteps = slices.Clone(it.GoalSteps)
	if it.Assigner != nil {
		cp := *it.Assigner
		it.Assigner = &cp
	}
	it.FixCommits = slices.Clone(it.FixCommits)
	it.RelayReturns = slices.Clone(it.RelayReturns)
	if it.PRBinding != nil {
		cp := *it.PRBinding
		it.PRBinding = &cp
	}
	it.PRMerge = cloneStringMap(it.PRMerge)
	if it.ReleaseHold != nil {
		cp := *it.ReleaseHold
		it.ReleaseHold = &cp
	}
	it.AwaitDeploy = cloneStringMap(it.AwaitDeploy)
	it.Deployed = cloneStringMap(it.Deployed)
	return it
}

func cloneTeamTaskBoardItems(src []teamTaskBoardItem) []teamTaskBoardItem {
	if len(src) == 0 {
		return nil
	}
	out := make([]teamTaskBoardItem, len(src))
	for i := range src {
		out[i] = cloneTeamTaskBoardItem(src[i])
	}
	return out
}

func (s *boardFileSnapshot) itemByID(id int) *teamTaskBoardItem {
	if s == nil || id <= 0 {
		return nil
	}
	idx, ok := s.byID[id]
	if !ok || idx < 0 || idx >= len(s.items) {
		return nil
	}
	cp := cloneTeamTaskBoardItem(s.items[idx])
	return &cp
}

// boardItemByIDInDir looks up id in the active board first and falls back to the done
// archive only when not found, using cached ID indexes.
func boardItemByIDInDir(dir string, id int) *teamTaskBoardItem {
	if dir == "" || id <= 0 {
		return nil
	}
	if snap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardFile); snap != nil {
		if it := snap.itemByID(id); it != nil {
			return it
		}
	}
	if snap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile); snap != nil {
		if it := snap.itemByID(id); it != nil {
			return it
		}
	}
	return nil
}

// boardDirLookup batches many ID lookups within one request/pass so each board file is
// stat-checked at most once per directory.
type boardDirLookup struct {
	open map[string]*boardFileSnapshot
	done map[string]*boardFileSnapshot
}

func newBoardDirLookup() *boardDirLookup {
	return &boardDirLookup{
		open: make(map[string]*boardFileSnapshot),
		done: make(map[string]*boardFileSnapshot),
	}
}

func (l *boardDirLookup) byID(dir string, id int) *teamTaskBoardItem {
	if dir == "" || id <= 0 {
		return nil
	}
	cleanDir := filepath.Clean(dir)
	snap, loaded := l.open[cleanDir]
	if !loaded {
		snap, _ = loadTeamTaskBoardSnapshot(cleanDir, team.TaskBoardFile)
		l.open[cleanDir] = snap
	}
	if it := snap.itemByID(id); it != nil {
		return it
	}
	doneSnap, doneLoaded := l.done[cleanDir]
	if !doneLoaded {
		doneSnap, _ = loadTeamTaskBoardSnapshot(cleanDir, team.TaskBoardDoneFile)
		l.done[cleanDir] = doneSnap
	}
	return doneSnap.itemByID(id)
}

func (s *boardFileSnapshot) doneIDSet() map[int]bool {
	if s == nil {
		return emptyClosedBoardIDs
	}
	s.doneIDsOnce.Do(func() {
		ids := make(map[int]bool, len(s.byID))
		for id := range s.byID {
			ids[id] = true
		}
		s.doneIDs = ids
	})
	return s.doneIDs
}

func boardDoneIDSet(dir string) map[int]bool {
	snap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile)
	if snap == nil {
		return emptyClosedBoardIDs
	}
	return snap.doneIDSet()
}

func (it teamTaskBoardItem) hasClosureOriginal() bool {
	return it.ClosureOriginal != "" || it.ClosureOriginalFile != ""
}

// closureOriginal returns the full closure_original text bound to this item snapshot.
// Inline payloads stay immutable inside the snapshot; externalized files are content-addressed
// by SHA-256 prefix and return an explicit error if missing, unsafe, or corrupted.
func (it teamTaskBoardItem) closureOriginal() (string, error) {
	if it.ClosureOriginal != "" {
		return it.ClosureOriginal, nil
	}
	if it.ClosureOriginalFile != "" {
		if it.boardDir == "" {
			return "", fmt.Errorf("external closure_original %q: missing board directory", it.ClosureOriginalFile)
		}
		return readExternalClosureOriginal(it.boardDir, it.ClosureOriginalFile)
	}
	return "", nil
}

func externalClosureDigestPrefix(filename string) (string, bool) {
	if !strings.HasSuffix(filename, ".md") {
		return "", false
	}
	stem := strings.TrimSuffix(filename, ".md")
	dash := strings.IndexByte(stem, '-')
	if dash <= 0 || dash+1 >= len(stem) {
		return "", false
	}
	idPart, hexPart := stem[:dash], stem[dash+1:]
	if len(hexPart) != 16 {
		return "", false
	}
	for i := 0; i < len(idPart); i++ {
		if idPart[i] < '0' || idPart[i] > '9' {
			return "", false
		}
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", false
		}
	}
	return hexPart, true
}

func readExternalClosureOriginal(boardDir, relPath string) (string, error) {
	if boardDir == "" || relPath == "" {
		return "", fmt.Errorf("empty board directory or external closure path")
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if filepath.IsAbs(cleanRel) || cleanRel == "." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || cleanRel == ".." {
		return "", fmt.Errorf("unsafe external closure path %q", relPath)
	}
	allowedRoot := filepath.Clean(filepath.Join(boardDir, closureOriginalDirName))
	target := filepath.Clean(filepath.Join(boardDir, cleanRel))
	if filepath.Dir(target) != allowedRoot {
		return "", fmt.Errorf("external closure path %q escapes %s", relPath, closureOriginalDirName)
	}
	if rootInfo, err := os.Lstat(allowedRoot); err != nil {
		return "", fmt.Errorf("stat %s: %w", closureOriginalDirName, err)
	} else if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return "", fmt.Errorf("%s must be a non-symlink directory", closureOriginalDirName)
	}
	if fi, err := os.Lstat(target); err != nil {
		return "", fmt.Errorf("stat external closure %q: %w", relPath, err)
	} else if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("external closure %q must be a regular non-symlink file", relPath)
	}
	b, err := os.ReadFile(target)
	if err != nil {
		return "", fmt.Errorf("read external closure %q: %w", relPath, err)
	}
	if len(b) == 0 {
		return "", fmt.Errorf("external closure %q is empty", relPath)
	}
	if expectedHex, hasDigest := externalClosureDigestPrefix(filepath.Base(target)); hasDigest {
		sum := sha256.Sum256(b)
		actualHex := hex.EncodeToString(sum[:8])
		if actualHex != expectedHex {
			return "", fmt.Errorf("external closure %q digest mismatch: got %s want %s", relPath, actualHex, expectedHex)
		}
	}
	return string(b), nil
}

// readRawBoardRowByID loads the raw JSON object map for a single task ID using cached byte
// spans while preserving strict malformed-JSON error reporting across scanned files.
func readRawBoardRowByID(dir string, id int) (map[string]any, string, bool, error) {
	for _, name := range []string{team.TaskBoardFile, team.TaskBoardDoneFile} {
		snap, err := loadTeamTaskBoardSnapshot(dir, name)
		if err != nil {
			return nil, "", false, fmt.Errorf("%s: %w", name, err)
		}
		if snap == nil {
			continue
		}
		if snap.rawJSONErr != nil {
			return nil, "", false, fmt.Errorf("%s: %w", name, snap.rawJSONErr)
		}
		span, ok := snap.rawSpans[id]
		if !ok {
			continue
		}
		row, ok, err := readRawBoardRowAt(filepath.Join(snap.dir, name), snap.stamp, id, span.offset, span.length)
		if err != nil {
			return nil, "", false, fmt.Errorf("%s: %w", name, err)
		}
		if ok {
			return row, filepath.Join(snap.dir, name), name == team.TaskBoardFile, nil
		}
		// File changed between snapshot and ReadAt; refresh once and scan cleanly.
		invalidateTeamTaskBoardCache(dir)
		return scanRawBoardRowByID(dir, id)
	}
	return nil, "", false, nil
}

func readRawBoardRowAt(path string, expected boardFileStamp, id int, offset int64, length int) (map[string]any, bool, error) {
	if offset < 0 || length <= 0 || length > teamBoardMaxRowBytes {
		return nil, false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	buf := make([]byte, length)
	n, rErr := f.ReadAt(buf, offset)
	if rErr != nil && !errors.Is(rErr, io.EOF) {
		return nil, false, rErr
	}
	if n != length {
		return nil, false, nil
	}
	after, sErr := statBoardFile(path)
	if sErr != nil || after != expected {
		return nil, false, nil
	}
	var row map[string]any
	if err := json.Unmarshal(buf, &row); err != nil {
		return nil, false, err
	}
	number, ok := row["id"].(float64)
	if !ok || int(number) != id {
		return nil, false, nil
	}
	return row, true, nil
}

func scanRawBoardRowByID(dir string, id int) (map[string]any, string, bool, error) {
	for _, name := range []string{team.TaskBoardFile, team.TaskBoardDoneFile} {
		path := filepath.Join(dir, name)
		file, err := os.Open(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, "", false, err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(nil, teamBoardMaxRowBytes)
		var found map[string]any
		for scanner.Scan() {
			var row map[string]any
			if err = json.Unmarshal(scanner.Bytes(), &row); err != nil {
				break
			}
			if number, ok := row["id"].(float64); ok && int(number) == id {
				found = row
			}
		}
		if err == nil {
			err = scanner.Err()
		}
		file.Close()
		if err != nil {
			return nil, "", false, fmt.Errorf("%s: %w", name, err)
		}
		if found != nil {
			return found, path, name == team.TaskBoardFile, nil
		}
	}
	return nil, "", false, nil
}
