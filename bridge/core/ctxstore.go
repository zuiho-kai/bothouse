package core

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// The context store (user 2026-11-04 「做」 on 「所有塞进去的材料只给标题加一句话加编号，正文 AI 需要时用一条命令按编号取」):
// what used to be injected whole is written here under a short id, and the turn carries only a title, one
// line and [#id]; `bothouse ctx <id>` prints it. The gate (contrib/gate/ctxsvc.py stash) writes the same
// directory, so one command fetches gate blocks, wiki entries and the old-session handoff alike.

// CtxStoreDir is <dataDir>/ctx (ctxsvc.store_dir).
func CtxStoreDir(dataDir string) string { return filepath.Join(dataDir, "ctx") }

var (
	ctxIDRe    = regexp.MustCompile(`^[0-9a-f]{6,16}$`)
	ctxScopeMu sync.Mutex
)

func ctxID(body string) string {
	sum := sha1.Sum([]byte(body))
	return hex.EncodeToString(sum[:])[:8]
}

// StashCtx writes body to the store and returns its id (first 8 hex of its sha1), "" when it cannot.
func StashCtx(dataDir, body string) string {
	if dataDir == "" {
		return ""
	}
	id := ctxID(body)
	dir := CtxStoreDir(dataDir)
	f := filepath.Join(dir, id+".md")
	if _, err := os.Stat(f); err == nil {
		return id
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	if err := AtomicWriteFile(f, []byte(body), 0o644); err != nil {
		return ""
	}
	return id
}

// ReadCtx returns the body stored under id (a leading "#" and surrounding brackets are allowed).
func ReadCtx(dataDir, id string) (string, error) {
	id = strings.ToLower(strings.Trim(strings.TrimSpace(id), "[]#"))
	if !ctxIDRe.MatchString(id) {
		return "", fmt.Errorf("编号 %q 不对：应是 [#…] 里的 6–16 位十六进制", id)
	}
	b, err := os.ReadFile(filepath.Join(CtxStoreDir(dataDir), id+".md"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("没有编号 #%s 的正文（可能已过期清掉）；wiki 条可按推送里的页路径和行号读", id)
		}
		return "", err
	}
	return string(b), nil
}

// StashCtxWithScopes writes body to the store and records all restricted owner scopes
// before publishing the body file. When scopes are non-empty and writing the sidecar
// fails, it returns "" without writing an unprotected body file.
func StashCtxWithScopes(dataDir, body string, scopes []string) string {
	if dataDir == "" {
		return ""
	}
	id := ctxID(body)
	var clean []string
	for _, s := range scopes {
		if s = strings.TrimSpace(s); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) > 0 {
		if err := writeCtxScopes(dataDir, id, clean); err != nil {
			return ""
		}
	}
	return StashCtx(dataDir, body)
}

// StashCtxForChat writes body to the store and records its isolated owner channel when chat
// belongs to an isolated channel or active isolated workspace.
func StashCtxForChat(dataDir, body, chat string) string {
	if dataDir == "" {
		return ""
	}
	var scopes []string
	if chat != "" {
		if owner := IsolatedOwnerChat(dataDir, chat, nil); owner != "" {
			scopes = []string{owner}
		}
	}
	return StashCtxWithScopes(dataDir, body, scopes)
}

// ReadCtxForCaller checks channel isolation before returning stored context text.
func ReadCtxForCaller(dataDir, id, caller string) (string, error) {
	if caller != "" {
		chats, wildcard := ReadCtxScopes(dataDir, id)
		if len(chats) > 0 || wildcard {
			iso := LoadChannelIsolator(dataDir)
			if wildcard && iso.AnyBotDenied(caller) {
				return "", fmt.Errorf("没有编号 #%s 的正文（该来源频道已做隔离）", strings.Trim(strings.TrimSpace(id), "[]#"))
			}
			for _, chat := range chats {
				if iso.IsDenied(caller, chat, nil) {
					return "", fmt.Errorf("没有编号 #%s 的正文（该来源频道已做隔离）", strings.Trim(strings.TrimSpace(id), "[]#"))
				}
			}
		}
	}
	return ReadCtx(dataDir, id)
}

// ReadCtxScopes returns the owner channels recorded in <dataDir>/ctx/<id>.scope and whether
// a generic "isolated" fallback marker is present.
func ReadCtxScopes(dataDir, id string) ([]string, bool) {
	id = strings.ToLower(strings.Trim(strings.TrimSpace(id), "[]#"))
	if dataDir == "" || !ctxIDRe.MatchString(id) {
		return nil, false
	}
	b, err := os.ReadFile(filepath.Join(CtxStoreDir(dataDir), id+".scope"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false
		}
		return nil, true
	}
	var doc struct {
		Chat  string   `json:"chat"`
		Chats []string `json:"chats"`
	}
	if json.Unmarshal(b, &doc) == nil {
		var chats []string
		wildcard := false
		seen := make(map[string]bool)
		add := func(raw string) {
			c := strings.TrimSpace(raw)
			if c == "" {
				return
			}
			if c == "isolated" {
				wildcard = true
				return
			}
			if !seen[c] {
				seen[c] = true
				chats = append(chats, c)
			}
		}
		add(doc.Chat)
		for _, c := range doc.Chats {
			add(c)
		}
		if len(chats) > 0 || wildcard {
			return chats, wildcard
		}
	}
	raw := strings.TrimSpace(string(b))
	if raw == "" {
		return nil, false
	}
	if raw == "isolated" {
		return nil, true
	}
	return []string{raw}, false
}

func writeCtxScopes(dataDir, id string, chats []string) error {
	id = strings.ToLower(strings.Trim(strings.TrimSpace(id), "[]#"))
	if dataDir == "" || !ctxIDRe.MatchString(id) {
		return fmt.Errorf("invalid ctx scope target")
	}
	seen := make(map[string]bool)
	var clean []string
	wildcard := false
	add := func(raw string) {
		c := strings.TrimSpace(raw)
		if c == "" {
			return
		}
		if c == "isolated" {
			wildcard = true
			return
		}
		if !seen[c] {
			seen[c] = true
			clean = append(clean, c)
		}
	}
	for _, c := range chats {
		add(c)
	}
	if len(clean) == 0 && !wildcard {
		return nil
	}

	ctxScopeMu.Lock()
	defer ctxScopeMu.Unlock()

	// Merge with any previously recorded scopes so repeated stashes of the same
	// content-addressed body never weaken existing isolation restrictions.
	existingChats, existingWildcard := ReadCtxScopes(dataDir, id)
	for _, c := range existingChats {
		add(c)
	}
	if existingWildcard {
		wildcard = true
	}

	sort.Strings(clean)
	var payload any
	switch {
	case wildcard && len(clean) == 0:
		payload = map[string]string{"chat": "isolated"}
	case wildcard:
		all := append(append([]string(nil), clean...), "isolated")
		payload = map[string][]string{"chats": all}
	case len(clean) == 1:
		payload = map[string]string{"chat": clean[0]}
	default:
		payload = map[string][]string{"chats": clean}
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	dir := CtxStoreDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(filepath.Join(dir, id+".scope"), b, 0o644)
}

// WriteCtxScopes records one or more owner channels in <dataDir>/ctx/<id>.scope.
func WriteCtxScopes(dataDir, id string, chats []string) {
	_ = writeCtxScopes(dataDir, id, chats)
}

// WriteCtxScope records the owner channel sidecar for an isolated ctx/<id>.md entry.
func WriteCtxScope(dataDir, id, chat string) {
	WriteCtxScopes(dataDir, id, []string{chat})
}
