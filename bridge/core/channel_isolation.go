package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ChannelIsolationRule is one channel's isolation rule in channel_isolation.json.
type ChannelIsolationRule struct {
	Channel  string   `json:"channel"`
	DenyBots []string `json:"deny_bots"`
}

type channelIsolationEntry struct {
	DenyBots []string `json:"deny_bots"`
}

type channelIsolationFile struct {
	Enabled  *bool                            `json:"enabled,omitempty"`
	Channels map[string]channelIsolationEntry `json:"channels"`
}

// ChannelIsolator holds pre-parsed isolation rules and workspace bindings for batch checks.
type ChannelIsolator struct {
	rules     map[string]map[string]bool
	hasWS     bool
	wsLoadErr bool
	st        teamWorkspaceState
}

func normIsoChat(key string) string {
	s := strings.TrimSpace(key)
	if strings.HasPrefix(s, "relay:") {
		parts := strings.SplitN(s, ":", 3)
		if len(parts) == 3 && parts[2] != "" {
			s = parts[2]
		}
	}
	if strings.Contains(s, ":") {
		return chatOf(s)
	}
	return s
}

func bareRuleMatch(k string, rules map[string]map[string]bool) string {
	if k == "" {
		return ""
	}
	if _, ok := rules[k]; ok {
		return k
	}
	if !strings.Contains(k, ":") {
		for rc := range rules {
			if _, id, has := strings.Cut(rc, ":"); has && id == k {
				return rc
			}
		}
	}
	return ""
}

// ChannelIsolationRulesPath returns CC_CHANNEL_ISOLATION when set, otherwise <dataDir>/channel_isolation.json.
func ChannelIsolationRulesPath(dataDir string) string {
	if path := strings.TrimSpace(os.Getenv("CC_CHANNEL_ISOLATION")); path != "" {
		return path
	}
	if strings.TrimSpace(dataDir) == "" {
		return ""
	}
	return filepath.Join(dataDir, "channel_isolation.json")
}

type fileStamp struct {
	path    string
	exists  bool
	modUnix int64
	size    int64
}

type cachedIsolationRules struct {
	rules fileStamp
	data  map[string]map[string]bool
}

// channelIsolationRulesCache caches parsed isolation rules keyed by dataDir and file stat stamps.
// Known boundary: replacing a file in-place with identical byte size while preserving mtime will not
// invalidate the stat cache until mtime or size changes (or SaveChannelIsolationRules is called).
var channelIsolationRulesCache struct {
	mu    sync.Mutex
	byKey map[string]cachedIsolationRules
}

var channelIsolationConfigLookup func(dataDir string) (configured, enabled bool)

// SetChannelIsolationConfigLookup registers the config-backed [channel_isolation].enabled
// lookup used by non-Engine callers (CLI tools and standalone helpers).
func SetChannelIsolationConfigLookup(fn func(dataDir string) (configured, enabled bool)) {
	channelIsolationConfigLookup = fn
}

func channelIsolationLookupEnabled(dataDir string) (configured, enabled bool) {
	if channelIsolationConfigLookup == nil {
		return false, false
	}
	return channelIsolationConfigLookup(dataDir)
}

func statFileStamp(path string) fileStamp {
	if path == "" {
		return fileStamp{}
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return fileStamp{path: path}
	}
	return fileStamp{
		path:    path,
		exists:  true,
		modUnix: info.ModTime().UnixNano(),
		size:    info.Size(),
	}
}

func normalizeChannelIsolationRule(r ChannelIsolationRule) (ChannelIsolationRule, error) {
	ch := strings.TrimSpace(r.Channel)
	if ch == "" {
		return ChannelIsolationRule{}, fmt.Errorf("channel is required")
	}
	seen := make(map[string]bool)
	bots := make([]string, 0, len(r.DenyBots))
	for _, raw := range r.DenyBots {
		b := strings.TrimPrefix(strings.TrimSpace(raw), "dsh:")
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		bots = append(bots, b)
	}
	if len(bots) == 0 {
		return ChannelIsolationRule{}, fmt.Errorf("channel %q requires at least one role in deny_bots", ch)
	}
	sort.Strings(bots)
	return ChannelIsolationRule{Channel: ch, DenyBots: bots}, nil
}

