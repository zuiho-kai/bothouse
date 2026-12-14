package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// WizardYouTube configures public livestream chat on an existing role.
type WizardYouTube struct {
	Broadcast    string `json:"broadcast,omitempty"`
	ChannelID    string `json:"channel_id,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
	APIKeySecret string `json:"api_key_secret,omitempty"`
	AllowFrom    string `json:"allow_from,omitempty"`
}

// YouTubeSetupStatus describes the broadcast and connection check without credentials.
type YouTubeSetupStatus struct {
	Code      string `json:"code"`
	VideoID   string `json:"video_id,omitempty"`
	ChannelID string `json:"channel_id,omitempty"`
	Title     string `json:"title,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Message   string `json:"message"`
	Fix       string `json:"fix,omitempty"`
}

var checkYouTubeSetup func(context.Context, string, string, string, string) (YouTubeSetupStatus, string)

// RegisterYouTubeSetupCheck lets the adapter share its API client with setup.
func RegisterYouTubeSetupCheck(check func(context.Context, string, string, string, string) (YouTubeSetupStatus, string)) {
	checkYouTubeSetup = check
}

func applyYouTubeSetup(ctx context.Context, env WizardEnv, req WizardRequest, res *WizardResult, fail func(string, error) *WizardResult) *WizardResult {
	if checkYouTubeSetup == nil {
		return fail("youtube", errors.New("this bothouse build does not include YouTube Live"))
	}
	if req.YouTube == nil || (strings.TrimSpace(req.YouTube.Broadcast) == "" && strings.TrimSpace(req.YouTube.ChannelID) == "") {
		return fail("youtube.broadcast", errors.New("enter a YouTube channel ID, livestream link, or video ID"))
	}
	if req.AppendOnly || len(req.Roles) != 1 || req.Roles[0].ReuseProject == "" {
		return fail("roles", errors.New("select one existing role for YouTube Live using reuse_project, with append_only off"))
	}
	role := req.Roles[0].ReuseProject
	snapshot, err := env.Store.Snapshot()
	if err != nil {
		return fail("config", err)
	}
	project, found := snapshot.project(role)
	if !found {
		return fail("roles", fmt.Errorf("role %q was not found; select an existing role", role))
	}

	settings := *req.YouTube
	settings.APIKey = strings.TrimSpace(settings.APIKey)
	settings.AllowFrom = strings.TrimSpace(settings.AllowFrom)
	secretPath := SecretStorePath(env.DataDir)
	saved := project.Platforms["youtube"]
	storedKey, _ := saved["api_key"].(string)
	storedViewers, _ := saved["allow_from"].(string)
	key, ref, err := resolveYouTubeSetupKey(secretPath, settings, storedKey)
	if err != nil {
		return fail("youtube.api_key", err)
	}
	viewers := settings.AllowFrom
	if viewers == "" {
		viewers, _, _ = expandEnvRefs(storedViewers)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	status, allowed := checkYouTubeSetup(probeCtx, key, settings.Broadcast, settings.ChannelID, viewers)
	cancel()
	res.YouTube = &status
	if status.Code != "ready" && status.Code != "waiting_for_stream" {
		res.NeedsUserAction = true
		res.Warnings = append(res.Warnings, WizardWarning{
			Code: status.Code, Project: role, Blocking: true, Message: status.Message, Fix: status.Fix,
		})
		return fail("youtube", errors.New(status.Message))
	}
	addStep(res, "youtube", nil, status.Message)
	if req.DryRun {
		res.OK = true
		return res
	}

	var undo func() error
	res.ConfigBackup, err = env.Store.ApplyProjects(func(current WizardSnapshot) ([]WizardProjectWrite, error) {
		p, found := current.project(role)
		if !found {
			return nil, fmt.Errorf("role %q was removed while testing the connection", role)
		}
		currentOptions := p.Platforms["youtube"]
		currentKey, _ := currentOptions["api_key"].(string)
		currentViewers, _ := currentOptions["allow_from"].(string)
		if (settings.APIKey == "" && ref == "" && currentKey != storedKey) ||
			(settings.AllowFrom == "" && currentViewers != storedViewers) {
			return nil, errors.New("the YouTube settings changed during the connection check; try again")
		}
		if settings.APIKey != "" {
			name := "youtube-api-key-" + strings.ToLower(rand.Text())
			var err error
			undo, err = PutSecret(secretPath, name, SecretEntry{
				Value: key, Desc: "YouTube Data API key", Project: role, SavedAt: time.Now(),
			})
			if err != nil {
				return nil, fmt.Errorf("store YouTube API key: %w", err)
			}
			ref = SecretRef(name)
		}
		// Clear the old mode's option when changing how the role joins a broadcast.
		options := map[string]any{"video_id": status.VideoID, "channel_id": status.ChannelID}
		if settings.AllowFrom != "" {
			options["allow_from"] = allowed
		}
		if ref != "" {
			options["api_key"] = ref
		}
		return []WizardProjectWrite{{Name: role, PlatformType: "youtube", Options: options, EnablePlatform: true}}, nil
	})
	if err != nil {
		if undo != nil {
			if undoErr := undo(); undoErr != nil {
				err = errors.Join(err, fmt.Errorf("roll back the YouTube API key: %w", undoErr))
			}
		}
		return fail("config", err)
	}
	res.OK, res.Saved, res.RestartRequired = true, true, true
	return res
}

func resolveYouTubeSetupKey(path string, settings WizardYouTube, stored string) (key, ref string, err error) {
	rawKey := settings.APIKey
	name := strings.TrimSpace(settings.APIKeySecret)
	if rawKey != "" && name != "" {
		return "", "", errors.New("provide either a YouTube API key or a secret name")
	}
	if rawKey != "" {
		return rawKey, "", nil
	}
	value := stored
	if name != "" {
		if err := ValidSecretName(name); err != nil {
			return "", "", errors.New("invalid YouTube API key secret name; use the name from bothouse secret ask")
		}
		ref = SecretRef(name)
		value = ref
	}
	value, _, _ = expandEnvRefs(value)
	if strings.Contains(value, "${secret:") {
		secrets, err := LoadSecretStore(path)
		if err != nil {
			return "", "", fmt.Errorf("read YouTube API key from secret store: %w", err)
		}
		var missing []string
		value, missing = ResolveSecretRefs(value, secrets)
		if name != "" && (len(missing) > 0 || strings.TrimSpace(value) == "") {
			return "", "", errors.New("the named YouTube API key secret is empty or missing; save it with bothouse secret ask")
		}
	}
	if strings.TrimSpace(value) == "" {
		value = os.Getenv("YOUTUBE_API_KEY")
	}
	return value, ref, nil
}
