package claudecode

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// quotaFixture replaces the CLI query and the credential stamp, and resets the
// cache. The returned stamp pointer lets a test simulate the CLI rewriting the
// stored credentials.
func quotaFixture(t *testing.T) *int64 {
	t.Helper()
	oldAuth, oldStamp := readAuthStatus, credentialStamp
	stamp := int64(100)
	credentialStamp = func(string) int64 { return stamp }
	accountCache = sync.Map{}
	t.Cleanup(func() {
		readAuthStatus, credentialStamp = oldAuth, oldStamp
		accountCache = sync.Map{}
	})
	return &stamp
}

func TestQuotaScopeCredentialSource(t *testing.T) {
	a := &Agent{activeIdx: -1, configEnv: []string{"ANTHROPIC_API_KEY=fixture-a"}}
	first, pool := a.QuotaScope("sonnet")
	second, _ := a.QuotaScope("opus")
	if first != second || pool != "account" {
		t.Fatal("model ID incorrectly split account quota")
	}
	a.configEnv = []string{"ANTHROPIC_API_KEY=fixture-b"}
	if other, _ := a.QuotaScope("sonnet"); other == first {
		t.Fatal("different credentials share identity")
	}
	a.spawnOpts.RunAsUser = "fixture-user"
	if user, _ := a.QuotaScope("sonnet"); user != "os-user:fixture-user" {
		t.Fatal("isolated user inherited supervisor credentials")
	}
}

// TestQuotaScope_SameDirectoryAccountSwitchChangesIdentity is the reported bug:
// the user swapped the Claude account and stayed blocked by the old account's
// cooldown because only the config directory identified the account.
func TestQuotaScope_SameDirectoryAccountSwitchChangesIdentity(t *testing.T) {
	stamp := quotaFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}

	first := authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "first@example.com", OrgID: "org-first"}
	readAuthStatus = func([]string, string) (authStatus, error) { return first, nil }
	scopeA, _ := a.QuotaScope("")

	*stamp++ // the CLI rewrote the stored credentials
	second := first
	second.Email, second.OrgID = "second@example.com", "org-second"
	readAuthStatus = func([]string, string) (authStatus, error) { return second, nil }
	scopeB, _ := a.QuotaScope("")

	if scopeA == scopeB {
		t.Fatal("swapping the account in the same directory kept the old quota identity")
	}

	*stamp++
	readAuthStatus = func([]string, string) (authStatus, error) { return first, nil }
	if back, _ := a.QuotaScope(""); back != scopeA {
		t.Fatal("switching back to the first account did not restore its own identity")
	}
}

// TestQuotaScope_SameAccountDifferentDirectorySharesIdentity guards the pool
// split: pointing the CLI at another config directory does not create a second
// allowance for the same account, so an old cooldown still applies.
func TestQuotaScope_SameAccountDifferentDirectorySharesIdentity(t *testing.T) {
	quotaFixture(t)
	readAuthStatus = func([]string, string) (authStatus, error) {
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "same@example.com", OrgID: "org-same"}, nil
	}
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}

	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	first, _ := a.QuotaScope("")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	second, _ := a.QuotaScope("")
	if first != second {
		t.Fatal("the same account was split into two allowances by its config directory")
	}
}

// TestQuotaScope_CachedAccountIsRefreshedOnRelogin covers the missed cache: an
// account switch must be noticed even though an entry already exists.
func TestQuotaScope_CachedAccountIsRefreshedOnRelogin(t *testing.T) {
	stamp := quotaFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}
	queries := 0
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "a@example.com", OrgID: "org-a"}, nil
	}
	before, _ := a.QuotaScope("")
	a.QuotaScope("")
	if queries != 1 {
		t.Fatalf("auth status ran %d times for an unchanged account, want 1", queries)
	}

	*stamp++
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "b@example.com", OrgID: "org-b"}, nil
	}
	after, _ := a.QuotaScope("")
	if queries != 2 {
		t.Fatalf("a cached entry hid the new login: auth status ran %d times, want 2", queries)
	}
	if after == before {
		t.Fatal("a cached entry kept the previous account after the user logged in again")
	}
}

