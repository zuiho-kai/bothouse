package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	WikiHumanZoneStart = "<!-- bothouse:human-start -->"
	WikiHumanZoneEnd   = "<!-- bothouse:human-end -->"
	WikiAIZoneStart    = "<!-- bothouse:ai-start -->"
	WikiAIZoneEnd      = "<!-- bothouse:ai-end -->"
	wikiPendingDirName = ".bothouse-pending"
)

var (
	ErrWikiZoneSyntax      = errors.New("wiki zone marker syntax error")
	ErrHumanZoneProtected  = errors.New("AI write attempted to alter a human-locked wiki zone")
	ErrWikiPendingConflict = errors.New("target wiki page changed since proposal was queued")
	ErrWikiPendingNotFound = errors.New("pending wiki proposal not found")
)

type WikiZoneKind string

const (
	WikiZoneHuman    WikiZoneKind = "human"
	WikiZoneAI       WikiZoneKind = "ai"
	WikiZoneUnmarked WikiZoneKind = "unmarked"
)

type WikiZoneBlock struct {
	Kind      WikiZoneKind `json:"kind"`
	StartLine int          `json:"start_line"` // 0-based inclusive
	EndLine   int          `json:"end_line"`   // 0-based exclusive
	Content   string       `json:"content"`
}

var (
	wikiZoneMarkerRE = regexp.MustCompile(`^\s*<!--\s*bothouse:(human|ai)-(start|end)\s*-->\s*$`)
	wikiBulletRE     = regexp.MustCompile(`^(\s*)[-*+]\s+\S`)
)

// ParseWikiZones splits a Markdown document into ordered human, AI, and unmarked blocks.
func ParseWikiZones(text string) ([]WikiZoneBlock, error) {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	var blocks []WikiZoneBlock
	current := WikiZoneUnmarked
	start := 0

	for i, line := range lines {
		m := wikiZoneMarkerRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		kind := WikiZoneKind(m[1])
		edge := m[2]
		if edge == "start" {
			if current != WikiZoneUnmarked {
				return nil, fmt.Errorf("%w: nested bothouse:%s-start at line %d inside %s zone", ErrWikiZoneSyntax, kind, i+1, current)
			}
			if i > start {
				blocks = append(blocks, WikiZoneBlock{
					Kind:      WikiZoneUnmarked,
					StartLine: start,
					EndLine:   i,
					Content:   strings.Join(lines[start:i], "\n"),
				})
			}
			current = kind
			start = i
		} else {
			if current != kind {
				return nil, fmt.Errorf("%w: unmatched bothouse:%s-end at line %d (in %s zone)", ErrWikiZoneSyntax, kind, i+1, current)
			}
			blocks = append(blocks, WikiZoneBlock{
				Kind:      kind,
				StartLine: start,
				EndLine:   i + 1,
				Content:   strings.Join(lines[start:i+1], "\n"),
			})
			current = WikiZoneUnmarked
			start = i + 1
		}
	}

	if current != WikiZoneUnmarked {
		return nil, fmt.Errorf("%w: unclosed bothouse:%s-start at line %d", ErrWikiZoneSyntax, current, start+1)
	}
	if start < len(lines) {
		blocks = append(blocks, WikiZoneBlock{
			Kind:      WikiZoneUnmarked,
			StartLine: start,
			EndLine:   len(lines),
			Content:   strings.Join(lines[start:], "\n"),
		})
	}
	return blocks, nil
}

// AssertHumanZonesPreserved checks that every human-locked block from before exists verbatim in after.
func AssertHumanZonesPreserved(before, after string) error {
	beforeZones, err := ParseWikiZones(before)
	if err != nil {
		return err
	}
	afterZones, err := ParseWikiZones(after)
	if err != nil {
		return err
	}
	var beforeHuman, afterHuman []string
	for _, z := range beforeZones {
		if z.Kind == WikiZoneHuman {
			beforeHuman = append(beforeHuman, z.Content)
		}
	}
	if len(beforeHuman) == 0 {
		return nil
	}
	for _, z := range afterZones {
		if z.Kind == WikiZoneHuman {
			afterHuman = append(afterHuman, z.Content)
		}
	}
	if len(beforeHuman) != len(afterHuman) {
		return ErrHumanZoneProtected
	}
	for i := range beforeHuman {
		if beforeHuman[i] != afterHuman[i] {
			return ErrHumanZoneProtected
		}
	}
	return nil
}

