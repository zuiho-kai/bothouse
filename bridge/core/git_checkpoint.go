package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// GitCheckpointRefPrefix is the private Git ref namespace used for turn-level
// worktree snapshots. Because it lives outside refs/heads and refs/tags, it
// never alters branch history or default git push behavior.
const GitCheckpointRefPrefix = "refs/bothouse/checkpoints/"

// ErrNotGitRepository is returned when checkpoint operations target a non-git directory.
var ErrNotGitRepository = errors.New("directory is not a git repository")

// GitCheckpointOptions describes metadata for a turn-level checkpoint.
type GitCheckpointOptions struct {
	SessionKey string
	Project    string
	TurnID     string
	Label      string
}

// GitCheckpoint represents a stored turn-level snapshot ref.
type GitCheckpoint struct {
	Ref        string `json:"ref"`
	Commit     string `json:"commit"`
	BaseCommit string `json:"base_commit,omitempty"`
	SessionKey string `json:"session_key,omitempty"`
	Project    string `json:"project,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	Label      string `json:"label,omitempty"`
	CreatedAt  string `json:"created_at"`
	FilesCount int    `json:"files_count"`
}

// GitCheckpointRollbackResult summarizes a rollback to a checkpoint ref.
type GitCheckpointRollbackResult struct {
	TargetRef        string         `json:"target_ref"`
	RestoredFiles    int            `json:"restored_files"`
	RemovedFiles     []string       `json:"removed_files,omitempty"`
	SafetyCheckpoint *GitCheckpoint `json:"safety_checkpoint,omitempty"`
}

type gitCheckpointMeta struct {
	Version    int    `json:"v"`
	SessionKey string `json:"session_key,omitempty"`
	Project    string `json:"project,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	Label      string `json:"label,omitempty"`
	BaseCommit string `json:"base_commit,omitempty"`
	CreatedAt  string `json:"created_at"`
	FilesCount int    `json:"files_count"`
}

var checkpointSlugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func checkpointScopeSlug(sessionKey string) string {
	s := strings.TrimSpace(sessionKey)
	if s == "" {
		return "default"
	}
	sum := sha256.Sum256([]byte(s))
	shortHash := hex.EncodeToString(sum[:6])
	clean := strings.Trim(checkpointSlugRe.ReplaceAllString(s, "-"), "-.")
	if len(clean) > 28 {
		clean = clean[:28]
	}
	if clean == "" {
		return shortHash
	}
	return clean + "-" + shortHash
}

func sanitizeTurnSlug(turnID string) string {
	clean := strings.Trim(checkpointSlugRe.ReplaceAllString(strings.TrimSpace(turnID), "-"), "-.")
	if len(clean) > 32 {
		clean = clean[:32]
	}
	return clean
}

func resolveGitDirs(dir string) (topLevel, gitDir string, err error) {
	if strings.TrimSpace(dir) == "" {
		return "", "", ErrNotGitRepository
	}
	topOut, err := runGitCmd(dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", ErrNotGitRepository
	}
	topLevel = strings.TrimSpace(topOut)
	gdOut, err := runGitCmd(topLevel, nil, "rev-parse", "--git-dir")
	if err != nil {
		return "", "", ErrNotGitRepository
	}
	gitDir = strings.TrimSpace(gdOut)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(topLevel, gitDir)
	}
	return topLevel, gitDir, nil
}

func runGitCmd(dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.quotepath=off"}, args...)...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func prepareTempGitIndex(gitDir string) (string, func(), error) {
	tmpFile, err := os.CreateTemp("", "bothouse-git-idx-*")
	if err != nil {
		return "", nil, err
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	cleanup := func() { _ = os.Remove(tmpPath) }

	realIndex := filepath.Join(gitDir, "index")
	if raw, err := os.ReadFile(realIndex); err == nil {
		if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
			cleanup()
			return "", nil, err
		}
	} else {
		// Remove the empty placeholder so git creates a fresh index file cleanly.
		_ = os.Remove(tmpPath)
	}
	return tmpPath, cleanup, nil
}

