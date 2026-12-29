package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

// WizardTwitch connects Twitch chat to an existing role. OAuthID refers to a
// sign-in held by the bridge; the browser never receives the resulting tokens.
type WizardTwitch struct {
	ClientID         string `json:"client_id,omitempty"`
	ClientSecret     string `json:"client_secret,omitempty"`
	ClientSecretName string `json:"client_secret_name,omitempty"`
	AccessTokenName  string `json:"access_token_name,omitempty"`
	OAuthID          string `json:"oauth_id,omitempty"`
	Channel          string `json:"channel,omitempty"`
	AllowFrom        string `json:"allow_from,omitempty"`
}

type TwitchSetupStatus struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Fix       string `json:"fix,omitempty"`
	Account   string `json:"account,omitempty"`
	Channel   string `json:"channel,omitempty"`
	OAuthID   string `json:"oauth_id,omitempty"`
	Authorize string `json:"authorize_url,omitempty"`
}

// TwitchSetupCredentials separates values used for provider calls from the
// references that can be written back to TOML.
type TwitchSetupCredentials struct {
	ClientID, ClientSecret, AccessToken string
	ClientSecretRef, AccessTokenRef     string
}

type TwitchSetup interface {
	Begin(role string, credentials TwitchSetupCredentials) (TwitchSetupStatus, error)
	Status(oauthID string) TwitchSetupStatus
	Finish(role, oauthID string)
	Check(context.Context, string, WizardTwitch, TwitchSetupCredentials, map[string]any) (TwitchSetupStatus, map[string]any)
}

var twitchSetup TwitchSetup

func RegisterTwitchSetup(setup TwitchSetup) { twitchSetup = setup }