func wikiHumanLineSet(text string) (map[int]bool, error) {
	zones, err := ParseWikiZones(text)
	if err != nil {
		return nil, err
	}
	set := make(map[int]bool)
	for _, z := range zones {
		if z.Kind == WikiZoneHuman {
			for i := z.StartLine; i < z.EndLine; i++ {
				set[i] = true
			}
		}
	}
	return set, nil
}

type WikiForgetMatch struct {
	Page       string `json:"page"`
	LineNumber int    `json:"line_number"`
	EndLine    int    `json:"end_line"`
	Line       string `json:"line"`
	Block      string `json:"block"`
}

type WikiForgetSkip struct {
	Page       string `json:"page"`
	LineNumber int    `json:"line_number"`
	Line       string `json:"line"`
	Reason     string `json:"reason"`
}

type WikiForgetResult struct {
	SessionID      string            `json:"session_id"`
	DryRun         bool              `json:"dry_run"`
	Applied        bool              `json:"applied"`
	AffectedFiles  []string          `json:"affected_files"`
	MatchedEntries []WikiForgetMatch `json:"matched_entries"`
	ProtectedSkips []WikiForgetSkip  `json:"protected_skips"`
	RemovedLines   int               `json:"removed_lines"`
}

func compileSessionPattern(sessionID string) (*regexp.Regexp, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, errors.New("session_id is required")
	}
	esc := regexp.QuoteMeta(sid)
	pattern := fmt.Sprintf(`(?:session[:=]\s*%s|会话[:：]\s*%s|<!--\s*session:%s\s*-->|\[session:%s\])(?:$|[^A-Za-z0-9_.-])`, esc, esc, esc, esc)
	return regexp.Compile(pattern)
}

func wikiBlockEnd(lines []string, idx int) int {
	indent := len(lines[idx]) - len(strings.TrimLeft(lines[idx], " \t"))
	j := idx + 1
	for j < len(lines) && strings.TrimSpace(lines[j]) != "" {
		if wikiZoneMarkerRE.MatchString(lines[j]) {
			break
		}
		curIndent := len(lines[j]) - len(strings.TrimLeft(lines[j], " \t"))
		if curIndent > indent {
			j++
		} else {
			break
		}
	}
	return j
}

// ForgetSessionMemory previews (dryRun=true) or deletes (dryRun=false) AI-derived wiki lines
// tagged with sessionID while skipping and reporting entries inside human-locked zones.
func ForgetSessionMemory(wikiRoot, sessionID string, dryRun bool) (*WikiForgetResult, error) {
	pat, err := compileSessionPattern(sessionID)
	if err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(wikiRoot)
	if err != nil {
		return nil, err
	}
	res := &WikiForgetResult{
		SessionID:      strings.TrimSpace(sessionID),
		DryRun:         dryRun,
		Applied:        !dryRun,
		AffectedFiles:  []string{},
		MatchedEntries: []WikiForgetMatch{},
		ProtectedSkips: []WikiForgetSkip{},
	}

	var mdFiles []string
	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".md") && !strings.HasPrefix(d.Name(), ".") {
			mdFiles = append(mdFiles, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(mdFiles)

	for _, fullPath := range mdFiles {
		rel, _ := filepath.Rel(absRoot, fullPath)
		rel = filepath.ToSlash(rel)
		rawBytes, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		original := string(rawBytes)
		humanSet, err := wikiHumanLineSet(original)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		hasTrailingNL := strings.HasSuffix(original, "\n")
		trimmed := strings.TrimSuffix(original, "\n")
		var lines []string
		if trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}

		drop := make(map[int]bool)
		fileMatched := false
		for i := 0; i < len(lines); {
			line := lines[i]
			if pat.MatchString(line) {
				end := i + 1
				if wikiBulletRE.MatchString(line) {
					end = wikiBlockEnd(lines, i)
				}
				inHuman := false
				for k := i; k < end; k++ {
					if humanSet[k] {
						inHuman = true
						break
					}
				}
				if inHuman {
					res.ProtectedSkips = append(res.ProtectedSkips, WikiForgetSkip{
						Page:       rel,
						LineNumber: i + 1,
						Line:       strings.TrimSpace(line),
						Reason:     "human_zone_protected",
					})
				} else {
					fileMatched = true
					for k := i; k < end; k++ {
						drop[k] = true
					}
					res.MatchedEntries = append(res.MatchedEntries, WikiForgetMatch{
						Page:       rel,
						LineNumber: i + 1,
						EndLine:    end,
						Line:       strings.TrimSpace(line),
						Block:      strings.Join(lines[i:end], "\n"),
					})
				}
				i = end
				continue
			}
			i++
		}

		if fileMatched {
			res.AffectedFiles = append(res.AffectedFiles, rel)
			if !dryRun {
				kept := make([]string, 0, len(lines)-len(drop))
				for i, line := range lines {
					if !drop[i] {
						kept = append(kept, line)
					}
				}
				updated := strings.Join(kept, "\n")
				if hasTrailingNL && len(kept) > 0 {
					updated += "\n"
				}
				if err := AssertHumanZonesPreserved(original, updated); err != nil {
					return nil, err
				}
				if err := atomicWriteFile(fullPath, []byte(updated), 0o644); err != nil {
					return nil, err
				}
				res.RemovedLines += len(drop)
			}
		}
	}

	return res, nil
}

