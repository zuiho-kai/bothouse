package core

// Key requests (#key-prompt): "bothouse provider ask-key" lets an AI ask the user for one role's
// API key without the key ever passing through the chat. The CLI opens a blocking
// POST /api/v1/key-requests; the bridge pops a small page in the desktop window (and the panel and
// a paired phone show the same request as a dialog); the user types the key there and the bridge
// writes it straight into the role's provider. The waiting CLI only learns "saved", "cancelled" or
// "timed out" — never the key. Nothing here logs the key.
//
// "bothouse secret ask" (#secure-input) is the general form: any sensitive value (an app secret, a
// token, a password, a cookie) the AI names and describes. It goes through the same request, page and
// dialog; on submit the value goes into the bridge's secret store (secret_store.go) under that name,
// and, with an env variable given, the role's env points at it as ${secret:NAME}. A provider key is
// the special case whose target is a provider's api_key (or a DSH role's model-key variable).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	keyRequestDefaultTimeout = 10 * time.Minute
	keyRequestMaxTimeout     = 60 * time.Minute
	maxKeyRequestBody        = 16 << 10
)

// Key request outcomes, as the CLI sees them in "status".
const (
	KeyRequestSaved     = "saved"
	KeyRequestCancelled = "cancelled"
	KeyRequestTimeout   = "timeout"
)

type keyRequest struct {
	ID       string `json:"id"`
	Project  string `json:"project"`
	Role     string `json:"role"`
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url,omitempty"`
	Model    string `json:"model,omitempty"`
	// Env is set for a DSH role, which has no providers: the variable of the role's env the key goes into
	// (its llm-deepseek apiKeyEnv). Provider is then empty.
	Env       string    `json:"env,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`

	// Kind is "secret" for "bothouse secret ask"; empty for a provider / DSH model key.
	Kind string `json:"kind,omitempty"`
	// Name is the secret's name in the store, Desc the AI's words to the user about what it is and
	// what it is for. For a secret, Env (above) is the role env variable to point at it, if any.
	Name string `json:"name,omitempty"`
	Desc string `json:"desc,omitempty"`

	done chan string // gets one outcome; buffered so the sender never blocks
}

type keyRequestRegistry struct {
	mu   sync.Mutex
	reqs map[string]*keyRequest
}

func (m *ManagementServer) keyRequestsReg() *keyRequestRegistry {
	m.keyReqOnce.Do(func() { m.keyReqs = &keyRequestRegistry{reqs: map[string]*keyRequest{}} })
	return m.keyReqs
}

// SetKeyRequestOpener sets what shows a new key request to the user: cmd/cc-connect opens the
// desktop window (or a browser) on the given panel path, e.g. "/key-request?id=..".
func (m *ManagementServer) SetKeyRequestOpener(fn func(path string)) { m.keyRequestOpener = fn }

// SetSaveProviderAPIKey sets how a typed key is persisted (config.SaveProviderAPIKey).
func (m *ManagementServer) SetSaveProviderAPIKey(fn func(project, provider, apiKey string) error) {
	m.saveProviderAPIKey = fn
}

// SetSecretDataDir sets the bridge data dir whose secrets.json "bothouse secret ask" writes.
func (m *ManagementServer) SetSecretDataDir(dir string) { m.secretDataDir = dir }

// SetSaveAgentEnv sets how a DSH role's typed key is persisted (config.SaveAgentEnv).
func (m *ManagementServer) SetSaveAgentEnv(fn func(project, key, value string) error) {
	m.saveAgentEnv = fn
}

