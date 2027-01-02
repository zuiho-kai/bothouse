package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ReviewNote represents an inline comment pinned to a specific diff line.
type ReviewNote struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Side      string `json:"side"` // "add", "del", "context"
	Snippet   string `json:"snippet,omitempty"`
	Body      string `json:"body"`
	Author    string `json:"author,omitempty"`
	Status    string `json:"status"` // "pinned" or "resolved"
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// ReviewDispatchPacket is the batched review payload sent to an author or rework model.
type ReviewDispatchPacket struct {
	ID          string       `json:"id"`
	Project     string       `json:"project"`
	TargetRole  string       `json:"target_role"`
	TargetModel string       `json:"target_model"`
	Notes       []ReviewNote `json:"notes"`
	Prompt      string       `json:"prompt"`
	SentAt      string       `json:"sent_at"`
}

// ReviewCheckGate models a single gate inside the Checks Merge Gate card.
type ReviewCheckGate struct {
	Key     string `json:"key"` // cross_model_review, test_run, unresolved_notes, diff_size
	Label   string `json:"label"`
	Status  string `json:"status"` // pass, warn, fail, pending
	Blocker bool   `json:"blocker"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
}

// ReviewChecksRecord stores the latest author/reviewer model verdict and test run evidence.
type ReviewChecksRecord struct {
	AuthorModel     string `json:"author_model,omitempty"`
	ReviewerModel   string `json:"reviewer_model,omitempty"`
	ReviewVerdict   string `json:"review_verdict,omitempty"` // approved, changes_requested, pending
	ReviewSummary   string `json:"review_summary,omitempty"`
	TestStatus      string `json:"test_status,omitempty"` // passed, failed, pending
	TestCommand     string `json:"test_command,omitempty"`
	TestSummary     string `json:"test_summary,omitempty"`
	MaxLinesBlocker int    `json:"max_lines_blocker,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// ReviewChecksResult is the evaluated merge gate response.
type ReviewChecksResult struct {
	ReadyToMerge bool               `json:"ready_to_merge"`
	Blockers     []string           `json:"blockers"`
	Gates        []ReviewCheckGate  `json:"gates"`
	Record       ReviewChecksRecord `json:"record"`
	FilesChanged int                `json:"files_changed"`
	Additions    int                `json:"additions"`
	Deletions    int                `json:"deletions"`
}

// ReviewDiffLine represents a single line inside a unified diff hunk.
type ReviewDiffLine struct {
	Type    string `json:"type"` // "hunk", "context", "add", "del"
	OldLine int    `json:"old_line,omitempty"`
	NewLine int    `json:"new_line,omitempty"`
	Content string `json:"content"`
}

// ReviewDiffFile represents one modified or added file in the diff view.
type ReviewDiffFile struct {
	Path      string           `json:"path"`
	Status    string           `json:"status"` // "modified", "added", "deleted"
	Additions int              `json:"additions"`
	Deletions int              `json:"deletions"`
	Lines     []ReviewDiffLine `json:"lines"`
}

type reviewStoreState struct {
	Notes      []ReviewNote           `json:"notes"`
	Checks     ReviewChecksRecord     `json:"checks"`
	Dispatches []ReviewDispatchPacket `json:"dispatches,omitempty"`
}

const defaultDiffSizeBlockerLines = 1500

func (m *ManagementServer) registerReviewRoutes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc(prefix+"/review/diff", m.wrap(m.handleReviewDiff))
	mux.HandleFunc(prefix+"/review/notes", m.wrap(m.handleReviewNotes))
	mux.HandleFunc(prefix+"/review/notes/send", m.wrap(m.handleReviewNotesSend))
	mux.HandleFunc(prefix+"/review/checks", m.wrap(m.handleReviewChecks))
	mux.HandleFunc(prefix+"/review/checkpoints", m.wrap(m.handleReviewCheckpoints))
	mux.HandleFunc(prefix+"/review/checkpoints/rollback", m.wrap(m.handleReviewCheckpointRollback))
	mux.HandleFunc(prefix+"/review/escape", m.wrap(m.handleReviewEscape))
}