type WikiPendingStatus string

const (
	WikiPendingStatusPending  WikiPendingStatus = "pending"
	WikiPendingStatusApproved WikiPendingStatus = "approved"
	WikiPendingStatusRejected WikiPendingStatus = "rejected"
)

type WikiPendingProposal struct {
	ID              string            `json:"id"`
	Page            string            `json:"page"`
	Source          string            `json:"source"`
	Summary         string            `json:"summary"`
	Status          WikiPendingStatus `json:"status"`
	BaseSHA256      string            `json:"base_sha256"`
	ProposedContent string            `json:"proposed_content"`
	DiffPreview     string            `json:"diff_preview"`
	CreatedAt       string            `json:"created_at"`
	DecidedAt       string            `json:"decided_at,omitempty"`
	DecisionNote    string            `json:"decision_note,omitempty"`
}

type WikiPendingEnqueueInput struct {
	Page            string `json:"page"`
	Source          string `json:"source"`
	Summary         string `json:"summary"`
	ProposedContent string `json:"proposed_content"`
}

func safeWikiPagePath(wikiRoot, page string) (string, string, error) {
	clean := strings.TrimSpace(strings.TrimLeft(page, "/"))
	clean = filepath.ToSlash(filepath.Clean(clean))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") || !strings.HasSuffix(clean, ".md") {
		return "", "", fmt.Errorf("invalid wiki page path: %q", page)
	}
	absRoot, err := filepath.Abs(wikiRoot)
	if err != nil {
		return "", "", err
	}
	target := filepath.Join(absRoot, filepath.FromSlash(clean))
	rel, err := filepath.Rel(absRoot, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", "", fmt.Errorf("wiki page escapes root: %q", page)
	}
	return clean, target, nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randomProposalID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "wp-" + hex.EncodeToString(b[:])
}

