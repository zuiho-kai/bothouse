package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTwitchSetupStoresPastedSecretOnlyOnSave(t *testing.T) {
	adapter := &twitchSetupFixture{}
	previous := twitchSetup
	twitchSetup = adapter
	t.Cleanup(func() { twitchSetup = previous })

	store := newMemStore()
	store.order = []string{"streamer"}
	store.projects["streamer"] = &WizardProjectWrite{
		Name: "streamer", AgentType: "codex", PlatformType: "twitch",
		Options: map[string]any{"client_id": "fixtureclient", "client_secret": SecretRef("missing-old-secret")},
	}
	dataDir := t.TempDir()
	manager := &ManagementServer{wizardStore: store, wizardDataDir: dataDir}
	const secret = "pasted-twitch-test-secret"
	rec := httptest.NewRecorder()
	manager.handleSetupTwitchBegin(rec, httptest.NewRequest(http.MethodPost, "/api/v1/setup/twitch/begin",
		strings.NewReader(`{"role":"streamer","client_id":"fixtureclient","client_secret":"`+secret+`"}`)))
	if rec.Code != http.StatusOK || adapter.credentials.ClientSecret != secret || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("Twitch sign-in must accept a pasted secret without returning it (HTTP %d)", rec.Code)
	}

	// Use the browser's request shape on both Test connection and Save.
	var req WizardRequest
	if err := json.Unmarshal([]byte(`{"platform":"twitch","roles":[{"reuse_project":"streamer"}],"twitch":{"client_id":"fixtureclient","client_secret":"`+secret+`","oauth_id":"fixture-grant"},"dry_run":true}`), &req); err != nil {
		t.Fatal(err)
	}
	env := WizardEnv{Store: store, DataDir: dataDir}
	path := SecretStorePath(dataDir)
	if result := ApplyWizard(t.Context(), env, req); !result.OK || result.Saved || store.batches != 0 {
		t.Fatal("testing the connection must use the pasted secret without saving")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("sign-in and dry run must not create a secret store: %v", err)
	}

	req.DryRun = false
	env.Store = failTwitchProjectWrite{store}
	if result := ApplyWizard(t.Context(), env, req); result.OK || result.Saved || adapter.finished {
		t.Fatal("a failed config save must leave the sign-in available to retry")
	}
	secrets, err := LoadSecretStore(path)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("failed config save left a secret behind: count %d, error %v", len(secrets), err)
	}

	env.Store = store
	result := ApplyWizard(t.Context(), env, req)
	if !result.OK || !result.Saved || !adapter.finished {
		t.Fatal("saving should complete the Twitch sign-in")
	}
	payload, err := json.Marshal(result)
	if err != nil || strings.Contains(string(payload), secret) {
		t.Fatal("the setup response must not return the client secret")
	}
	secrets, err = LoadSecretStore(path)
	if err != nil || len(secrets) != 1 {
		t.Fatalf("expected one saved client secret: count %d, error %v", len(secrets), err)
	}
	ref, _ := store.projects["streamer"].Options["client_secret"].(string)
	resolved, missing := ResolveSecretRefs(ref, secrets)
	if !strings.HasPrefix(ref, "${secret:") || resolved != secret || len(missing) != 0 {
		t.Fatal("Twitch config must contain a reference to the pasted client secret")
	}
}

type twitchSetupFixture struct {
	credentials TwitchSetupCredentials
	finished    bool
}

func (s *twitchSetupFixture) Begin(_ string, credentials TwitchSetupCredentials) (TwitchSetupStatus, error) {
	s.credentials = credentials
	return TwitchSetupStatus{Code: "pending", OAuthID: "fixture-grant"}, nil
}

type failTwitchProjectWrite struct{ *memStore }

func (s failTwitchProjectWrite) ApplyProjects(plan func(WizardSnapshot) ([]WizardProjectWrite, error)) (string, error) {
	snapshot, err := s.Snapshot()
	if err != nil {
		return "", err
	}
	if _, err := plan(snapshot); err != nil {
		return "", err
	}
	return "", errors.New("simulated write failure")
}

func (s *twitchSetupFixture) Status(string) TwitchSetupStatus {
	return TwitchSetupStatus{Code: "authorized"}
}

func (s *twitchSetupFixture) Finish(_, _ string) { s.finished = true }

func (s *twitchSetupFixture) Check(_ context.Context, _ string, req WizardTwitch, credentials TwitchSetupCredentials, _ map[string]any) (TwitchSetupStatus, map[string]any) {
	if req.OAuthID != "fixture-grant" || credentials != s.credentials {
		return TwitchSetupStatus{Code: "sign_in_required", Message: "Wrong sign-in credentials"}, nil
	}
	return TwitchSetupStatus{Code: "ready"}, map[string]any{"client_id": credentials.ClientID}
}