func (m *ManagementServer) resolveReviewTarget(project, repoParam string) (projName, repoDir, dataDir string, err error) {
	m.mu.RLock()
	var eng *Engine
	if project != "" {
		eng = m.engines[project]
	} else {
		for _, e := range m.engines {
			if e != nil && e.baseWorkDir != "" {
				eng = e
				break
			}
		}
	}
	m.mu.RUnlock()

	if eng != nil {
		projName = eng.name
		repoDir = eng.baseWorkDir
		dataDir = eng.dataDir
	}
	if repoParam != "" && repoDir == "" {
		repoDir = repoParam
	}
	if projName == "" {
		projName = project
	}
	if repoDir == "" {
		return "", "", "", fmt.Errorf("no workspace repository found for project %q", project)
	}
	if dataDir == "" {
		dataDir = filepath.Join(repoDir, ".bothouse-review")
	}
	return projName, repoDir, dataDir, nil
}

func reviewStorePath(dataDir, project, repoDir string) string {
	sum := sha256.Sum256([]byte(project + "\x00" + filepath.Clean(repoDir)))
	return filepath.Join(dataDir, "reviews", hex.EncodeToString(sum[:8])+".json")
}

func loadReviewState(path string) reviewStoreState {
	var st reviewStoreState
	raw, err := os.ReadFile(path)
	if err != nil {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	return st
}

func saveReviewState(path string, st reviewStoreState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func newReviewID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func collectRepoDiff(repoDir, baseRef string) (branch, head string, files []ReviewDiffFile, additions, deletions int, err error) {
	topLevel, _, err := resolveGitDirs(repoDir)
	if err != nil {
		return "", "", nil, 0, 0, err
	}
	if out, e := runGitCmd(topLevel, nil, "rev-parse", "--abbrev-ref", "HEAD"); e == nil {
		branch = strings.TrimSpace(out)
	}
	if out, e := runGitCmd(topLevel, nil, "rev-parse", "--short", "HEAD"); e == nil {
		head = strings.TrimSpace(out)
	}

	diffArgs := []string{"diff", "--no-color", "--unified=3"}
	baseRef = strings.TrimSpace(baseRef)
	if strings.HasPrefix(baseRef, "-") {
		return "", "", nil, 0, 0, fmt.Errorf("invalid base ref")
	}
	if baseRef != "" {
		diffArgs = append(diffArgs, baseRef)
	} else {
		diffArgs = append(diffArgs, "HEAD")
	}
	diffOut, diffErr := runGitCmd(topLevel, nil, diffArgs...)
	if diffErr != nil {
		// Repository without HEAD commit yet: fall back to plain working tree diff.
		diffOut, _ = runGitCmd(topLevel, nil, "diff", "--no-color", "--unified=3")
	}
	files = parseUnifiedDiff(diffOut)

	// Include untracked non-ignored files as added files so reviews don't miss new files.
	untrackedOut, _ := runGitCmd(topLevel, nil, "ls-files", "--others", "--exclude-standard")
	existing := map[string]bool{}
	for _, f := range files {
		existing[f.Path] = true
	}
	for _, rel := range strings.Split(strings.TrimSpace(untrackedOut), "\n") {
		rel = strings.TrimSpace(rel)
		if rel == "" || existing[rel] {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(topLevel, filepath.FromSlash(rel)))
		if readErr != nil || len(raw) > 256*1024 {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		var diffLines []ReviewDiffLine
		diffLines = append(diffLines, ReviewDiffLine{Type: "hunk", Content: fmt.Sprintf("@@ -0,0 +1,%d @@ (new file)", len(lines))})
		for idx, l := range lines {
			diffLines = append(diffLines, ReviewDiffLine{Type: "add", NewLine: idx + 1, Content: l})
		}
		files = append(files, ReviewDiffFile{
			Path:      rel,
			Status:    "added",
			Additions: len(lines),
			Lines:     diffLines,
		})
	}

	for _, f := range files {
		additions += f.Additions
		deletions += f.Deletions
	}
	return branch, head, files, additions, deletions, nil
}

func parseUnifiedDiff(raw string) []ReviewDiffFile {
	var files []ReviewDiffFile
	var cur *ReviewDiffFile
	oldLine, newLine := 0, 0

	flush := func() {
		if cur != nil {
			files = append(files, *cur)
			cur = nil
		}
	}

	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			parts := strings.Fields(line)
			path := ""
			if len(parts) >= 4 {
				path = strings.TrimPrefix(parts[3], "b/")
			}
			cur = &ReviewDiffFile{Path: path, Status: "modified"}
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(line, "new file mode") {
			cur.Status = "added"
			continue
		}
		if strings.HasPrefix(line, "deleted file mode") {
			cur.Status = "deleted"
			continue
		}
		if strings.HasPrefix(line, "+++ b/") {
			cur.Path = strings.TrimPrefix(line, "+++ b/")
			continue
		}
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "+++ /dev/null") {
			continue
		}
		if strings.HasPrefix(line, "@@ ") {
			oldLine, newLine = parseHunkHeader(line)
			cur.Lines = append(cur.Lines, ReviewDiffLine{Type: "hunk", Content: line})
			continue
		}
		if strings.HasPrefix(line, "+") {
			cur.Additions++
			cur.Lines = append(cur.Lines, ReviewDiffLine{Type: "add", NewLine: newLine, Content: line[1:]})
			newLine++
		} else if strings.HasPrefix(line, "-") {
			cur.Deletions++
			cur.Lines = append(cur.Lines, ReviewDiffLine{Type: "del", OldLine: oldLine, Content: line[1:]})
			oldLine++
		} else if strings.HasPrefix(line, " ") {
			cur.Lines = append(cur.Lines, ReviewDiffLine{Type: "context", OldLine: oldLine, NewLine: newLine, Content: line[1:]})
			oldLine++
			newLine++
		}
	}
	flush()
	return files
}

func parseHunkHeader(line string) (oldStart, newStart int) {
	// Format: @@ -a,b +c,d @@
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return 1, 1
	}
	parsePart := func(s string) int {
		s = strings.TrimLeft(s, "+-")
		if comma := strings.IndexByte(s, ','); comma >= 0 {
			s = s[:comma]
		}
		v, err := strconv.Atoi(s)
		if err != nil || v <= 0 {
			return 1
		}
		return v
	}
	return parsePart(fields[1]), parsePart(fields[2])
}

