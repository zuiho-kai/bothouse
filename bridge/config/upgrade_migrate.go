package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/chenhg5/cc-connect/core"
)

// YoloDefaultMigrationID marks, in <data_dir>/migrations.json, that roles set up
// before new roles defaulted to full-auto (#225) have been given a mode once.
const YoloDefaultMigrationID = "yolo-default-2026-10"

// YoloACPMigrationID marks that acp and dsh roles without a mode were given
// a default mode once. Data dirs that already ran YoloDefaultMigrationID (which left
// those types alone) run only this part; on a fresh data dir both are marked by
// the same run.
const YoloACPMigrationID = "yolo-default-acp-dsh-2026-10"

// DSHSafeModeMigrationID marks that existing dsh roles with auto-written mode = "yolo"
// were moved to the conservative "workspace-write" preset once (#3144, #3282).
const DSHSafeModeMigrationID = "dsh-safe-mode-2026-12"

// ModeHintMigrationID marks that roles the migration could not give a mode
// (options written as an inline table or dotted keys, or an agent type with no
// default mode) were told about, once, in the log.
const ModeHintMigrationID = "mode-hint-unknown-type-2026-10"

const migrationsFile = "migrations.json"

// testAfterAgentOptionsWrite lets tests damage the file between write and re-check.
var testAfterAgentOptionsWrite func()

// AgentOptionEdit sets one string key under [projects.agent.options].
type AgentOptionEdit struct {
	Project string
	Key     string
	Value   string
}

// SetAgentOptionsIfAbsent writes each edit whose key is not already in the
// project's agent options, keeping comments and unknown keys (text patch, not a
// rewrite). Every patch is checked by re-parsing: it must add exactly that key
// and change nothing else, or it is dropped and reported in err. The file is
// backed up once (config.toml.bak-<time>) before the write; after the write the
// file is parsed and validated again, and on any mismatch the backup is put back.
// applied lists the edits that are in the file when it returns.
func SetAgentOptionsIfAbsent(edits []AgentOptionEdit) (applied []AgentOptionEdit, backup string, err error) {
	return applyAgentOptionEdits(edits, func(_ any, exists bool) bool { return !exists })
}

func applyAgentOptionEdits(edits []AgentOptionEdit, shouldEdit func(cur any, exists bool) bool) (applied []AgentOptionEdit, backup string, err error) {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return nil, "", fmt.Errorf("config path not set")
	}
	info, err := os.Stat(ConfigPath)
	if err != nil {
		return nil, "", fmt.Errorf("stat config: %w", err)
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, "", fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, "", fmt.Errorf("parse config: %w", err)
	}
	if _, err := parseTomlDoc(raw); err != nil {
		return nil, "", err
	}

	var failures []error
	cur := raw
	for _, e := range edits {
		idx := projectIndex(cfg, e.Project)
		if idx < 0 {
			failures = append(failures, roleSkipped(fmt.Errorf("project %q not found", e.Project)))
			continue
		}
		curVal, ok := cfg.Projects[idx].Agent.Options[e.Key]
		if !shouldEdit(curVal, ok) {
			continue
		}
		if hasNonStandardOptionsTable(cur, idx, cfg.Projects[idx].Agent.Options != nil) {
			failures = append(failures, roleSkipped(fmt.Errorf("project %q: %w", e.Project, ErrNonStandardOptionsTable)))
			continue
		}
		cand, perr := patchProjectAgentOptionText(cur, e.Project, e.Key, e.Value)
		if perr != nil {
			failures = append(failures, roleSkipped(fmt.Errorf("project %q: %w", e.Project, perr)))
			continue
		}
		candDoc, perr := parseTomlDoc(cand)
		if perr != nil {
			failures = append(failures, roleSkipped(fmt.Errorf("project %q: patch gives invalid TOML, skipped: %w", e.Project, perr)))
			continue
		}
		want, _ := parseTomlDoc(cur)
		if !setDocAgentOption(want, idx, e.Key, e.Value) || !reflect.DeepEqual(want, candDoc) {
			failures = append(failures, roleSkipped(fmt.Errorf("project %q: patch would change more than options.%s, skipped", e.Project, e.Key)))
			continue
		}
		cur = cand
		applied = append(applied, e)
	}
	if len(applied) == 0 {
		return nil, "", errors.Join(failures...)
	}

	backup = backupPath(ConfigPath, time.Now())
	if err := atomicWrite(backup, data, info.Mode().Perm()); err != nil {
		return nil, "", errors.Join(append(failures, fmt.Errorf("backup config: %w", err))...)
	}
	restore := func(cause error) ([]AgentOptionEdit, string, error) {
		if rerr := atomicWrite(ConfigPath, data, info.Mode().Perm()); rerr != nil {
			cause = fmt.Errorf("%w; restore from %s failed: %v", cause, backup, rerr)
		}
		return nil, backup, errors.Join(append(failures, cause)...)
	}
	if err := writeRawConfig(cur); err != nil {
		return restore(fmt.Errorf("write config: %w", err))
	}
	if testAfterAgentOptionsWrite != nil {
		testAfterAgentOptionsWrite()
	}

	// Re-read what is on disk: it must equal the original (as writeRawConfig
	// formats it) plus exactly the applied keys, and it must still Load.
	got, err := os.ReadFile(ConfigPath)
	if err != nil {
		return restore(fmt.Errorf("re-read config: %w", err))
	}
	gotDoc, err := parseTomlDoc(string(got))
	if err != nil {
		return restore(fmt.Errorf("written config does not parse: %w", err))
	}
	want, err := parseTomlDoc(formatTOML(raw))
	if err != nil {
		return restore(fmt.Errorf("parse formatted original: %w", err))
	}
	for _, e := range applied {
		setDocAgentOption(want, projectIndex(cfg, e.Project), e.Key, e.Value)
	}
	if !reflect.DeepEqual(want, gotDoc) {
		return restore(fmt.Errorf("written config changed more than the intended keys"))
	}
	if _, err := Load(ConfigPath); err != nil {
		return restore(fmt.Errorf("written config does not load: %w", err))
	}
	return applied, backup, errors.Join(failures...)
}