// handleKeyRequests: POST creates a request and blocks until it ends; GET lists the pending ones.
func (m *ManagementServer) handleKeyRequests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		reg := m.keyRequestsReg()
		reg.mu.Lock()
		list := make([]*keyRequest, 0, len(reg.reqs))
		for _, kr := range reg.reqs {
			list = append(list, kr)
		}
		reg.mu.Unlock()
		sort.Slice(list, func(i, j int) bool { return list[i].ExpiresAt.Before(list[j].ExpiresAt) })
		mgmtJSON(w, http.StatusOK, map[string]any{"requests": list})
	case http.MethodPost:
		m.createKeyRequest(w, r)
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) createKeyRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Project    string `json:"project"`
		Provider   string `json:"provider"`
		TimeoutSec int    `json:"timeout_sec"`
		Kind       string `json:"kind"`
		Name       string `json:"name"`
		Desc       string `json:"desc"`
		Env        string `json:"env"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxKeyRequestBody)).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	body.Project = strings.TrimSpace(body.Project)
	body.Provider = strings.TrimSpace(body.Provider)
	if body.Kind == KeyRequestKindSecret {
		m.createSecretRequest(w, r, strings.TrimSpace(body.Name), strings.TrimSpace(body.Desc), body.Project, strings.TrimSpace(body.Env), body.TimeoutSec)
		return
	}
	if body.Project == "" {
		mgmtError(w, http.StatusBadRequest, "project is required")
		return
	}
	m.mu.RLock()
	e := m.engines[body.Project]
	m.mu.RUnlock()
	if e == nil {
		mgmtError(w, http.StatusNotFound, fmt.Sprintf("role not found: %s", body.Project))
		return
	}
	kr := &keyRequest{Project: body.Project, Role: e.DisplayName(), done: make(chan string, 1)}
	if dk, ok := e.agent.(DSHKeyAgent); ok {
		// a DSH role has no providers: its key is the env variable its llm-deepseek apiKeyEnv names
		if body.Provider != "" {
			mgmtError(w, http.StatusBadRequest, fmt.Sprintf("role %s runs DSH, which has no named providers; leave out --name", body.Project))
			return
		}
		if m.saveAgentEnv == nil {
			mgmtError(w, http.StatusServiceUnavailable, "this bridge cannot save a DSH role's key")
			return
		}
		t := dk.DSHKeyTarget()
		kr.Agent, kr.Env, kr.BaseURL, kr.Model = "dsh", t.Env, t.BaseURL, t.Model
		m.waitKeyRequest(w, r, kr, body.TimeoutSec)
		return
	}
	if m.saveProviderAPIKey == nil {
		mgmtError(w, http.StatusServiceUnavailable, "this bridge cannot save provider keys")
		return
	}
	ps, ok := e.agent.(ProviderSwitcher)
	if !ok {
		mgmtError(w, http.StatusBadRequest, fmt.Sprintf("role %s runs agent %s, which has no providers; ask-key only fills a provider's api_key", body.Project, e.agent.Name()))
		return
	}
	var prov *ProviderConfig
	if body.Provider == "" {
		prov = ps.GetActiveProvider()
		if prov == nil {
			mgmtError(w, http.StatusBadRequest, fmt.Sprintf(
				"role %s has no provider yet; first run: bothouse provider add --project %s --name <name> --base-url <url> --model <model>  (leave out --api-key), then ask again with --name <name>",
				body.Project, body.Project))
			return
		}
	} else {
		for _, p := range ps.ListProviders() {
			if p.Name == body.Provider {
				p := p
				prov = &p
				break
			}
		}
		if prov == nil {
			mgmtError(w, http.StatusNotFound, fmt.Sprintf(
				"role %s has no provider %q; first run: bothouse provider add --project %s --name %s --base-url <url> --model <model>  (leave out --api-key)",
				body.Project, body.Provider, body.Project, body.Provider))
			return
		}
	}

	kr.Provider, kr.BaseURL, kr.Model = prov.Name, prov.BaseURL, prov.Model
	m.waitKeyRequest(w, r, kr, body.TimeoutSec)
}

// waitKeyRequest shows kr to the user and answers the waiting CLI once it is saved, cancelled or timed out.
func (m *ManagementServer) waitKeyRequest(w http.ResponseWriter, r *http.Request, kr *keyRequest, timeoutSec int) {
	timeout := keyRequestDefaultTimeout
	if timeoutSec > 0 {
		timeout = time.Duration(timeoutSec) * time.Second
	}
	if timeout > keyRequestMaxTimeout {
		timeout = keyRequestMaxTimeout
	}

	idb := make([]byte, 8)
	_, _ = rand.Read(idb)
	kr.ID = hex.EncodeToString(idb)
	kr.ExpiresAt = time.Now().Add(timeout)
	reg := m.keyRequestsReg()
	reg.mu.Lock()
	reg.reqs[kr.ID] = kr
	reg.mu.Unlock()
	defer func() {
		reg.mu.Lock()
		delete(reg.reqs, kr.ID)
		reg.mu.Unlock()
	}()

	if m.keyRequestOpener != nil {
		m.keyRequestOpener("/key-request?id=" + kr.ID)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var status string
	select {
	case status = <-kr.done:
	case <-timer.C:
		status = KeyRequestTimeout
	case <-r.Context().Done():
		return // the CLI went away; the deferred delete drops the request
	case <-m.stopDone():
		mgmtError(w, http.StatusServiceUnavailable, "bridge is shutting down")
		return
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"status":   status,
		"project":  kr.Project,
		"role":     kr.Role,
		"provider": kr.Provider,
		"name":     kr.Name,
		"env":      kr.Env,
	})
}

func (m *ManagementServer) stopDone() <-chan struct{} {
	if m.stopCtx == nil {
		return nil
	}
	return m.stopCtx.Done()
}

// handleKeyRequestAction: POST /key-requests/{id}/submit {"api_key"} or /key-requests/{id}/cancel.
func (m *ManagementServer) handleKeyRequestAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/key-requests/")
	id, action, _ := strings.Cut(rest, "/")
	reg := m.keyRequestsReg()

	// claim takes the request out of the registry so two submits cannot both save.
	claim := func() *keyRequest {
		reg.mu.Lock()
		defer reg.mu.Unlock()
		kr := reg.reqs[id]
		if kr != nil {
			delete(reg.reqs, id)
		}
		return kr
	}

	switch action {
	case "cancel":
		kr := claim()
		if kr == nil {
			mgmtError(w, http.StatusNotFound, "key request not found or already finished")
			return
		}
		kr.done <- KeyRequestCancelled
		mgmtJSON(w, http.StatusOK, map[string]any{"status": KeyRequestCancelled})
	case "submit":
		var body struct {
			APIKey string `json:"api_key"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxKeyRequestBody)).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		key := strings.TrimSpace(body.APIKey)
		if key == "" {
			mgmtError(w, http.StatusBadRequest, "api_key is empty")
			return
		}
		kr := claim()
		if kr == nil {
			mgmtError(w, http.StatusNotFound, "key request not found or already finished")
			return
		}
		apply := func() error { return m.applyProviderAPIKey(kr.Project, kr.Provider, key) }
		if kr.Kind == KeyRequestKindSecret {
			apply = func() error { return m.applySecret(kr, key) }
		} else if kr.Env != "" {
			apply = func() error { return m.applyDSHKey(kr.Project, kr.Env, key) }
		}
		if err := apply(); err != nil {
			reg.mu.Lock()
			reg.reqs[kr.ID] = kr // let the user try again
			reg.mu.Unlock()
			mgmtError(w, http.StatusInternalServerError, "save failed: "+err.Error())
			return
		}
		kr.done <- KeyRequestSaved
		mgmtJSON(w, http.StatusOK, map[string]any{"status": KeyRequestSaved, "role": kr.Role, "provider": kr.Provider, "name": kr.Name})
	default:
		mgmtError(w, http.StatusNotFound, "not found")
	}
}