func evaluateReviewChecks(st reviewStoreState, filesCount, additions, deletions int) ReviewChecksResult {
	rec := st.Checks
	maxLines := rec.MaxLinesBlocker
	if maxLines <= 0 {
		maxLines = defaultDiffSizeBlockerLines
	}

	// Gate 1: Cross-model review verdict (must be approved by a distinct model).
	reviewGate := ReviewCheckGate{
		Key:   "cross_model_review",
		Label: "Cross-Model Review",
	}
	author := strings.TrimSpace(rec.AuthorModel)
	reviewer := strings.TrimSpace(rec.ReviewerModel)
	verdict := strings.ToLower(strings.TrimSpace(rec.ReviewVerdict))
	switch {
	case verdict == "approved" && reviewer != "" && !strings.EqualFold(author, reviewer):
		reviewGate.Status = "pass"
		reviewGate.Summary = fmt.Sprintf("Approved by %s (author: %s)", reviewer, nonEmpty(author, "unknown"))
	case verdict == "approved" && reviewer != "" && strings.EqualFold(author, reviewer):
		reviewGate.Status = "fail"
		reviewGate.Blocker = true
		reviewGate.Summary = "Same-model self-review rejected"
		reviewGate.Detail = fmt.Sprintf("reviewer (%s) matches author (%s)", reviewer, author)
	case verdict == "changes_requested":
		reviewGate.Status = "fail"
		reviewGate.Blocker = true
		reviewGate.Summary = "Changes requested by reviewer"
		reviewGate.Detail = rec.ReviewSummary
	default:
		reviewGate.Status = "pending"
		reviewGate.Blocker = true
		reviewGate.Summary = "Awaiting cross-model review verdict"
	}

	// Gate 2: Test execution result.
	testGate := ReviewCheckGate{
		Key:   "test_run",
		Label: "Test Run",
	}
	switch strings.ToLower(strings.TrimSpace(rec.TestStatus)) {
	case "passed":
		testGate.Status = "pass"
		testGate.Summary = "Tests passed"
		testGate.Detail = nonEmpty(rec.TestSummary, rec.TestCommand)
	case "failed":
		testGate.Status = "fail"
		testGate.Blocker = true
		testGate.Summary = "Test suite failed"
		testGate.Detail = nonEmpty(rec.TestSummary, rec.TestCommand)
	default:
		testGate.Status = "pending"
		testGate.Blocker = true
		testGate.Summary = "No verified test run recorded"
	}

	// Gate 3: Unresolved inline notes count.
	unresolved := 0
	for _, n := range st.Notes {
		if n.Status != "resolved" {
			unresolved++
		}
	}
	notesGate := ReviewCheckGate{
		Key:   "unresolved_notes",
		Label: "Unresolved Notes",
	}
	if unresolved == 0 {
		notesGate.Status = "pass"
		notesGate.Summary = "0 unresolved notes"
	} else {
		notesGate.Status = "fail"
		notesGate.Blocker = true
		notesGate.Summary = fmt.Sprintf("%d unresolved pinned note(s)", unresolved)
	}

	// Gate 4: Diff size budget.
	totalLines := additions + deletions
	sizeGate := ReviewCheckGate{
		Key:     "diff_size",
		Label:   "Diff Size",
		Summary: fmt.Sprintf("%d files (+%d / -%d)", filesCount, additions, deletions),
	}
	if totalLines > maxLines {
		sizeGate.Status = "fail"
		sizeGate.Blocker = true
		sizeGate.Detail = fmt.Sprintf("exceeds %d-line review limit; consider splitting PR", maxLines)
	} else if totalLines > maxLines*2/3 {
		sizeGate.Status = "warn"
		sizeGate.Detail = fmt.Sprintf("approaching %d-line review limit", maxLines)
	} else {
		sizeGate.Status = "pass"
	}

	gates := []ReviewCheckGate{reviewGate, testGate, notesGate, sizeGate}
	var blockers []string
	for _, g := range gates {
		if g.Blocker {
			blockers = append(blockers, g.Label+": "+g.Summary)
		}
	}

	return ReviewChecksResult{
		ReadyToMerge: len(blockers) == 0,
		Blockers:     blockers,
		Gates:        gates,
		Record:       rec,
		FilesChanged: filesCount,
		Additions:    additions,
		Deletions:    deletions,
	}
}

