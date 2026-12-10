package core

// Secret store (#secure-input): values the user typed into the "bothouse secret ask" popup — an app
// secret, a token, a password, a cookie. They live in <data dir>/secrets.json (0600, next to
// config.toml, which already holds the bridge's own keys) and are used by name only:
//
//   - in config.toml any string may say ${secret:NAME}; config.Load swaps in the value, while the file
//     keeps the reference (config writes patch the raw text, never the resolved config);
//   - `bothouse secret run NAME -- cmd` hands it to one command in $BH_SECRET with its output masked;
//   - `bothouse secret ask --env VAR` also points a role's env variable VAR at it.
//
// The AI that asked never gets the value back, and nothing here logs it.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// SecretStoreFile is the store's file name in the bridge data dir.
const SecretStoreFile = "secrets.json"

// SecretEntry is one stored value and what it is for (shown by `bothouse secret list`, never the value).
type SecretEntry struct {
	Value   string    `json:"value"`
	Desc    string    `json:"desc,omitempty"`
	Project string    `json:"project,omitempty"` // the role that asked for it
	SavedAt time.Time `json:"saved_at"`
}

var (
	secretNameRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	secretRefRe    = regexp.MustCompile(`\$\{secret:([A-Za-z0-9][A-Za-z0-9_.-]{0,63})\}`)
	secretStoreMu  sync.Mutex
	envVarNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	reservedSecret = []string{"admin-token"} // names `bothouse secret run` already gives to other sources
)

// SecretStorePath is the store of the bridge whose data dir is dataDir.
func SecretStorePath(dataDir string) string { return filepath.Join(dataDir, SecretStoreFile) }

// SecretRef is how config.toml refers to a stored secret.
func SecretRef(name string) string { return "${secret:" + name + "}" }

// ValidSecretName reports why name cannot name a secret, or nil.
func ValidSecretName(name string) error {
	if !secretNameRe.MatchString(name) {
		return fmt.Errorf("secret name %q: use 1-64 letters, digits, _ . - (e.g. feishu_app_secret)", name)
	}
	for _, r := range reservedSecret {
		if name == r {
			return fmt.Errorf("secret name %q is taken by the bridge; pick another", name)
		}
	}
	if strings.HasPrefix(name, "ssh-") {
		return fmt.Errorf("secret name %q: names starting with ssh- are the server passwords of `bothouse secret run`; pick another", name)
	}
	return nil
}

// ValidEnvVarName reports whether name can be an environment variable name.
func ValidEnvVarName(name string) bool { return envVarNameRe.MatchString(name) }

// LoadSecretStore reads the store; a missing file is an empty store.
func LoadSecretStore(path string) (map[string]SecretEntry, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]SecretEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]SecretEntry{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err) // json errors quote no values
	}
	return out, nil
}

// SecretNames lists the stored names, sorted.
func SecretNames(store map[string]SecretEntry) []string {
	names := make([]string, 0, len(store))
	for n := range store {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// PutSecret stores e under name. undo puts back what was there before (or removes the name), for a
// caller whose next step failed.
func PutSecret(path, name string, e SecretEntry) (undo func() error, err error) {
	if err := ValidSecretName(name); err != nil {
		return nil, err
	}
	secretStoreMu.Lock()
	defer secretStoreMu.Unlock()
	store, err := LoadSecretStore(path)
	if err != nil {
		return nil, err
	}
	old, had := store[name]
	store[name] = e
	if err := writeSecretStore(path, store); err != nil {
		return nil, err
	}
	return func() error {
		secretStoreMu.Lock()
		defer secretStoreMu.Unlock()
		cur, err := LoadSecretStore(path)
		if err != nil {
			return err
		}
		if had {
			cur[name] = old
		} else {
			delete(cur, name)
		}
		return writeSecretStore(path, cur)
	}, nil
}

func writeSecretStore(path string, store map[string]SecretEntry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(path, append(b, '\n'), 0o600)
}

// ResolveSecretRefs replaces each ${secret:NAME} in s with the stored value. A name not in the store
// becomes "" and is reported in missing (names only, never values).
func ResolveSecretRefs(s string, store map[string]SecretEntry) (out string, missing []string) {
	if !strings.Contains(s, "${secret:") {
		return s, nil
	}
	out = secretRefRe.ReplaceAllStringFunc(s, func(m string) string {
		name := secretRefRe.FindStringSubmatch(m)[1]
		e, ok := store[name]
		if !ok {
			missing = append(missing, name)
			return ""
		}
		return e.Value
	})
	return out, missing
}