// applyProviderAPIKey writes the key to config.toml first, then to the running agent, so a failed
// write leaves both unchanged. Running sessions are not reset: the next session uses the new key.
func (m *ManagementServer) applyProviderAPIKey(project, provider, key string) error {
	m.mu.RLock()
	e := m.engines[project]
	m.mu.RUnlock()
	if e == nil {
		return fmt.Errorf("role not found: %s", project)
	}
	ps, ok := e.agent.(ProviderSwitcher)
	if !ok {
		return fmt.Errorf("role %s has no providers", project)
	}
	if err := m.saveProviderAPIKey(project, provider, key); err != nil {
		return err
	}
	providers := append([]ProviderConfig(nil), ps.ListProviders()...)
	for i := range providers {
		if providers[i].Name == provider {
			providers[i].APIKey = key
		}
	}
	ps.SetProviders(providers)
	syncWorkspaceProviderList(e, providers)
	return nil
}

// applyDSHKey writes a DSH role's key into env variable name of the role's env: config.toml first, then the
// running agent (sessions started from now on), then the role's key file for runs outside its process
// (DSHEnvPath, only when the wizard wrote one). A failed config write leaves everything unchanged.
func (m *ManagementServer) applyDSHKey(project, name, key string) error {
	m.mu.RLock()
	e := m.engines[project]
	m.mu.RUnlock()
	if e == nil {
		return fmt.Errorf("role not found: %s", project)
	}
	dk, ok := e.agent.(DSHKeyAgent)
	if !ok {
		return fmt.Errorf("role %s does not run DSH", project)
	}
	if err := m.saveAgentEnv(project, name, key); err != nil {
		return err
	}
	dk.SetEnvVar(name, key)
	if m.wizardDataDir != "" {
		if err := updateDSHEnvFile(DSHEnvPath(m.wizardDataDir, project), name, key); err != nil {
			slog.Warn("key request: DSH key file not updated", "project", project, "env", name, "error", err)
		}
	}
	return nil
}

// updateDSHEnvFile sets name in an existing KEY=VALUE file (0600); no file = nothing to do.
func updateDSHEnvFile(path, name, value string) error {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	found := false
	for i, l := range lines {
		if k, _, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == name {
			lines[i] = name + "=" + value
			found = true
		}
	}
	if !found {
		lines = append(lines, name+"="+value)
	}
	return AtomicWriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}