// migrationYoloMode is the mode the upgrade migration writes for a role of
// agentType with no mode: core.KnownAgentYoloMode, "yolo" for acp, and
// "workspace-write" for dsh so existing DSH members keep their sandbox + ask
// default instead of moving to danger-full-access without consent (#3282).
func migrationYoloMode(agentType string) (mode string, ok bool) {
	if m, ok := core.KnownAgentYoloMode(agentType); ok {
		return m, true
	}
	switch strings.ToLower(strings.TrimSpace(agentType)) {
	case "acp":
		return "yolo", true
	case "dsh":
		return "workspace-write", true
	}
	return "", false
}

func isACPOrDSH(agentType string) bool {
	switch strings.ToLower(strings.TrimSpace(agentType)) {
	case "acp", "dsh":
		return true
	}
	return false
}

// MigrateYoloDefaults runs once per data dir: every role whose agent options
// have no "mode" key and whose type has a default mode (migrationYoloMode) gets
// that mode written, the same default new roles get from the setup wizard.
// Roles with any mode (default, plan, …) and other agent types are left alone
// (HintRolesWithoutKnownMode logs those). A data dir that already ran
// YoloDefaultMigrationID only gets the acp and dsh roles (YoloACPMigrationID),
// so a mode a user removed after that run is not written again. The run is
// marked done only when every role was written or permanently skipped (a role
// whose options cannot be patched as text, e.g. an inline table or dotted keys);
// an I/O failure leaves it unmarked so the next start retries (roles written
// meanwhile are skipped because they now have a mode). A symlinked config.toml
// is left alone entirely.
func MigrateYoloDefaults(dataDir string, cfg *Config) (applied []AgentOptionEdit, backup string, err error) {
	baseDone, err := migrationDone(dataDir, YoloDefaultMigrationID)
	if err != nil {
		return nil, "", err
	}
	acpDone, err := migrationDone(dataDir, YoloACPMigrationID)
	if err != nil || (baseDone && acpDone) {
		return nil, "", err
	}
	if isSymlinkConfig("upgrade: config.toml is a symlink, permission-mode migration skipped; roles without a mode may still ask for approval") {
		return nil, "", nil
	}
	var edits []AgentOptionEdit
	for _, p := range cfg.Projects {
		if _, ok := p.Agent.Options["mode"]; ok {
			continue
		}
		if baseDone && !isACPOrDSH(p.Agent.Type) {
			continue
		}
		mode, ok := migrationYoloMode(p.Agent.Type)
		if !ok {
			continue
		}
		edits = append(edits, AgentOptionEdit{Project: p.Name, Key: "mode", Value: mode})
	}
	if len(edits) > 0 {
		applied, backup, err = SetAgentOptionsIfAbsent(edits)
		for _, e := range applied {
			attrs := []any{"project", e.Project, "mode", e.Value, "backup", backup}
			if idx := projectIndex(cfg, e.Project); idx >= 0 && isCursorACP(cfg.Projects[idx].Agent.Options) {
				attrs = append(attrs, "note", "Cursor ACP has no yolo session mode (only agent/plan/ask), so each new session logs \"acp: initial mode could not be applied\"; the bridge still approves requests automatically")
			}
			slog.Info("upgrade: role without a permission mode set to full-auto", attrs...)
		}
		if err != nil && !onlyRoleSkips(err) {
			return applied, backup, err
		}
	}
	var merr error
	for _, id := range []string{YoloDefaultMigrationID, YoloACPMigrationID} {
		if done, _ := migrationDone(dataDir, id); !done {
			merr = errors.Join(merr, markMigrationDone(dataDir, id))
		}
	}
	if merr != nil {
		return applied, backup, errors.Join(err, merr)
	}
	return applied, backup, err
}

