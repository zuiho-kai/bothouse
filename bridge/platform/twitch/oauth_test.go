package twitch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestTwitchRefreshesAtStartupAndAfterUnauthorized(t *testing.T) {
	for _, secret := range []string{"", "fixture-secret"} {
		name := "public"
		if secret != "" {
			name = "confidential"
		}
		t.Run(name, func(t *testing.T) {
			var refreshes, validations atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					if err := r.ParseForm(); err != nil {
						t.Errorf("parse refresh form: %v", err)
					}
					if r.Method != http.MethodPost || r.Form.Get("client_id") != "fixture-app" ||
						r.Form.Get("grant_type") != "refresh_token" ||
						r.Form.Get("refresh_token") != fmt.Sprintf("refresh+%d/=", refreshes.Load()) ||
						r.Form.Get("client_secret") != secret || r.Form.Has("client_secret") != (secret != "") {
						t.Error("incorrect Twitch refresh request")
					}
					index := refreshes.Add(1)
					fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh+%d/="}`, index, index)
				case "/validate":
					validation := validations.Add(1)
					if r.Header.Get("Authorization") != fmt.Sprintf("OAuth access-%d", refreshes.Load()) {
						t.Error("Twitch validation used the wrong access token")
					}
					if validation == 2 {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					fmt.Fprint(w, `{"client_id":"fixture-app","user_id":"42","scopes":["user:read:chat"],"expires_in":20}`)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer srv.Close()

			var saves [][2]string
			src := &source{
				clientID: "fixture-app", userID: "42", clientSecret: secret, refreshToken: "refresh+0/=",
				tokenURL: srv.URL + "/token", validationURL: srv.URL + "/validate", httpClient: srv.Client(),
				saveRefreshToken: func(old, next string) error {
					saves = append(saves, [2]string{old, next})
					return nil
				},
			}
			for _, renewed := range []bool{false, true} {
				delay, gotRenewed, err := src.ensureToken(t.Context())
				if err != nil || delay != 21*time.Second || gotRenewed != renewed {
					t.Fatalf("verify authorization = (%v, %t, %v), want (21s, %t, nil)", delay, gotRenewed, err, renewed)
				}
			}
			if want := [][2]string{{"refresh+0/=", "refresh+1/="}, {"refresh+1/=", "refresh+2/="}}; !reflect.DeepEqual(saves, want) {
				t.Fatalf("saved grants = %v, want %v", saves, want)
			}
			if src.token != "access-2" {
				t.Fatal("the new access token was not available in memory")
			}
		})
	}
}

func TestTwitchRetriesSavingRotationWithoutReusingConsumedToken(t *testing.T) {
	var exchanges atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/validate" {
			fmt.Fprint(w, `{"client_id":"fixture-app","user_id":"42","scopes":["user:read:chat"]}`)
			return
		}
		exchanges.Add(1)
		fmt.Fprint(w, `{"access_token":"memory-only","refresh_token":"new-refresh"}`)
	}))
	defer srv.Close()

	offline := errors.New("fixture config is read-only")
	saves := 0
	src := &source{
		clientID: "fixture-app", userID: "42", refreshToken: "old-refresh",
		tokenURL: srv.URL + "/token", validationURL: srv.URL + "/validate", httpClient: srv.Client(),
		saveRefreshToken: func(old, next string) error {
			if old != "old-refresh" || next != "new-refresh" {
				t.Error("unexpected token rotation")
			}
			saves++
			if saves == 1 {
				return offline
			}
			return nil
		},
	}
	if _, _, err := src.ensureToken(t.Context()); !errors.Is(err, offline) {
		t.Fatalf("first exchange error = %v", err)
	}
	if _, _, err := src.ensureToken(t.Context()); err != nil {
		t.Fatalf("retry after write failure: %v", err)
	}
	if exchanges.Load() != 1 || saves != 2 {
		t.Fatalf("exchanges = %d, saves = %d, want 1 and 2", exchanges.Load(), saves)
	}
}

func TestTwitchRejectedRefreshDoesNotExposeCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"message":"fixture-sensitive-refresh-token"}`)
	}))
	defer srv.Close()
	src := &source{tokenURL: srv.URL, httpClient: srv.Client(), refreshToken: "fixture-sensitive-refresh-token"}
	err := src.Run(context.Background(), func() { t.Error("reported ready") }, func(_ livestream.Message) {})
	if !errors.Is(err, errTwitchConfiguration) || strings.Contains(err.Error(), "fixture-sensitive-refresh-token") {
		t.Fatalf("refresh rejection = %v, want a sanitized permanent configuration error", err)
	}
}

func TestTwitchExchangeWithUnchangedRefreshTokenSkipsConfigWrite(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"memory-only","refresh_token":"same-refresh"}`)
	}))
	defer srv.Close()
	src := &source{
		tokenURL: srv.URL, httpClient: srv.Client(), refreshToken: "same-refresh",
		saveRefreshToken: func(_, _ string) error {
			t.Error("unchanged refresh token triggered a config write")
			return nil
		},
	}
	if err := src.refreshAccessToken(t.Context()); err != nil || src.token != "memory-only" {
		t.Fatalf("exchange did not keep the access token in memory: %v", err)
	}
}