func formatBatchNotesPrompt(project, targetRole, targetModel string, notes []ReviewNote) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Batched review feedback for project %q (%d pinned note(s))", project, len(notes))
	if targetModel != "" {
		fmt.Fprintf(&b, " [target: %s / %s]", nonEmpty(targetRole, "author"), targetModel)
	}
	b.WriteString(":\n\n")
	for i, n := range notes {
		fmt.Fprintf(&b, "%d. %s:%d (%s)", i+1, n.File, n.Line, nonEmpty(n.Side, "add"))
		if n.Author != "" {
			fmt.Fprintf(&b, " by %s", n.Author)
		}
		fmt.Fprintf(&b, "\n   Note: %s\n", strings.TrimSpace(n.Body))
		if strings.TrimSpace(n.Snippet) != "" {
			fmt.Fprintf(&b, "   Code: %s\n", strings.TrimSpace(n.Snippet))
		}
	}
	b.WriteString("\nAddress all pinned notes in one pass and verify with tests before replying.")
	return b.String()
}

func (m *ManagementServer) handleReviewDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	project, repoDir, dataDir, err := m.resolveReviewTarget(r.URL.Query().Get("project"), r.URL.Query().Get("repo"))
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	baseRef := r.URL.Query().Get("base")
	branch, head, files, additions, deletions, err := collectRepoDiff(repoDir, baseRef)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	m.reviewMu.Lock()
	st := loadReviewState(reviewStorePath(dataDir, project, repoDir))
	m.reviewMu.Unlock()

	checkpoints, _ := ListGitCheckpoints(repoDir, r.URL.Query().Get("session"))
	if checkpoints == nil {
		checkpoints = []GitCheckpoint{}
	}
	notes := st.Notes
	if notes == nil {
		notes = []ReviewNote{}
	}
	if files == nil {
		files = []ReviewDiffFile{}
	}
	checks := evaluateReviewChecks(st, len(files), additions, deletions)

	mgmtJSON(w, http.StatusOK, map[string]any{
		"project":     project,
		"repo_dir":    repoDir,
		"branch":      branch,
		"head":        head,
		"files":       files,
		"additions":   additions,
		"deletions":   deletions,
		"notes":       notes,
		"checks":      checks,
		"checkpoints": checkpoints,
		"dispatches":  st.Dispatches,
	})
}

