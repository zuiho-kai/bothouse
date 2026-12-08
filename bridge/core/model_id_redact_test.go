package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchModelIDsRedactsURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	// A relay can carry its key in the userinfo, the query, the fragment or a path segment.
	baseURL := "http://user:secret@" + strings.TrimPrefix(srv.URL, "http://") + "/tok-path-key/v1?api_key=k2#private"
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	// A port nothing listens on: the dial fails at once.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := l.Addr().String()
	l.Close()

	for _, tc := range []struct {
		name, baseURL, want string
		ctx                 context.Context
	}{
		{"status", baseURL, "HTTP 401", context.Background()},
		{"invalid URL", "http://user:secret@127.0.0.1:bad/v1?api_key=k2", "<invalid url>", context.Background()},
		{"request cancelled", baseURL, "request cancelled", cancelled},
		{"connection refused", "http://user:secret@" + closedAddr + "/tok-path-key/v1?api_key=k2", "connection refused or unreachable", context.Background()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := FetchModelIDs(tc.ctx, tc.baseURL, "")
			if err == nil {
				t.Fatal("expected model list request to fail")
			}
			for _, secret := range []string{"user", "secret", "api_key", "k2", "private", "tok-path-key"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("model list error leaked part of the URL (%q): %v", secret, err)
				}
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("model list error = %v, want %q", err, tc.want)
			}
			if tc.ctx == cancelled && !errors.Is(err, context.Canceled) {
				t.Errorf("model list error = %v, want context cancellation", err)
			}
		})
	}
}