// TestQuotaScope_UnknownStampIsNotCached keeps the cache honest when the CLI's
// credential store cannot be located at all: a stale entry must not survive.
func TestQuotaScope_UnknownStampIsNotCached(t *testing.T) {
	quotaFixture(t)
	credentialStamp = func(string) int64 { return 0 }
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}
	queries := 0
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "a@example.com", OrgID: "org-a"}, nil
	}
	a.QuotaScope("")
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "b@example.com", OrgID: "org-b"}, nil
	}
	a.QuotaScope("")
	if queries != 2 {
		t.Fatal("an unstamped account was cached, so a later switch could never be seen")
	}
}

func TestCachedQuotaScopeDoesNotProbeAndFollowsConfirmedLogin(t *testing.T) {
	quotaFixture(t)
	credentialStamp = func(string) int64 { return 0 }
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	a := &Agent{activeIdx: -1}
	status := authStatus{LoggedIn: true, Email: "a@example.com", OrgID: "org-a"}
	queries := 0
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return status, nil
	}
	if account, _ := a.CachedQuotaScope("opus"); account != "unknown" || queries != 0 {
		t.Fatalf("cold lookup: account %q, queries %d", account, queries)
	}
	first, _ := a.QuotaScope("sonnet")
	for range 30 {
		if account, group := a.CachedQuotaScope("opus"); account != first || group != "model:opus" {
			t.Fatalf("snapshot: account %q, group %q", account, group)
		}
	}
	if queries != 1 {
		t.Fatalf("idle lookups ran %d queries, want 1 total", queries)
	}
	status.Email = "b@example.com"
	a.RefreshQuotaAccount()
	if account, _ := a.CachedQuotaScope("opus"); account == first || account == "unknown" || queries != 2 {
		t.Fatalf("after refresh: account %q, queries %d", account, queries)
	}
	status.LoggedIn = false
	if account, _ := a.QuotaScope("opus"); account != "unknown" {
		t.Fatalf("active scope retained logged-out account %q", account)
	}
	if account, _ := a.CachedQuotaScope("opus"); account != "unknown" || queries != 3 {
		t.Fatalf("after logout: account %q, queries %d", account, queries)
	}
}

// TestQuotaScope_AuthQueryFailureDoesNotFabricateIdentity keeps a failed query
// conservative: it must not mint a new bucket that would bypass a cooldown.
func TestQuotaScope_AuthQueryFailureDoesNotFabricateIdentity(t *testing.T) {
	quotaFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}

	readAuthStatus = func([]string, string) (authStatus, error) { return authStatus{}, errors.New("cli missing") }
	failed, _ := a.QuotaScope("")
	stillFailed, _ := a.QuotaScope("")
	if failed != stillFailed {
		t.Fatal("a failing auth query minted a new identity on every call")
	}

	// Logged out reports no account either: the same conservative bucket.
	readAuthStatus = func([]string, string) (authStatus, error) {
		return authStatus{LoggedIn: false, Email: "leaked@example.com"}, nil
	}
	loggedOut, _ := a.QuotaScope("")
	if loggedOut != failed {
		t.Fatal("logged-out state was treated as a distinct account")
	}
}