func (m *ManagementServer) handleSetupTwitchBegin(w http.ResponseWriter, r *http.Request) {
	if twitchSetup == nil {
		mgmtError(w, http.StatusNotFound, "Twitch is unavailable in this build")
		return
	}
	var body struct {
		Role             string `json:"role"`
		Room             string `json:"room"`
		ClientID         string `json:"client_id"`
		ClientSecret     string `json:"client_secret"`
		ClientSecretName string `json:"client_secret_name"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if m.wizardStore == nil {
		mgmtError(w, http.StatusServiceUnavailable, "wizard not configured")
		return
	}
	role := strings.TrimSpace(body.Role)
	store := m.wizardStore
	if body.Room != "" {
		if role != "" || m.token == "" || m.rooms.Store == nil || !ValidRoomName(body.Room) {
			mgmtError(w, 400, "invalid room")
			return
		}
		store = m.rooms.Store(body.Room)
		role = RoomScope(body.Room)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, "could not read the configured roles")
		return
	}
	project, found := snapshot.project(role)
	if !found {
		mgmtError(w, http.StatusBadRequest, "choose an existing role")
		return
	}
	credentials, err := twitchCredentials(m.wizardDataDir, WizardTwitch{
		ClientID: body.ClientID, ClientSecret: strings.TrimSpace(body.ClientSecret), ClientSecretName: body.ClientSecretName,
	}, project.Platforms["twitch"], false)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	status, err := twitchSetup.Begin(role, credentials)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, status)
}

func (m *ManagementServer) handleSetupTwitchStatus(w http.ResponseWriter, r *http.Request) {
	if twitchSetup == nil {
		mgmtError(w, http.StatusNotFound, "Twitch is unavailable in this build")
		return
	}
	var body struct {
		OAuthID string `json:"oauth_id"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	mgmtJSON(w, http.StatusOK, twitchSetup.Status(body.OAuthID))
}

func twitchCredentials(dataDir string, req WizardTwitch, previous map[string]any, includeAccess bool) (TwitchSetupCredentials, error) {
	var credentials TwitchSetupCredentials
	clientID, _ := previous["client_id"].(string)
	credentials.ClientID = strings.TrimSpace(req.ClientID)
	if credentials.ClientID == "" {
		credentials.ClientID = clientID
	}
	var savedClient, savedAccess string
	if credentials.ClientID == clientID {
		savedClient, _ = previous["client_secret"].(string)
		if refresh, _ := previous["refresh_token"].(string); strings.TrimSpace(refresh) == "" {
			savedAccess, _ = previous["access_token"].(string)
		}
	}
	if req.ClientSecret != "" {
		if strings.TrimSpace(req.ClientSecretName) != "" {
			return TwitchSetupCredentials{}, fmt.Errorf("provide either the Twitch client secret or its saved name")
		}
		credentials.ClientSecret = req.ClientSecret
	} else {
		clientSecret, clientRef, err := resolveTwitchCredential(dataDir, req.ClientSecretName, savedClient)
		if err != nil {
			return TwitchSetupCredentials{}, fmt.Errorf("Twitch client secret: %w", err)
		}
		credentials.ClientSecret, credentials.ClientSecretRef = clientSecret, clientRef
	}
	if includeAccess && req.OAuthID == "" {
		accessToken, tokenRef, err := resolveTwitchCredential(dataDir, req.AccessTokenName, savedAccess)
		if err != nil {
			return TwitchSetupCredentials{}, fmt.Errorf("Twitch access token: %w", err)
		}
		credentials.AccessToken, credentials.AccessTokenRef = accessToken, tokenRef
	}
	return credentials, nil
}

func resolveTwitchCredential(dataDir, name, saved string) (value, ref string, err error) {
	name = strings.TrimSpace(name)
	if name != "" {
		if err := ValidSecretName(name); err != nil {
			return "", "", fmt.Errorf("enter the name created by bothouse secret ask")
		}
		ref = SecretRef(name)
		saved = ref
	}
	value, missingEnv, emptyEnv := expandEnvRefs(saved)
	if missingEnv != "" || emptyEnv != "" {
		return "", "", fmt.Errorf("the configured environment variable has no value")
	}
	if strings.Contains(value, "${secret:") {
		store, err := LoadSecretStore(SecretStorePath(dataDir))
		if err != nil {
			return "", "", fmt.Errorf("could not read the local secret store")
		}
		var missing []string
		value, missing = ResolveSecretRefs(value, store)
		if len(missing) != 0 || strings.Contains(value, "${secret:") {
			return "", "", fmt.Errorf("store the referenced value with bothouse secret ask")
		}
	}
	value = strings.TrimSpace(value)
	if name != "" && value == "" {
		return "", "", fmt.Errorf("the named secret is empty")
	}
	return value, ref, nil
}

func applyTwitchSetup(ctx context.Context, env WizardEnv, req WizardRequest, res *WizardResult, fail func(string, error) *WizardResult) *WizardResult {
	if twitchSetup == nil {
		return fail("twitch", fmt.Errorf("this bothouse build does not include Twitch"))
	}
	if req.AppendOnly {
		return fail("twitch", fmt.Errorf("omit append_only when connecting Twitch to an existing role"))
	}
	if req.Twitch == nil || len(req.Roles) != 1 || strings.TrimSpace(req.Roles[0].ReuseProject) == "" {
		return fail("twitch", fmt.Errorf("Twitch setup needs one existing role in roles[].reuse_project"))
	}
	settings := *req.Twitch
	settings.ClientSecret = strings.TrimSpace(settings.ClientSecret)
	if settings.ClientSecret != "" && settings.OAuthID == "" {
		return fail("twitch", fmt.Errorf("sign in with Twitch to use a new client secret"))
	}
	if settings.OAuthID != "" && settings.AccessTokenName != "" {
		return fail("twitch", fmt.Errorf("choose a Twitch sign-in or a stored access token"))
	}
	role := strings.TrimSpace(req.Roles[0].ReuseProject)
	snapshot, err := env.Store.Snapshot()
	if err != nil {
		return fail("config", err)
	}
	project, found := snapshot.project(role)
	if !found {
		return fail("roles", fmt.Errorf("role %q was not found; choose an existing role", role))
	}
	previous := project.Platforms["twitch"]
	credentials, err := twitchCredentials(env.DataDir, settings, previous, true)
	if err != nil {
		return fail("twitch", err)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	status, options := twitchSetup.Check(probeCtx, role, settings, credentials, previous)
	res.Twitch = &status
	switch status.Code {
	case "ready", "already_connected", "settings_ready":
	default:
		res.NeedsUserAction = true
		res.Warnings = append(res.Warnings, WizardWarning{
			Code: status.Code, Project: role, Blocking: true, Message: status.Message, Fix: status.Fix,
		})
		return fail("twitch", fmt.Errorf("%s", status.Message))
	}
	addStep(res, "twitch", nil, status.Message)
	if req.DryRun {
		res.OK = true
		return res
	}
	var undo func() error
	res.ConfigBackup, err = env.Store.ApplyProjects(func(current WizardSnapshot) ([]WizardProjectWrite, error) {
		roleNow, found := current.project(role)
		if !found {
			return nil, fmt.Errorf("role %q was removed while checking Twitch", role)
		}
		if !reflect.DeepEqual(previous, roleNow.Platforms["twitch"]) {
			return nil, fmt.Errorf("Twitch settings changed during the connection check; try again")
		}
		if settings.ClientSecret != "" {
			name := "twitch-client-secret-" + strings.ToLower(rand.Text())
			var err error
			undo, err = PutSecret(SecretStorePath(env.DataDir), name, SecretEntry{
				Value: credentials.ClientSecret, Desc: "Twitch client secret", Project: role, SavedAt: time.Now(),
			})
			if err != nil {
				return nil, fmt.Errorf("store Twitch client secret: %w", err)
			}
			options["client_secret"] = SecretRef(name)
		}
		return []WizardProjectWrite{{Name: role, PlatformType: "twitch", Options: options, EnablePlatform: true}}, nil
	})
	if err != nil {
		if undo != nil {
			if undoErr := undo(); undoErr != nil {
				err = errors.Join(err, fmt.Errorf("roll back Twitch client secret: %w", undoErr))
			}
		}
		return fail("config", err)
	}
	if settings.OAuthID != "" {
		twitchSetup.Finish(role, settings.OAuthID)
	}
	res.OK, res.Saved, res.RestartRequired = true, true, true
	return res
}