func isSymlinkConfig(warnMsg string) bool {
	if ConfigPath == "" {
		return false
	}
	fi, err := os.Lstat(ConfigPath)
	if err == nil && fi.Mode()&os.ModeSymlink != 0 {
		slog.Warn(warnMsg, "path", ConfigPath)
		return true
	}
	return false
}

// MigrateDSHSafeMode runs once per data dir: existing DSH roles whose stored mode
// was auto-written as "yolo" move to "workspace-write" so upgrading does not
// silently drop DSH's sandbox and approval prompt (#3282).
func MigrateDSHSafeMode(dataDir string, cfg *Config) (applied []AgentOptionEdit, backup string, err error) {
	done, err := migrationDone(dataDir, DSHSafeModeMigrationID)
	if err != nil || done || isSymlinkConfig("upgrade: config.toml is a symlink, DSH safe-mode migration skipped") {
		return nil, "", err
	}
	var edits []AgentOptionEdit
	for _, p := range cfg.Projects {
		if !strings.EqualFold(strings.TrimSpace(p.Agent.Type), "dsh") {
			continue
		}
		if mode, ok := p.Agent.Options["mode"].(string); ok && strings.EqualFold(strings.TrimSpace(mode), "yolo") {
			edits = append(edits, AgentOptionEdit{Project: p.Name, Key: "mode", Value: "workspace-write"})
		}
	}
	if len(edits) > 0 {
		applied, backup, err = applyAgentOptionEdits(edits, func(cur any, exists bool) bool {
			s, _ := cur.(string)
			return exists && strings.EqualFold(strings.TrimSpace(s), "yolo")
		})
		for _, e := range applied {
			slog.Info("upgrade: existing DSH role kept at workspace-write instead of yolo", "project", e.Project, "mode", e.Value, "backup", backup)
		}
		if err != nil && !onlyRoleSkips(err) {
			return applied, backup, err
		}
	}
	if merr := markMigrationDone(dataDir, DSHSafeModeMigrationID); merr != nil {
		return applied, backup, errors.Join(err, merr)
	}
	return applied, backup, err
}

// HintRolesWithoutKnownMode runs once per data dir, after MigrateYoloDefaults
// has finished (both its ids are marked; until then it does nothing): every
// role that still has no "mode" key gets one warning saying its approval mode
// was not changed and how to set it. These are roles the migration could not
// write (options as an inline table or dotted keys) and agent types with no
// default mode. A symlinked config.toml never finishes the migration; its
// warning on every start covers that case. Nothing is written to config.toml.
// hinted lists the projects that were logged.
func HintRolesWithoutKnownMode(dataDir string, cfg *Config) (hinted []string, err error) {
	done, err := migrationDone(dataDir, ModeHintMigrationID)
	if err != nil || done {
		return nil, err
	}
	for _, id := range []string{YoloDefaultMigrationID, YoloACPMigrationID} {
		ok, err := migrationDone(dataDir, id)
		if err != nil || !ok {
			return nil, err
		}
	}
	for _, p := range cfg.Projects {
		if _, ok := p.Agent.Options["mode"]; ok {
			continue
		}
		attrs := []any{"project", p.Name, "type", p.Agent.Type,
			"how_to_set", "web: role details > permission mode, or config.toml: mode under [projects.agent.options]"}
		if _, ok := migrationYoloMode(p.Agent.Type); ok {
			attrs = append(attrs, "reason", "agent options are not a [projects.agent.options] table (inline or dotted keys)")
		} else {
			attrs = append(attrs, "reason", "no default full-auto mode for this agent type")
		}
		if isCursorACP(p.Agent.Options) {
			attrs = append(attrs, "note", "for Cursor ACP set mode = \"yolo\": Cursor has no such session mode and logs a warning per session, but the bridge then approves requests automatically")
		}
		slog.Warn("upgrade: role permission mode not set automatically; it may still ask for approval", attrs...)
		hinted = append(hinted, p.Name)
	}
	if err := markMigrationDone(dataDir, ModeHintMigrationID); err != nil {
		return hinted, err
	}
	return hinted, nil
}