func buildSimpleDiffPreview(before, after string) string {
	oldLines := strings.Split(before, "\n")
	newLines := strings.Split(after, "\n")
	oldSet := make(map[string]int, len(oldLines))
	for _, l := range oldLines {
		oldSet[l]++
	}
	newSet := make(map[string]int, len(newLines))
	for _, l := range newLines {
		newSet[l]++
	}
	var out []string
	for _, l := range oldLines {
		if newSet[l] > 0 {
			newSet[l]--
			continue
		}
		out = append(out, "- "+l)
	}
	for _, l := range newLines {
		if oldSet[l] > 0 {
			oldSet[l]--
			continue
		}
		out = append(out, "+ "+l)
	}
	if len(out) > 80 {
		out = append(out[:80], "... (truncated)")
	}
	return strings.Join(out, "\n")
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	tmp := path + "." + hex.EncodeToString(b[:]) + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func wikiPendingDir(wikiRoot string) string {
	return filepath.Join(wikiRoot, wikiPendingDirName)
}

func EnqueueWikiPending(wikiRoot string, in WikiPendingEnqueueInput) (*WikiPendingProposal, error) {
	rel, target, err := safeWikiPagePath(wikiRoot, in.Page)
	if err != nil {
		return nil, err
	}
	var current string
	var baseHash string
	if raw, readErr := os.ReadFile(target); readErr == nil {
		current = string(raw)
		baseHash = sha256Hex(current)
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	if err := AssertHumanZonesPreserved(current, in.ProposedContent); err != nil {
		return nil, err
	}

	item := &WikiPendingProposal{
		ID:              randomProposalID(),
		Page:            rel,
		Source:          nonEmpty(strings.TrimSpace(in.Source), "background"),
		Summary:         nonEmpty(strings.TrimSpace(in.Summary), "Update "+rel),
		Status:          WikiPendingStatusPending,
		BaseSHA256:      baseHash,
		ProposedContent: in.ProposedContent,
		DiffPreview:     buildSimpleDiffPreview(current, in.ProposedContent),
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return nil, err
	}
	pfile := filepath.Join(wikiPendingDir(wikiRoot), item.ID+".json")
	if err := atomicWriteFile(pfile, append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	return item, nil
}

func ListWikiPending(wikiRoot string, statusFilter string) ([]WikiPendingProposal, error) {
	pdir := wikiPendingDir(wikiRoot)
	entries, err := os.ReadDir(pdir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []WikiPendingProposal{}, nil
		}
		return nil, err
	}
	filter := strings.TrimSpace(statusFilter)
	out := make([]WikiPendingProposal, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(pdir, e.Name()))
		if err != nil {
			continue
		}
		var item WikiPendingProposal
		if err := json.Unmarshal(raw, &item); err != nil {
			continue
		}
		if filter != "" && filter != "all" && string(item.Status) != filter {
			continue
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

func validateProposalID(id string) (string, error) {
	clean := strings.TrimSpace(id)
	if clean == "" || strings.ContainsAny(clean, `/\..`) {
		return "", fmt.Errorf("invalid proposal id: %q", id)
	}
	return clean, nil
}

func ApproveWikiPending(wikiRoot, id, note string) (*WikiPendingProposal, error) {
	cleanID, err := validateProposalID(id)
	if err != nil {
		return nil, err
	}
	pfile := filepath.Join(wikiPendingDir(wikiRoot), cleanID+".json")
	raw, err := os.ReadFile(pfile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrWikiPendingNotFound
		}
		return nil, err
	}
	var item WikiPendingProposal
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	if item.Status != WikiPendingStatusPending {
		return nil, fmt.Errorf("proposal %s is already %s", cleanID, item.Status)
	}
	_, target, err := safeWikiPagePath(wikiRoot, item.Page)
	if err != nil {
		return nil, err
	}
	var current string
	var currentHash string
	if diskBytes, readErr := os.ReadFile(target); readErr == nil {
		current = string(diskBytes)
		currentHash = sha256Hex(current)
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	if currentHash != item.BaseSHA256 {
		return nil, fmt.Errorf("%w: %s", ErrWikiPendingConflict, item.Page)
	}
	if err := AssertHumanZonesPreserved(current, item.ProposedContent); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(target, []byte(item.ProposedContent), 0o644); err != nil {
		return nil, err
	}
	item.Status = WikiPendingStatusApproved
	item.DecidedAt = time.Now().UTC().Format(time.RFC3339)
	item.DecisionNote = strings.TrimSpace(note)
	updated, err := json.MarshalIndent(&item, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := atomicWriteFile(pfile, append(updated, '\n'), 0o644); err != nil {
		return nil, err
	}
	return &item, nil
}

func RejectWikiPending(wikiRoot, id, note string) (*WikiPendingProposal, error) {
	cleanID, err := validateProposalID(id)
	if err != nil {
		return nil, err
	}
	pfile := filepath.Join(wikiPendingDir(wikiRoot), cleanID+".json")
	raw, err := os.ReadFile(pfile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrWikiPendingNotFound
		}
		return nil, err
	}
	var item WikiPendingProposal
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, err
	}
	if item.Status != WikiPendingStatusPending {
		return nil, fmt.Errorf("proposal %s is already %s", cleanID, item.Status)
	}
	item.Status = WikiPendingStatusRejected
	item.DecidedAt = time.Now().UTC().Format(time.RFC3339)
	item.DecisionNote = strings.TrimSpace(note)
	updated, err := json.MarshalIndent(&item, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := atomicWriteFile(pfile, append(updated, '\n'), 0o644); err != nil {
		return nil, err
	}
	return &item, nil
}
