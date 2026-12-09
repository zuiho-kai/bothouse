package core

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var LeadToolFS fs.FS

// InstallLeadTools advertises the bridge's own copy of the collaboration tools
// (<dataDir>/collaboration/runtime, written by syncLeadRuntime) to one role. There is one copy
// only: the scripts are not copied anywhere else, and syncLeadRuntime removes the ones a later
// version dropped (leadRuntimeRemoved), so an upgrade never leaves an old set behind.
// Gate credentials and service configuration remain user-managed, as described in README.md.
func InstallLeadTools(dataDir, workDir, agentType string) (map[string]string, error) {
	if LeadToolFS == nil {
		return nil, errors.New("collaboration tools are not built into this binary")
	}
	if dataDir == "" || workDir == "" {
		return nil, errors.New("data_dir and work_dir are required")
	}
	root, err := syncLeadRuntime(dataDir)
	if err != nil {
		return nil, err
	}
	persona := PersonaFilePath(agentType, workDir)
	b, err := os.ReadFile(persona)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	bin := filepath.Join(root, "lead")
	block := fmt.Sprintf("Collaboration tools (requires Python 3; later/safe-restart/iso-check require zsh):\n- Scripts: %s. bothouse already puts this directory on your PATH, so run board, later etc. by name.\n- th: hands a task to a workspace and takes it back (give, back, ask, ok, no, again, say, goal). Run `th` to see the usage; no need to read README or the scripts' source. When to hand off follows the team rules.\n- Read %s before using later, lead, safe-restart, iso-check or rehearse-copy.\n- Runtime identity: CC_PROJECT and CC_SESSION_KEY (DSH receives CC_SESSION as a fallback). Never invent a session.\n- GATE_SETUP_DIR, BOTHOUSE_DATA_DIR and CC_BIN are already set for you; do not override them. safe-restart requires CC_LAUNCHD_LABEL on macOS.\n", bin, filepath.Join(bin, "README.md"))
	out := withMarkedBlock(string(b), "<!-- bothouse:lead-tools -->", "<!-- /bothouse:lead-tools -->", block)
	if err := os.MkdirAll(filepath.Dir(persona), 0755); err != nil {
		return nil, err
	}
	if err := AtomicWriteFile(persona, []byte(out), 0644); err != nil {
		return nil, err
	}
	return map[string]string{"tools_dir": bin, "persona_file": persona, "readme": filepath.Join(bin, "README.md")}, nil
}

// The collaboration tools always match the running binary: the one copy lives in
// <dataDir>/collaboration/runtime and is rewritten from the embedded files whenever they differ.
// Files of an earlier version that this one no longer has are removed by name (leadRuntimeRemoved),
// never because they are not embedded: the operator may keep files of their own there.
var leadRuntimeMu sync.Mutex

// leadRuntimeRemoved: what an earlier version wrote under runtime/lead and this one dropped. Add a
// name here in the change that deletes the file from contrib/lead.
var leadRuntimeRemoved = []string{
	// #2150: the drift check, replaced by the bridge's own watch
	"drift-check",
	// #2200: video labels moved into the bridge
	"_pinyin.py",
	// th became the only way to hand work out: the modules only the old scripts used
	"_ack.py", "_added_judge.py", "_ask.py", "_bounce.py", "_extra_action.py", "_narrow_gate.py",
	"_read_gate.py", "_recall.py", "_said.py", "_task_quotes.py", "_ui_gate.py",
	"handoff-rules.json", "handoff-rules.strict.json",
	// the same change: the ten-minute timers, covered by the bridge's watch
	"_watch.py", "d10", "d10-fire", "t10",
	// the four old scripts themselves, kept for one more version as notices naming the th command,
	// and the module behind the notices
	"ws-handoff", "ws-up", "ws-forward", "ws-pass", "_retired.py",
	// #2047 stopped embedding the test material; installs from before it still have it
	"fixtures", "test-house-rules.toml",
}

// leadRuntimeRemovedGlob is the one pattern: tests of contrib/lead. They are never embedded (#2047),
// so every one in runtime/lead is left from an earlier version, and the operator's own tools are
// not tests of ours.
const leadRuntimeRemovedGlob = "test_*.py"

// removeOldLeadFiles removes the files above from dir (runtime/lead).
func removeOldLeadFiles(dir string) error {
	old := make([]string, 0, len(leadRuntimeRemoved))
	for _, name := range leadRuntimeRemoved {
		old = append(old, filepath.Join(dir, name), filepath.Join(dir, name+".cmd")) // .cmd: the Windows shim
	}
	tests, err := filepath.Glob(filepath.Join(dir, leadRuntimeRemovedGlob))
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range append(old, tests...) {
		errs = append(errs, os.RemoveAll(p)) // nil when it is not there
	}
	return errors.Join(errs...)
}

func (e *Engine) leadRuntimeDir() (string, error) {
	return syncLeadRuntime(e.dataDir)
}

func syncLeadRuntime(dataDir string) (string, error) {
	tools := LeadToolFS // read once: role sessions call this while tests swap the embedded tools
	if tools == nil || dataDir == "" {
		return "", nil
	}
	leadRuntimeMu.Lock()
	defer leadRuntimeMu.Unlock()
	root := filepath.Join(dataDir, "collaboration", "runtime")
	err := fs.WalkDir(tools, "contrib", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "contrib/")
		dst := filepath.Join(root, filepath.FromSlash(rel))
		b, err := fs.ReadFile(tools, p)
		if err != nil {
			return err
		}
		if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, b) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		mode := fs.FileMode(0644)
		if strings.HasPrefix(rel, "lead/") && !strings.Contains(filepath.Base(rel), ".") {
			mode = 0755
		}
		return AtomicWriteFile(dst, b, mode)
	})
	if err == nil {
		err = removeOldLeadFiles(filepath.Join(root, "lead"))
	}
	if err != nil {
		return "", fmt.Errorf("install lifecycle tools: %w", err)
	}
	if runtime.GOOS == "windows" {
		writeLeadShims(filepath.Join(root, "lead"))
	}
	return root, nil
}