// isCursorACP reports whether acp agent options run Cursor's CLI as an ACP
// server: cmd (or command) is "agent" or "cursor-agent" and args contain "acp".
func isCursorACP(opts map[string]any) bool {
	cmd, _ := opts["cmd"].(string)
	if cmd == "" {
		cmd, _ = opts["command"].(string)
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(fields[0])), ".exe")
	if base != "agent" && base != "cursor-agent" {
		return false
	}
	args := append([]string(nil), fields[1:]...)
	switch a := opts["args"].(type) {
	case []string:
		args = append(args, a...)
	case []any:
		for _, v := range a {
			if s, ok := v.(string); ok {
				args = append(args, s)
			}
		}
	}
	for _, a := range args {
		if a == "acp" {
			return true
		}
	}
	return false
}

// roleSkipError marks a role that cannot be migrated because of how its config
// is written; retrying will not help.
type roleSkipError struct{ err error }

func (e roleSkipError) Error() string { return e.err.Error() }
func (e roleSkipError) Unwrap() error { return e.err }

func roleSkipped(err error) error { return roleSkipError{err} }

// onlyRoleSkips reports whether err (possibly an errors.Join) holds nothing but
// roleSkipError values.
func onlyRoleSkips(err error) bool {
	if err == nil {
		return true
	}
	if _, ok := err.(roleSkipError); ok {
		return true
	}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range j.Unwrap() {
			if !onlyRoleSkips(e) {
				return false
			}
		}
		return len(j.Unwrap()) > 0
	}
	return false
}

// RestoreConfigBackup puts a backup returned by SetAgentOptionsIfAbsent back.
func RestoreConfigBackup(backup string) error {
	configMu.Lock()
	defer configMu.Unlock()
	data, err := os.ReadFile(backup)
	if err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if info, err := os.Stat(ConfigPath); err == nil {
		perm = info.Mode().Perm()
	}
	return atomicWrite(ConfigPath, data, perm)
}

func parseTomlDoc(raw string) (map[string]any, error) {
	doc := map[string]any{}
	if _, err := toml.Decode(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return doc, nil
}

func projectIndex(cfg *Config, name string) int {
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == name {
			return i
		}
	}
	return -1
}

// setDocAgentOption sets projects[idx].agent.options[key] in a generic TOML doc.
func setDocAgentOption(doc map[string]any, idx int, key, value string) bool {
	projects, ok := doc["projects"].([]map[string]any)
	if !ok || idx < 0 || idx >= len(projects) {
		return false
	}
	agent, ok := projects[idx]["agent"].(map[string]any)
	if !ok {
		return false
	}
	opts, ok := agent["options"].(map[string]any)
	if !ok {
		if _, exists := agent["options"]; exists {
			return false
		}
		opts = map[string]any{}
		agent["options"] = opts
	}
	opts[key] = value
	return true
}

type migrationsState struct {
	Done map[string]string `json:"done"`
}

func readMigrations(dataDir string) (migrationsState, error) {
	var st migrationsState
	data, err := os.ReadFile(filepath.Join(dataDir, migrationsFile))
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, fmt.Errorf("parse %s: %w", migrationsFile, err)
	}
	return st, nil
}

func migrationDone(dataDir, id string) (bool, error) {
	st, err := readMigrations(dataDir)
	if err != nil {
		return false, err
	}
	_, ok := st.Done[id]
	return ok, nil
}

func markMigrationDone(dataDir, id string) error {
	st, err := readMigrations(dataDir)
	if err != nil {
		return err
	}
	if st.Done == nil {
		st.Done = map[string]string{}
	}
	st.Done[id] = time.Now().Format(time.RFC3339)
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	return atomicWrite(filepath.Join(dataDir, migrationsFile), append(data, '\n'), 0o644)
}

// ErrNonStandardOptionsTable means a project's agent options are written as an
// inline table or dotted keys, so the migration does not patch them as text.
var ErrNonStandardOptionsTable = errors.New("agent options are not a [projects.agent.options] table (inline or dotted keys), skipped")

// hasNonStandardOptionsTable reports whether project idx has options that are
// not under a [projects.agent.options] header (inline table or dotted keys such
// as options.work_dir = ...). Adding a header would define the table twice:
// BurntSushi accepts that, tomllib does not. Migration-only: interactive saves
// (SaveAgentModel etc.) keep the old behavior.
func hasNonStandardOptionsTable(raw string, idx int, hasOptions bool) bool {
	if !hasOptions {
		return false
	}
	lines, _ := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if idx >= len(spans) {
		return false
	}
	return spans[idx].agentOptionsStart < 0
}