func readChannelIsolationFile(dataDir string) (channelIsolationFile, []ChannelIsolationRule, error) {
	path := ChannelIsolationRulesPath(dataDir)
	if path == "" {
		return channelIsolationFile{}, nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return channelIsolationFile{}, nil, nil
		}
		return channelIsolationFile{}, nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg channelIsolationFile
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return channelIsolationFile{}, nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out := make([]ChannelIsolationRule, 0, len(cfg.Channels))
	for ch, entry := range cfg.Channels {
		norm, err := normalizeChannelIsolationRule(ChannelIsolationRule{Channel: ch, DenyBots: entry.DenyBots})
		if err != nil {
			continue
		}
		out = append(out, norm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return cfg, out, nil
}

// ListChannelIsolationRules reads all configured rules from channel_isolation.json,
// regardless of whether [channel_isolation].enabled is currently on.
func ListChannelIsolationRules(dataDir string) ([]ChannelIsolationRule, error) {
	_, rules, err := readChannelIsolationFile(dataDir)
	return rules, err
}

// SaveChannelIsolationRules validates and atomically writes rules to channel_isolation.json.
func SaveChannelIsolationRules(dataDir string, rules []ChannelIsolationRule) error {
	path := ChannelIsolationRulesPath(dataDir)
	if path == "" {
		return fmt.Errorf("data_dir is not set")
	}
	channels := make(map[string]channelIsolationEntry, len(rules))
	for _, r := range rules {
		norm, err := normalizeChannelIsolationRule(r)
		if err != nil {
			return err
		}
		if _, dup := channels[norm.Channel]; dup {
			return fmt.Errorf("duplicate channel rule %q", norm.Channel)
		}
		channels[norm.Channel] = channelIsolationEntry{DenyBots: norm.DenyBots}
	}
	payload := channelIsolationFile{Channels: channels}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}
	if err := AtomicWriteFile(path, b, 0o600); err != nil {
		return err
	}
	channelIsolationRulesCache.mu.Lock()
	delete(channelIsolationRulesCache.byKey, dataDir)
	channelIsolationRulesCache.mu.Unlock()
	return nil
}

// SetChannelIsolationRule upserts a single channel rule and returns the updated sorted rules.
func SetChannelIsolationRule(dataDir, channel string, denyBots []string) ([]ChannelIsolationRule, error) {
	next, err := normalizeChannelIsolationRule(ChannelIsolationRule{Channel: channel, DenyBots: denyBots})
	if err != nil {
		return nil, err
	}
	existing, err := ListChannelIsolationRules(dataDir)
	if err != nil {
		return nil, err
	}
	replaced := false
	for i := range existing {
		if existing[i].Channel == next.Channel {
			existing[i] = next
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, next)
	}
	sort.Slice(existing, func(i, j int) bool { return existing[i].Channel < existing[j].Channel })
	if err := SaveChannelIsolationRules(dataDir, existing); err != nil {
		return nil, err
	}
	return existing, nil
}

// RemoveChannelIsolationRule deletes a channel rule if present.
func RemoveChannelIsolationRule(dataDir, channel string) ([]ChannelIsolationRule, bool, error) {
	ch := strings.TrimSpace(channel)
	if ch == "" {
		return nil, false, fmt.Errorf("channel is required")
	}
	existing, err := ListChannelIsolationRules(dataDir)
	if err != nil {
		return nil, false, err
	}
	kept := make([]ChannelIsolationRule, 0, len(existing))
	removed := false
	for _, r := range existing {
		if r.Channel == ch {
			removed = true
			continue
		}
		kept = append(kept, r)
	}
	if !removed {
		return existing, false, nil
	}
	if err := SaveChannelIsolationRules(dataDir, kept); err != nil {
		return nil, false, err
	}
	return kept, true, nil
}

func loadParsedIsolationRules(dataDir string) map[string]map[string]bool {
	rulesStamp := statFileStamp(ChannelIsolationRulesPath(dataDir))
	channelIsolationRulesCache.mu.Lock()
	if ent, ok := channelIsolationRulesCache.byKey[dataDir]; ok && ent.rules == rulesStamp {
		channelIsolationRulesCache.mu.Unlock()
		return ent.data
	}
	channelIsolationRulesCache.mu.Unlock()

	var out map[string]map[string]bool
	cfg, rules, err := readChannelIsolationFile(dataDir)
	if err != nil {
		slog.Warn("channel isolation: failed to load rules", "error", err)
	} else if (cfg.Enabled == nil || *cfg.Enabled) && len(rules) > 0 {
		out = make(map[string]map[string]bool, len(rules))
		for _, r := range rules {
			bots := make(map[string]bool, len(r.DenyBots))
			for _, b := range r.DenyBots {
				bots[b] = true
			}
			out[r.Channel] = bots
		}
	}

	channelIsolationRulesCache.mu.Lock()
	if channelIsolationRulesCache.byKey == nil {
		channelIsolationRulesCache.byKey = make(map[string]cachedIsolationRules)
	}
	channelIsolationRulesCache.byKey[dataDir] = cachedIsolationRules{
		rules: rulesStamp,
		data:  out,
	}
	channelIsolationRulesCache.mu.Unlock()
	return out
}

// ChannelIsolationRules reads <dataDir>/channel_isolation.json (or CC_CHANNEL_ISOLATION)
// and returns ownerChannel -> set(deniedBots) when channel isolation is active.
func ChannelIsolationRules(dataDir string) map[string]map[string]bool {
	configured, enabled := channelIsolationLookupEnabled(dataDir)
	if !configured || !enabled {
		return nil
	}
	return loadParsedIsolationRules(dataDir)
}

func loadChannelIsolatorWithRules(dataDir string, rules map[string]map[string]bool) *ChannelIsolator {
	if len(rules) == 0 {
		return &ChannelIsolator{}
	}
	iso := &ChannelIsolator{rules: rules}
	if dataDir != "" {
		path := teamWorkspacePath(dataDir)
		teamWorkspaceStore.mu.Lock()
		st, err := loadTeamWorkspacesLocked(path)
		if err != nil {
			iso.wsLoadErr = true
		} else if st != nil {
			iso.hasWS = true
			if len(st.Handoffs) > 0 {
				iso.st.Handoffs = make(map[string][]TeamHandoff, len(st.Handoffs))
				for k, rows := range st.Handoffs {
					iso.st.Handoffs[k] = append([]TeamHandoff(nil), rows...)
				}
			}
			if len(st.Parents) > 0 {
				iso.st.Parents = make(map[string][]TeamWorkspace, len(st.Parents))
				for k, rows := range st.Parents {
					iso.st.Parents[k] = append([]TeamWorkspace(nil), rows...)
				}
			}
		}
		teamWorkspaceStore.mu.Unlock()
	}
	return iso
}

// LoadChannelIsolator loads isolation rules and workspace state once for repeated checks.
func LoadChannelIsolator(dataDir string) *ChannelIsolator {
	return loadChannelIsolatorWithRules(dataDir, ChannelIsolationRules(dataDir))
}

func channelIsolatorForStateLocked(e *Engine, st *teamWorkspaceState) *ChannelIsolator {
	if e == nil {
		return &ChannelIsolator{}
	}
	var rules map[string]map[string]bool
	if e.channelIsolationConfigured.Load() {
		if !e.channelIsolationEnabled.Load() {
			return &ChannelIsolator{}
		}
		rules = loadParsedIsolationRules(e.dataDir)
	} else {
		rules = ChannelIsolationRules(e.dataDir)
	}
	if len(rules) == 0 {
		return &ChannelIsolator{}
	}
	iso := &ChannelIsolator{rules: rules}
	if st != nil {
		iso.hasWS = true
		iso.st.Handoffs = st.Handoffs
		iso.st.Parents = st.Parents
	}
	return iso
}

func (e *Engine) loadChannelIsolator() *ChannelIsolator {
	if e == nil {
		return &ChannelIsolator{}
	}
	if e.channelIsolationConfigured.Load() {
		if !e.channelIsolationEnabled.Load() {
			return &ChannelIsolator{}
		}
		return loadChannelIsolatorWithRules(e.dataDir, loadParsedIsolationRules(e.dataDir))
	}
	return LoadChannelIsolator(e.dataDir)
}

func (e *Engine) isChatDenied(key string, at *time.Time) bool {
	if e == nil || strings.TrimSpace(e.name) == "" {
		return false
	}
	return e.loadChannelIsolator().IsDenied(e.name, key, at)
}

func botDeniedInSet(bots map[string]bool, bot string) bool {
	if len(bots) == 0 {
		return false
	}
	b := strings.TrimPrefix(strings.TrimSpace(bot), "dsh:")
	return bots["*"] || (b != "" && bots[b])
}

// OwnerChat resolves whether key belongs directly to an isolated channel or to a pooled
// workspace serving one (at timestamp `at`, or currently active when `at == nil`).
func (c *ChannelIsolator) OwnerChat(key string, at *time.Time) string {
	if c == nil || len(c.rules) == 0 {
		return ""
	}
	k := normIsoChat(key)
	if k == "" {
		return ""
	}
	if m := bareRuleMatch(k, c.rules); m != "" {
		return m
	}
	if !c.hasWS {
		return ""
	}
	rows := c.st.Handoffs[k]
	if at != nil && !at.IsZero() {
		t := *at
		for i := len(rows) - 1; i >= 0; i-- {
			h := rows[i]
			if h.At.IsZero() {
				continue
			}
			if !t.Before(h.At) && (h.Closed.IsZero() || !t.After(h.Closed)) {
				return bareRuleMatch(normIsoChat(h.Chat), c.rules)
			}
		}
		for i := len(rows) - 1; i >= 0; i-- {
			h := rows[i]
			if h.At.IsZero() {
				continue
			}
			if !t.Add(time.Second).Before(h.At) && (h.Closed.IsZero() || !t.After(h.Closed.Add(5*time.Second))) {
				return bareRuleMatch(normIsoChat(h.Chat), c.rules)
			}
		}
		if len(rows) == 0 {
			if parent, ok := workspaceParentLocked(&c.st, k); ok {
				return bareRuleMatch(normIsoChat(parent), c.rules)
			}
		}
		return ""
	}
	for i := len(rows) - 1; i >= 0; i-- {
		h := rows[i]
		if h.Closed.IsZero() {
			return bareRuleMatch(normIsoChat(h.Chat), c.rules)
		}
	}
	if parent, ok := workspaceParentLocked(&c.st, k); ok {
		if m := bareRuleMatch(normIsoChat(parent), c.rules); m != "" {
			if len(rows) == 0 || (normIsoChat(rows[len(rows)-1].Chat) == m && rows[len(rows)-1].Closed.IsZero()) {
				return m
			}
		}
	}
	return ""
}

func (c *ChannelIsolator) hasAnyIsolatedHistory(k string) bool {
	if c == nil || len(c.rules) == 0 || k == "" {
		return false
	}
	if !c.hasWS {
		return c.wsLoadErr
	}
	checkRows := func(rows []TeamHandoff) bool {
		for _, h := range rows {
			if bareRuleMatch(normIsoChat(h.Chat), c.rules) != "" {
				return true
			}
		}
		return false
	}
	if strings.Contains(k, ":") {
		if checkRows(c.st.Handoffs[k]) {
			return true
		}
	} else {
		for hk, rows := range c.st.Handoffs {
			if teamChannelID(hk) == k && checkRows(rows) {
				return true
			}
		}
	}
	plat, id, hasPlat := strings.Cut(k, ":")
	if !hasPlat {
		id = k
	}
	workspaces := workspaceChannelKeysLocked(&c.st)
	for parent, list := range c.st.Parents {
		if hasPlat {
			if p, _, _ := strings.Cut(parent, ":"); p != plat {
				continue
			}
		}
		if workspaces[teamChatKey(parent)] {
			continue
		}
		for _, w := range list {
			if w.ID == id && bareRuleMatch(normIsoChat(parent), c.rules) != "" {
				return true
			}
		}
	}
	return false
}

// ResolveHistoryOwner resolves the isolated owner channel for a historical channel
// message at timestamp `at`. It distinguishes confirmed public origin ("", true),
// confirmed isolated origin (owner, true), and indeterminate historical origin
// ("", false) when `at` is zero on a channel whose workspace state records (or
// failed to load) isolated ownership history. Callers must fail closed when ok is false.
func (c *ChannelIsolator) ResolveHistoryOwner(key string, at time.Time) (owner string, ok bool) {
	if c == nil || len(c.rules) == 0 {
		return "", true
	}
	k := normIsoChat(key)
	if k == "" {
		return "", true
	}
	if m := bareRuleMatch(k, c.rules); m != "" {
		return m, true
	}
	if !at.IsZero() {
		t := at
		return c.OwnerChat(key, &t), true
	}
	if c.hasAnyIsolatedHistory(k) {
		return "", false
	}
	return "", true
}

// IsItemDenied reports whether a task-board item belongs to an isolated channel
// that denies bot (or any isolated channel when bot is empty).
func (c *ChannelIsolator) IsItemDenied(bot, itemChat, itemWS, itemCh string) bool {
	if c == nil || len(c.rules) == 0 {
		return false
	}
	owner := normIsoChat(itemChat)
	if owner == "" {
		owner = normIsoChat(itemWS)
	}
	if owner == "" && strings.TrimSpace(itemCh) != "" {
		owner = "discord:" + strings.TrimSpace(itemCh)
	}
	m := bareRuleMatch(owner, c.rules)
	if m == "" {
		return false
	}
	if strings.TrimSpace(bot) == "" {
		return true
	}
	return botDeniedInSet(c.rules[m], bot)
}

// IsDenied reports whether `bot` is barred from accessing `key` (optionally at `at`).
func (c *ChannelIsolator) IsDenied(bot, key string, at *time.Time) bool {
	if c == nil || len(c.rules) == 0 || strings.TrimSpace(bot) == "" {
		return false
	}
	owner := c.OwnerChat(key, at)
	if owner == "" {
		return false
	}
	return botDeniedInSet(c.rules[owner], bot)
}

// IsolatedOwnerChat resolves whether key belongs directly to an isolated channel or to a pooled
// workspace serving one (at timestamp `at`, or currently active when `at == nil`).
func IsolatedOwnerChat(dataDir, key string, at *time.Time) string {
	return LoadChannelIsolator(dataDir).OwnerChat(key, at)
}

// IsChatDeniedForBot reports whether `bot` is barred from accessing `key` (optionally at `at`).
func IsChatDeniedForBot(dataDir, bot, key string, at *time.Time) bool {
	if strings.TrimSpace(bot) == "" {
		return false
	}
	return LoadChannelIsolator(dataDir).IsDenied(bot, key, at)
}

// AnyBotDenied reports whether `bot` appears in any channel isolation rule.
func (c *ChannelIsolator) AnyBotDenied(bot string) bool {
	if c == nil || len(c.rules) == 0 || strings.TrimSpace(bot) == "" {
		return false
	}
	for _, bots := range c.rules {
		if botDeniedInSet(bots, bot) {
			return true
		}
	}
	return false
}

// rejectIsolatedTurn cleanly closes an inbound, queued, or authorized turn blocked by channel isolation.
func rejectIsolatedTurn(e *Engine, auth *AuthorizationTurn, it *inputTurn, wakeID string) {
	if auth != nil && e != nil {
		e.failAuthorizedTurn(auth)
	}
	it.finish(inputTurnResult{err: fmt.Errorf("channel isolated")})
	settleWakeReturn(wakeID, "", fmt.Errorf("channel isolated"))
}