func TestQuotaExternalLoginChangeInvalidatesSnapshot(t *testing.T) {
	quotaFixture(t)
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	agent := &Agent{activeIdx: -1}
	status := authStatus{LoggedIn: true, Email: "first@example.invalid", OrgID: "team"}
	queries := 0
	readAuthStatus = func([]string, string) (authStatus, error) {
		queries++
		return status, nil
	}
	first, _ := agent.QuotaScope("")
	profile := filepath.Join(root, ".claude.json")
	if err := os.WriteFile(profile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	status.Email = "second@example.invalid"
	if account, _ := agent.CachedQuotaScope(""); account != "unknown" || queries != 1 {
		t.Fatalf("external switch: account=%s queries=%d", account, queries)
	}
	if second, _ := agent.QuotaScope(""); second == first || second == "unknown" || queries != 2 {
		t.Fatalf("new account=%s queries=%d", second, queries)
	}
	status.LoggedIn = false
	if err := os.Rename(profile, profile+".old"); err != nil {
		t.Fatal(err)
	}
	if account, _ := agent.CachedQuotaScope(""); account != "unknown" || queries != 2 {
		t.Fatalf("external logout: account=%s queries=%d", account, queries)
	}
	if account, _ := agent.QuotaScope(""); account != "unknown" || queries != 3 {
		t.Fatalf("admission after logout: account=%s queries=%d", account, queries)
	}
}

func TestQuotaScope_WizardLoginRefreshesOnlyMatchingDirectory(t *testing.T) {
	quotaFixture(t)
	loginDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", loginDir)
	queries := 0
	readAuthStatus = func(_ []string, dir string) (authStatus, error) {
		queries++
		if dir != loginDir {
			t.Errorf("queried directory %q, want %q", dir, loginDir)
		}
		return authStatus{LoggedIn: true, Email: "a@example.com", OrgID: "org-a"}, nil
	}
	other := &Agent{activeIdx: -1, accountHome: t.TempDir()}
	if other.RefreshQuotaAccountAfterLogin() || queries != 0 {
		t.Fatalf("wizard login refreshed a different account: %d queries", queries)
	}
	matching := &Agent{activeIdx: -1}
	if !matching.RefreshQuotaAccountAfterLogin() {
		t.Fatal("wizard login did not refresh the matching account")
	}
	if account, _ := matching.CachedQuotaScope(""); account == "unknown" || queries != 1 {
		t.Fatalf("after wizard login: account %q, queries %d", account, queries)
	}
}

// TestQuotaScope_AuthQueryUsesAgentEnv covers the wrong-account query: the CLI
// must be asked in the agent's own environment, not the supervisor's.
func TestQuotaScope_AuthQueryUsesAgentEnv(t *testing.T) {
	quotaFixture(t)
	t.Setenv("HOME", t.TempDir())
	var gotEnv []string
	var gotDir string
	readAuthStatus = func(env []string, dir string) (authStatus, error) {
		gotEnv, gotDir = env, dir
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "a@example.com", OrgID: "org-a"}, nil
	}
	a := &Agent{activeIdx: -1, configEnv: []string{"CLAUDE_CONFIG_DIR=/tmp/fixture-dir"}}
	a.QuotaScope("")
	if gotDir != "/tmp/fixture-dir" {
		t.Fatalf("auth query ran against %q, want the agent's config directory", gotDir)
	}
	found := false
	for _, e := range gotEnv {
		if e == "CLAUDE_CONFIG_DIR=/tmp/fixture-dir" {
			found = true
		}
	}
	if !found {
		t.Fatal("auth query did not receive the agent's environment")
	}
}

// TestQuotaScope_CustomDirectoryDoesNotUseDefaultKeychain keeps the stamp honest:
// a custom config dir must not be timestamped from the default keychain item.
func TestQuotaScope_CustomDirectoryDoesNotUseDefaultKeychain(t *testing.T) {
	quotaFixture(t)
	oldStamp, oldKeychain := credentialStamp, keychainStamp
	keychainStamp = func() int64 { return 4242 }
	credentialStamp = defaultCredentialStamp
	t.Cleanup(func() { credentialStamp, keychainStamp = oldStamp, oldKeychain })

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if stamp := credentialStamp(filepath.Join(home, ".claude")); stamp != 4242 {
		t.Fatalf("the default directory ignored the keychain stamp: got %d", stamp)
	}
	if stamp := credentialStamp(t.TempDir()); stamp != 0 {
		t.Fatal("a custom config dir was stamped from the default keychain")
	}
}

// TestQuotaScope_TransientQueryFailureRecovers is the freeze case: one failed
// query must not keep reporting "unknown" after the CLI works again.
func TestQuotaScope_TransientQueryFailureRecovers(t *testing.T) {
	quotaFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}
	readAuthStatus = func([]string, string) (authStatus, error) { return authStatus{}, errors.New("temporary failure") }
	if first, _ := a.QuotaScope(""); first != "unknown" {
		t.Fatalf("failed query reported %q, want unknown", first)
	}
	readAuthStatus = func([]string, string) (authStatus, error) {
		return authStatus{LoggedIn: true, ApiProvider: "firstParty", Email: "a@example.com", OrgID: "org-a"}, nil
	}
	if again, _ := a.QuotaScope(""); again == "unknown" {
		t.Fatal("a transient query failure was cached and never recovered")
	}
}

// TestQuotaScope_PartialIdentityIsNotTrusted requires both identifiers before an
// account is treated as known.
func TestQuotaScope_PartialIdentityIsNotTrusted(t *testing.T) {
	quotaFixture(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	a := &Agent{activeIdx: -1}
	for _, st := range []authStatus{
		{LoggedIn: true, Email: "only-email@example.com"},
		{LoggedIn: true, OrgID: "only-org"},
	} {
		readAuthStatus = func([]string, string) (authStatus, error) { return st, nil }
		if scope, _ := a.QuotaScope(""); scope != "unknown" {
			t.Fatalf("a partial identity was trusted as %q", scope)
		}
	}
}