// CreateGitCheckpoint snapshots the current working tree (tracked edits +
// non-ignored untracked files) into a private Git ref under
// refs/bothouse/checkpoints/<scope>/<id> without touching HEAD, branches,
// remotes, or the user's real .git/index.
func CreateGitCheckpoint(repoDir string, opts GitCheckpointOptions) (*GitCheckpoint, error) {
	topLevel, gitDir, err := resolveGitDirs(repoDir)
	if err != nil {
		return nil, err
	}

	baseCommit := ""
	if out, err := runGitCmd(topLevel, nil, "rev-parse", "--verify", "HEAD"); err == nil {
		baseCommit = strings.TrimSpace(out)
	}

	tmpIdx, cleanup, err := prepareTempGitIndex(gitDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	idxEnv := []string{"GIT_INDEX_FILE=" + tmpIdx}
	if _, err := runGitCmd(topLevel, idxEnv, "add", "-A"); err != nil {
		return nil, err
	}
	treeHashOut, err := runGitCmd(topLevel, idxEnv, "write-tree")
	if err != nil {
		return nil, err
	}
	treeHash := strings.TrimSpace(treeHashOut)

	filesOut, err := runGitCmd(topLevel, idxEnv, "ls-files")
	if err != nil {
		return nil, err
	}
	filesCount := 0
	for _, line := range strings.Split(strings.TrimSpace(filesOut), "\n") {
		if strings.TrimSpace(line) != "" {
			filesCount++
		}
	}

	now := time.Now().UTC()
	meta := gitCheckpointMeta{
		Version:    1,
		SessionKey: opts.SessionKey,
		Project:    opts.Project,
		TurnID:     opts.TurnID,
		Label:      strings.TrimSpace(opts.Label),
		BaseCommit: baseCommit,
		CreatedAt:  now.Format(time.RFC3339Nano),
		FilesCount: filesCount,
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	subject := "bothouse checkpoint"
	if meta.TurnID != "" {
		subject += " " + meta.TurnID
	}
	if meta.Label != "" {
		subject += ": " + meta.Label
	}
	commitMsg := subject + "\n\n" + string(metaJSON) + "\n"

	commitArgs := []string{"commit-tree", treeHash}
	if baseCommit != "" {
		commitArgs = append(commitArgs, "-p", baseCommit)
	}
	commitArgs = append(commitArgs, "-m", commitMsg)
	commitEnv := []string{
		"GIT_AUTHOR_NAME=BotHouse Checkpoint",
		"GIT_AUTHOR_EMAIL=checkpoint@bothouse.local",
		"GIT_COMMITTER_NAME=BotHouse Checkpoint",
		"GIT_COMMITTER_EMAIL=checkpoint@bothouse.local",
	}
	commitOut, err := runGitCmd(topLevel, commitEnv, commitArgs...)
	if err != nil {
		return nil, err
	}
	commitHash := strings.TrimSpace(commitOut)

	scope := checkpointScopeSlug(opts.SessionKey)
	refLeaf := fmt.Sprintf("%d", now.UnixNano())
	if turnSlug := sanitizeTurnSlug(opts.TurnID); turnSlug != "" {
		refLeaf += "-" + turnSlug
	}
	ref := GitCheckpointRefPrefix + scope + "/" + refLeaf
	if _, err := runGitCmd(topLevel, nil, "update-ref", ref, commitHash); err != nil {
		return nil, err
	}

	return &GitCheckpoint{
		Ref:        ref,
		Commit:     commitHash,
		BaseCommit: baseCommit,
		SessionKey: opts.SessionKey,
		Project:    opts.Project,
		TurnID:     opts.TurnID,
		Label:      meta.Label,
		CreatedAt:  meta.CreatedAt,
		FilesCount: filesCount,
	}, nil
}

// ListGitCheckpoints returns stored turn checkpoints for sessionKey (or all
// checkpoints when sessionKey is empty), sorted newest first.
func ListGitCheckpoints(repoDir, sessionKey string) ([]GitCheckpoint, error) {
	topLevel, _, err := resolveGitDirs(repoDir)
	if err != nil {
		return nil, err
	}
	prefix := GitCheckpointRefPrefix
	if strings.TrimSpace(sessionKey) != "" {
		prefix = GitCheckpointRefPrefix + checkpointScopeSlug(sessionKey) + "/"
	}

	const recSep = "\x1e"
	const fieldSep = "\x1f"
	format := "%(refname)" + fieldSep + "%(objectname)" + fieldSep + "%(creatordate:iso-strict)" + fieldSep + "%(contents:body)" + recSep
	out, err := runGitCmd(topLevel, nil, "for-each-ref", "--sort=-creatordate", "--format="+format, prefix)
	if err != nil {
		return nil, err
	}

	list := make([]GitCheckpoint, 0)
	for _, rec := range strings.Split(out, recSep) {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.Split(rec, fieldSep)
		if len(parts) < 4 {
			continue
		}
		cp := GitCheckpoint{
			Ref:       strings.TrimSpace(parts[0]),
			Commit:    strings.TrimSpace(parts[1]),
			CreatedAt: strings.TrimSpace(parts[2]),
		}
		body := strings.TrimSpace(parts[3])
		var meta gitCheckpointMeta
		if err := json.Unmarshal([]byte(body), &meta); err == nil && meta.Version > 0 {
			cp.BaseCommit = meta.BaseCommit
			cp.SessionKey = meta.SessionKey
			cp.Project = meta.Project
			cp.TurnID = meta.TurnID
			cp.Label = meta.Label
			cp.FilesCount = meta.FilesCount
			if meta.CreatedAt != "" {
				cp.CreatedAt = meta.CreatedAt
			}
		}
		list = append(list, cp)
	}
	return list, nil
}

func validateCheckpointRef(ref string) error {
	if !strings.HasPrefix(ref, GitCheckpointRefPrefix) {
		return fmt.Errorf("invalid checkpoint ref %q: must start with %s", ref, GitCheckpointRefPrefix)
	}
	if strings.Contains(ref, "..") || strings.ContainsAny(ref, " \t\r\n~^:?*[\\") {
		return fmt.Errorf("invalid checkpoint ref %q", ref)
	}
	return nil
}

// RollbackGitCheckpoint restores the working tree to the exact file state
// recorded in ref (without altering branch HEAD or gitignored files). Before
// modifying any files, it saves a pre-rollback safety checkpoint so the
// rollback itself is reversible.
func RollbackGitCheckpoint(repoDir, ref, sessionKey string) (*GitCheckpointRollbackResult, error) {
	if err := validateCheckpointRef(ref); err != nil {
		return nil, err
	}
	topLevel, gitDir, err := resolveGitDirs(repoDir)
	if err != nil {
		return nil, err
	}
	if _, err := runGitCmd(topLevel, nil, "rev-parse", "--verify", ref+"^{commit}"); err != nil {
		return nil, fmt.Errorf("checkpoint ref not found: %w", err)
	}

	// Capture safety checkpoint before mutating the worktree.
	safety, err := CreateGitCheckpoint(topLevel, GitCheckpointOptions{
		SessionKey: sessionKey,
		TurnID:     "pre-rollback",
		Label:      "safety snapshot before rollback to " + filepath.Base(ref),
	})
	if err != nil {
		return nil, fmt.Errorf("create safety checkpoint: %w", err)
	}

	// Enumerate current non-ignored worktree files.
	currentOut, err := runGitCmd(topLevel, nil, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	targetOut, err := runGitCmd(topLevel, nil, "ls-tree", "-r", "--name-only", "-z", ref)
	if err != nil {
		return nil, err
	}
	targetFiles := map[string]struct{}{}
	for _, f := range strings.Split(targetOut, "\x00") {
		if f != "" {
			targetFiles[f] = struct{}{}
		}
	}

	// Restore files from checkpoint using a temporary index so the user's real index stays intact.
	tmpIdx, cleanup, err := prepareTempGitIndex(gitDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	idxEnv := []string{"GIT_INDEX_FILE=" + tmpIdx}
	if _, err := runGitCmd(topLevel, idxEnv, "read-tree", ref); err != nil {
		return nil, err
	}
	if _, err := runGitCmd(topLevel, idxEnv, "checkout-index", "-a", "-f"); err != nil {
		return nil, err
	}

	// Remove non-ignored files that were created after the checkpoint.
	var removed []string
	seenCurrent := map[string]struct{}{}
	for _, f := range strings.Split(currentOut, "\x00") {
		if f == "" {
			continue
		}
		if _, dup := seenCurrent[f]; dup {
			continue
		}
		seenCurrent[f] = struct{}{}
		if _, keep := targetFiles[f]; keep {
			continue
		}
		abs := filepath.Join(topLevel, filepath.FromSlash(f))
		if err := os.Remove(abs); err == nil {
			removed = append(removed, f)
			pruneEmptyParents(filepath.Dir(abs), topLevel)
		}
	}

	return &GitCheckpointRollbackResult{
		TargetRef:        ref,
		RestoredFiles:    len(targetFiles),
		RemovedFiles:     removed,
		SafetyCheckpoint: safety,
	}, nil
}

func pruneEmptyParents(dir, stopAt string) {
	cleanStop := filepath.Clean(stopAt)
	for {
		cleanDir := filepath.Clean(dir)
		if cleanDir == cleanStop || !strings.HasPrefix(cleanDir, cleanStop+string(filepath.Separator)) {
			return
		}
		entries, err := os.ReadDir(cleanDir)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(cleanDir); err != nil {
			return
		}
		dir = filepath.Dir(cleanDir)
	}
}

// maybeCreateTurnGitCheckpoint takes a best-effort private Git ref snapshot
// before an agent turn runs. Non-git workspaces are skipped quietly.
func maybeCreateTurnGitCheckpoint(repoDir, project, sessionKey, turnID string) {
	if strings.TrimSpace(repoDir) == "" {
		return
	}
	cp, err := CreateGitCheckpoint(repoDir, GitCheckpointOptions{
		SessionKey: sessionKey,
		Project:    project,
		TurnID:     turnID,
		Label:      "auto pre-turn checkpoint",
	})
	if err != nil {
		if !errors.Is(err, ErrNotGitRepository) {
			slog.Debug("git checkpoint skipped", "project", project, "error", err)
		}
		return
	}
	slog.Debug("git checkpoint recorded", "project", project, "ref", cp.Ref, "files", cp.FilesCount)
}
