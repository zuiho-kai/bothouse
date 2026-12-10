package core

// "bothouse secret ask" (#secure-input): the general key request. See management_key_request.go for
// the shared flow (popup, panel dialog, phone, timeout, cancel) and secret_store.go for where the
// value goes and how it is used by name.

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"
)

// KeyRequestKindSecret marks a key request made by "bothouse secret ask".
const KeyRequestKindSecret = "secret"

const maxSecretDescRunes = 500

func (m *ManagementServer) createSecretRequest(w http.ResponseWriter, r *http.Request, name, desc, project, env string, timeoutSec int) {
	if err := ValidSecretName(name); err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	if desc == "" {
		mgmtError(w, http.StatusBadRequest, "desc is required: tell the user what the value is and what it is for (it is shown above the input box)")
		return
	}
	if utf8.RuneCountInString(desc) > maxSecretDescRunes {
		mgmtError(w, http.StatusBadRequest, fmt.Sprintf("desc is longer than %d characters", maxSecretDescRunes))
		return
	}
	if m.secretDataDir == "" {
		mgmtError(w, http.StatusServiceUnavailable, "this bridge has no secret store (no data dir)")
		return
	}
	kr := &keyRequest{Kind: KeyRequestKindSecret, Name: name, Desc: desc, Project: project, done: make(chan string, 1)}
	if project != "" {
		m.mu.RLock()
		e := m.engines[project]
		m.mu.RUnlock()
		if e == nil {
			mgmtError(w, http.StatusNotFound, fmt.Sprintf("role not found: %s", project))
			return
		}
		kr.Role = e.DisplayName()
	}
	if env != "" {
		if !ValidEnvVarName(env) {
			mgmtError(w, http.StatusBadRequest, fmt.Sprintf("env %q is not a variable name (letters, digits, _)", env))
			return
		}
		if project == "" {
			mgmtError(w, http.StatusBadRequest, "--env needs the role whose env gets the variable (--project, or run it from a role)")
			return
		}
		if m.saveAgentEnv == nil {
			mgmtError(w, http.StatusServiceUnavailable, "this bridge cannot write a role's env")
			return
		}
		kr.Env = env
	}
	m.waitKeyRequest(w, r, kr, timeoutSec)
}

// applySecret stores the typed value under kr.Name, then, with kr.Env set, writes
// kr.Env = "${secret:Name}" into the role's config env and gives the role's new sessions the value.
// A failed config write puts the store back as it was.
func (m *ManagementServer) applySecret(kr *keyRequest, value string) error {
	undo, err := PutSecret(SecretStorePath(m.secretDataDir), kr.Name, SecretEntry{
		Value: value, Desc: kr.Desc, Project: kr.Project, SavedAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	if kr.Env == "" {
		return nil
	}
	m.mu.RLock()
	e := m.engines[kr.Project]
	m.mu.RUnlock()
	if e == nil {
		err = fmt.Errorf("role not found: %s", kr.Project)
	} else {
		err = m.saveAgentEnv(kr.Project, kr.Env, SecretRef(kr.Name))
	}
	if err != nil {
		if uerr := undo(); uerr != nil {
			slog.Warn("secret request: store not rolled back", "name", kr.Name, "error", uerr)
		}
		return err
	}
	setLiveSecretEnv(e, kr.Env, value)
	return nil
}