func (m *ManagementServer) handleReviewNotes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		project, repoDir, dataDir, err := m.resolveReviewTarget(r.URL.Query().Get("project"), r.URL.Query().Get("repo"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		m.reviewMu.Lock()
		st := loadReviewState(reviewStorePath(dataDir, project, repoDir))
		m.reviewMu.Unlock()
		if st.Notes == nil {
			st.Notes = []ReviewNote{}
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"notes": st.Notes})

	case http.MethodPost:
		var req struct {
			Project string `json:"project"`
			Repo    string `json:"repo"`
			File    string `json:"file"`
			Line    int    `json:"line"`
			Side    string `json:"side"`
			Snippet string `json:"snippet"`
			Body    string `json:"body"`
			Author  string `json:"author"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if strings.TrimSpace(req.File) == "" || req.Line <= 0 || strings.TrimSpace(req.Body) == "" {
			mgmtError(w, http.StatusBadRequest, "file, positive line, and body are required")
			return
		}
		project, repoDir, dataDir, err := m.resolveReviewTarget(req.Project, req.Repo)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		now := time.Now().UTC().Format(time.RFC3339)
		note := ReviewNote{
			ID:        newReviewID("note"),
			File:      filepath.ToSlash(strings.TrimSpace(req.File)),
			Line:      req.Line,
			Side:      nonEmpty(strings.TrimSpace(req.Side), "add"),
			Snippet:   req.Snippet,
			Body:      strings.TrimSpace(req.Body),
			Author:    strings.TrimSpace(req.Author),
			Status:    "pinned",
			CreatedAt: now,
			UpdatedAt: now,
		}
		path := reviewStorePath(dataDir, project, repoDir)
		m.reviewMu.Lock()
		st := loadReviewState(path)
		st.Notes = append(st.Notes, note)
		err = saveReviewState(path, st)
		m.reviewMu.Unlock()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, note)

	case http.MethodPatch:
		var req struct {
			Project string  `json:"project"`
			Repo    string  `json:"repo"`
			ID      string  `json:"id"`
			Body    *string `json:"body"`
			Status  *string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if strings.TrimSpace(req.ID) == "" {
			mgmtError(w, http.StatusBadRequest, "id is required")
			return
		}
		project, repoDir, dataDir, err := m.resolveReviewTarget(req.Project, req.Repo)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		path := reviewStorePath(dataDir, project, repoDir)
		m.reviewMu.Lock()
		st := loadReviewState(path)
		var updated *ReviewNote
		for i := range st.Notes {
			if st.Notes[i].ID == req.ID {
				if req.Body != nil && strings.TrimSpace(*req.Body) != "" {
					st.Notes[i].Body = strings.TrimSpace(*req.Body)
				}
				if req.Status != nil {
					s := strings.TrimSpace(*req.Status)
					if s != "pinned" && s != "resolved" {
						m.reviewMu.Unlock()
						mgmtError(w, http.StatusBadRequest, "status must be pinned or resolved")
						return
					}
					st.Notes[i].Status = s
				}
				st.Notes[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				n := st.Notes[i]
				updated = &n
				break
			}
		}
		if updated == nil {
			m.reviewMu.Unlock()
			mgmtError(w, http.StatusNotFound, "note not found")
			return
		}
		err = saveReviewState(path, st)
		m.reviewMu.Unlock()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, updated)

	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		projectParam := r.URL.Query().Get("project")
		repoParam := r.URL.Query().Get("repo")
		if id == "" {
			var req struct {
				Project string `json:"project"`
				Repo    string `json:"repo"`
				ID      string `json:"id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			id = strings.TrimSpace(req.ID)
			if projectParam == "" {
				projectParam = req.Project
			}
			if repoParam == "" {
				repoParam = req.Repo
			}
		}
		if id == "" {
			mgmtError(w, http.StatusBadRequest, "id is required")
			return
		}
		project, repoDir, dataDir, err := m.resolveReviewTarget(projectParam, repoParam)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		path := reviewStorePath(dataDir, project, repoDir)
		m.reviewMu.Lock()
		st := loadReviewState(path)
		kept := make([]ReviewNote, 0, len(st.Notes))
		removed := false
		for _, n := range st.Notes {
			if n.ID == id {
				removed = true
				continue
			}
			kept = append(kept, n)
		}
		if !removed {
			m.reviewMu.Unlock()
			mgmtError(w, http.StatusNotFound, "note not found")
			return
		}
		st.Notes = kept
		err = saveReviewState(path, st)
		m.reviewMu.Unlock()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"deleted": id})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET, POST, PATCH, or DELETE only")
	}
}

