package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestYouTubeSetupChecksBeforeSavingAndKeepsStoredCredentials(t *testing.T) {
	original := checkYouTubeSetup
	t.Cleanup(func() { checkYouTubeSetup = original })
	const viewer = "UCaaaaaaaaaaaaaaaaaaaaaa"
	const credential = "sample-private-credential"
	const broadcast = "tt7u8k19TAA"
	checkCode := "waiting_for_stream"
	checkYouTubeSetup = func(_ context.Context, key, link, _ string, viewers string) (YouTubeSetupStatus, string) {
		if key != credential || link != broadcast || viewers != viewer {
			t.Error("probe did not use the selected broadcast, saved credential, and viewer list")
		}
		return YouTubeSetupStatus{Code: checkCode, VideoID: broadcast, Message: "scheduled broadcast"}, viewer
	}

	store := newMemStore()
	store.seeded = true
	store.order = []string{"streamer"}
	ref := SecretRef("youtube-key")
	store.projects["streamer"] = &WizardProjectWrite{
		Name: "streamer", AgentType: "codex", PlatformType: "youtube",
		Options: map[string]any{"api_key": ref, "allow_from": viewer, "video_id": "old-video"},
	}
	env := WizardEnv{Store: store, DataDir: t.TempDir()}
	if _, err := PutSecret(SecretStorePath(env.DataDir), "youtube-key", SecretEntry{Value: credential}); err != nil {
		t.Fatal(err)
	}
	req := WizardRequest{
		Platform: "youtube", Roles: []WizardRole{{ReuseProject: "streamer"}},
		YouTube: &WizardYouTube{Broadcast: broadcast}, DryRun: true,
	}
	preview := ApplyWizard(context.Background(), env, req)
	if !preview.OK || preview.Saved || preview.YouTube.Code != "waiting_for_stream" || store.batches != 0 {
		t.Fatalf("unexpected preview: %+v, writes: %d", preview, store.batches)
	}

	req.DryRun = false
	checkCode = "api_key_rejected"
	blocked := ApplyWizard(context.Background(), env, req)
	if blocked.OK || blocked.Saved || !blocked.NeedsUserAction || store.batches != 0 {
		t.Fatalf("invalid setup wrote config: %+v, writes: %d", blocked, store.batches)
	}

	checkCode = "waiting_for_stream"
	saved := ApplyWizard(context.Background(), env, req)
	if !saved.OK || !saved.Saved || !saved.RestartRequired || store.batches != 1 {
		t.Fatalf("unexpected save: %+v, writes: %d", saved, store.batches)
	}
	if p := store.projects["streamer"]; p.AgentType != "codex" || p.Options["video_id"] != broadcast || p.Options["api_key"] != ref {
		t.Error("saving a new broadcast must preserve the role and the secret reference")
	}
	payload, err := json.Marshal(saved)
	if err != nil || strings.Contains(string(payload), credential) {
		t.Fatal("setup result must serialize without the API key")
	}
}

func TestYouTubeSetupStoresTypedKeyOnlyAfterSuccessfulProbe(t *testing.T) {
	original := checkYouTubeSetup
	t.Cleanup(func() { checkYouTubeSetup = original })
	const key = "typed-private-key"
	checkYouTubeSetup = func(_ context.Context, apiKey, broadcast, _ string, allowFrom string) (YouTubeSetupStatus, string) {
		if apiKey != key || allowFrom != "all" {
			t.Fatal("connection check did not use the supplied key and viewer access")
		}
		return YouTubeSetupStatus{Code: "ready", VideoID: broadcast}, allowFrom
	}
	store := newMemStore()
	store.order = []string{"streamer"}
	store.projects["streamer"] = &WizardProjectWrite{Name: "streamer", AgentType: "codex", Options: map[string]any{}}
	env := WizardEnv{Store: store, DataDir: t.TempDir()}
	req := WizardRequest{
		Platform: "youtube", Roles: []WizardRole{{ReuseProject: "streamer"}},
		YouTube: &WizardYouTube{Broadcast: "tt7u8k19TAA", APIKey: key, AllowFrom: "all"}, DryRun: true,
	}
	preview := ApplyWizard(context.Background(), env, req)
	if !preview.OK || preview.Saved || store.batches != 0 {
		t.Fatalf("unexpected preview: %+v, writes: %d", preview, store.batches)
	}
	path := SecretStorePath(env.DataDir)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("dry run created the secret store: %v", err)
	}

	req.DryRun = false
	env.Store = failYouTubeWizardWrite{store}
	failed := ApplyWizard(context.Background(), env, req)
	secrets, err := LoadSecretStore(path)
	if failed.OK || failed.Saved || err != nil || len(secrets) != 0 {
		t.Fatalf("failed config save should roll back the stored key: result %+v, error %v, secret count %d", failed, err, len(secrets))
	}

	env.Store = store
	saved := ApplyWizard(context.Background(), env, req)
	if !saved.OK || !saved.Saved {
		t.Fatalf("unexpected save: %+v", saved)
	}
	secrets, err = LoadSecretStore(path)
	if err != nil || len(secrets) != 1 {
		t.Fatalf("error %v, secret count %d", err, len(secrets))
	}
	ref, _ := store.projects["streamer"].Options["api_key"].(string)
	resolved, missing := ResolveSecretRefs(ref, secrets)
	if ref == key || resolved != key || len(missing) != 0 {
		t.Fatal("config must contain a reference to the typed key")
	}
}

type failYouTubeWizardWrite struct{ *memStore }

func (s failYouTubeWizardWrite) ApplyProjects(plan func(WizardSnapshot) ([]WizardProjectWrite, error)) (string, error) {
	snapshot, err := s.Snapshot()
	if err != nil {
		return "", err
	}
	if _, err := plan(snapshot); err != nil {
		return "", err
	}
	return "", errors.New("simulated write failure")
}