func (m *ManagementServer) deliverReviewNotes(pkt ReviewDispatchPacket) error {
	m.mu.RLock()
	eng := m.engines[pkt.Project]
	m.mu.RUnlock()
	if eng == nil {
		return fmt.Errorf("no running engine for project %q", pkt.Project)
	}
	if eng.agent == nil {
		return fmt.Errorf("engine %q cannot receive review notes", pkt.Project)
	}
	prompt := pkt.Prompt
	project := pkt.Project
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if _, err := eng.HandleRelay(ctx, "review", "relay:review:notes", prompt); err != nil {
			slog.Warn("review notes delivery failed", "project", project, "error", err)
		}
	}()
	return nil
}

func (m *ManagementServer) handleReviewNotesSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Project     string   `json:"project"`
		Repo        string   `json:"repo"`
		NoteIDs     []string `json:"note_ids"`
		TargetRole  string   `json:"target_role"` // author, reviewer, rework
		TargetModel string   `json:"target_model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	project, repoDir, dataDir, err := m.resolveReviewTarget(req.Project, req.Repo)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	wantIDs := map[string]bool{}
	for _, id := range req.NoteIDs {
		wantIDs[id] = true
	}

	path := reviewStorePath(dataDir, project, repoDir)
	m.reviewMu.Lock()
	st := loadReviewState(path)
	var batch []ReviewNote
	for _, n := range st.Notes {
		if n.Status == "resolved" {
			continue
		}
		if len(wantIDs) > 0 && !wantIDs[n.ID] {
			continue
		}
		batch = append(batch, n)
	}
	if len(batch) == 0 {
		m.reviewMu.Unlock()
		mgmtError(w, http.StatusBadRequest, "no unresolved pinned notes to send")
		return
	}
	pkt := ReviewDispatchPacket{
		ID:          newReviewID("batch"),
		Project:     project,
		TargetRole:  nonEmpty(strings.TrimSpace(req.TargetRole), "author"),
		TargetModel: strings.TrimSpace(req.TargetModel),
		Notes:       batch,
		Prompt:      formatBatchNotesPrompt(project, req.TargetRole, req.TargetModel, batch),
		SentAt:      time.Now().UTC().Format(time.RFC3339),
	}
	dispatchFn := m.reviewDispatch
	m.reviewMu.Unlock()

	if dispatchFn == nil {
		mgmtError(w, http.StatusServiceUnavailable, "review dispatch is not configured")
		return
	}
	if err := dispatchFn(pkt); err != nil {
		mgmtError(w, http.StatusBadGateway, fmt.Sprintf("dispatch failed: %v", err))
		return
	}

	m.reviewMu.Lock()
	st = loadReviewState(path)
	st.Dispatches = append(st.Dispatches, pkt)
	if len(st.Dispatches) > 20 {
		st.Dispatches = st.Dispatches[len(st.Dispatches)-20:]
	}
	err = saveReviewState(path, st)
	m.reviewMu.Unlock()
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}

	mgmtJSON(w, http.StatusOK, pkt)
}

func (m *ManagementServer) handleReviewChecks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		project, repoDir, dataDir, err := m.resolveReviewTarget(r.URL.Query().Get("project"), r.URL.Query().Get("repo"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		_, _, files, adds, dels, err := collectRepoDiff(repoDir, r.URL.Query().Get("base"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		m.reviewMu.Lock()
		st := loadReviewState(reviewStorePath(dataDir, project, repoDir))
		m.reviewMu.Unlock()
		mgmtJSON(w, http.StatusOK, evaluateReviewChecks(st, len(files), adds, dels))

	case http.MethodPost:
		var req struct {
			Project         string `json:"project"`
			Repo            string `json:"repo"`
			Base            string `json:"base"`
			AuthorModel     string `json:"author_model"`
			ReviewerModel   string `json:"reviewer_model"`
			ReviewVerdict   string `json:"review_verdict"`
			ReviewSummary   string `json:"review_summary"`
			TestStatus      string `json:"test_status"`
			TestCommand     string `json:"test_command"`
			TestSummary     string `json:"test_summary"`
			MaxLinesBlocker int    `json:"max_lines_blocker"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		project, repoDir, dataDir, err := m.resolveReviewTarget(req.Project, req.Repo)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		_, _, files, adds, dels, err := collectRepoDiff(repoDir, req.Base)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		path := reviewStorePath(dataDir, project, repoDir)
		m.reviewMu.Lock()
		st := loadReviewState(path)
		if req.AuthorModel != "" {
			st.Checks.AuthorModel = strings.TrimSpace(req.AuthorModel)
		}
		if req.ReviewerModel != "" {
			st.Checks.ReviewerModel = strings.TrimSpace(req.ReviewerModel)
		}
		if req.ReviewVerdict != "" {
			st.Checks.ReviewVerdict = strings.TrimSpace(req.ReviewVerdict)
		}
		if req.ReviewSummary != "" {
			st.Checks.ReviewSummary = strings.TrimSpace(req.ReviewSummary)
		}
		if req.TestStatus != "" {
			st.Checks.TestStatus = strings.TrimSpace(req.TestStatus)
		}
		if req.TestCommand != "" {
			st.Checks.TestCommand = strings.TrimSpace(req.TestCommand)
		}
		if req.TestSummary != "" {
			st.Checks.TestSummary = strings.TrimSpace(req.TestSummary)
		}
		if req.MaxLinesBlocker > 0 {
			st.Checks.MaxLinesBlocker = req.MaxLinesBlocker
		}
		st.Checks.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		err = saveReviewState(path, st)
		m.reviewMu.Unlock()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, evaluateReviewChecks(st, len(files), adds, dels))

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) handleReviewCheckpoints(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		_, repoDir, _, err := m.resolveReviewTarget(r.URL.Query().Get("project"), r.URL.Query().Get("repo"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		list, err := ListGitCheckpoints(repoDir, r.URL.Query().Get("session"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		if list == nil {
			list = []GitCheckpoint{}
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"checkpoints": list})

	case http.MethodPost:
		var req struct {
			Project    string `json:"project"`
			Repo       string `json:"repo"`
			SessionKey string `json:"session_key"`
			TurnID     string `json:"turn_id"`
			Label      string `json:"label"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		project, repoDir, _, err := m.resolveReviewTarget(req.Project, req.Repo)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		cp, err := CreateGitCheckpoint(repoDir, GitCheckpointOptions{
			SessionKey: req.SessionKey,
			Project:    project,
			TurnID:     req.TurnID,
			Label:      req.Label,
		})
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, cp)

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) handleReviewCheckpointRollback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Project    string `json:"project"`
		Repo       string `json:"repo"`
		Ref        string `json:"ref"`
		SessionKey string `json:"session_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	_, repoDir, _, err := m.resolveReviewTarget(req.Project, req.Repo)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := RollbackGitCheckpoint(repoDir, req.Ref, req.SessionKey)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, res)
}

func (m *ManagementServer) handleReviewEscape(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req struct {
		Project string `json:"project"`
		Repo    string `json:"repo"`
		Editor  string `json:"editor"` // vscode, cursor, zed
		File    string `json:"file"`
		Line    int    `json:"line"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	project, repoDir, _, err := m.resolveReviewTarget(req.Project, req.Repo)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	targetPath := absRepo
	if strings.TrimSpace(req.File) != "" {
		cleaned := filepath.Clean(filepath.FromSlash(strings.TrimSpace(req.File)))
		if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			mgmtError(w, http.StatusBadRequest, "file path must stay inside repository")
			return
		}
		joined := filepath.Join(absRepo, cleaned)
		if joined != absRepo && !strings.HasPrefix(joined, absRepo+string(filepath.Separator)) {
			mgmtError(w, http.StatusBadRequest, "file path escapes repository")
			return
		}
		targetPath = joined
	}

	scheme := "vscode"
	switch strings.ToLower(strings.TrimSpace(req.Editor)) {
	case "cursor":
		scheme = "cursor"
	case "zed":
		scheme = "zed"
	case "", "vscode":
		scheme = "vscode"
	default:
		mgmtError(w, http.StatusBadRequest, "unsupported editor; expected vscode, cursor, or zed")
		return
	}

	uri := fmt.Sprintf("%s://file/%s", scheme, strings.TrimPrefix(filepath.ToSlash(targetPath), "/"))
	if req.Line > 0 && targetPath != absRepo {
		uri += fmt.Sprintf(":%d", req.Line)
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"editor":         scheme,
		"ide_uri":        uri,
		"path":           targetPath,
		"terminal_route": "/sessions/" + project,
		"terminal_cmd":   fmt.Sprintf("cd %q", absRepo),
	})
}
