package claudecode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOAuthAccessTokenFromCredentialsFile(t *testing.T) {
	dir := t.TempDir()
	write := func(exp time.Time) {
		body := fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"tok","expiresAt":%d}}`, exp.UnixMilli())
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(time.Now().Add(time.Hour))
	if got := oauthAccessToken(context.Background(), dir); got != "tok" {
		t.Fatalf("token = %q", got)
	}
	write(time.Now().Add(-time.Minute))
	if got := oauthAccessToken(context.Background(), dir); got != "" {
		t.Fatalf("expired token used: %q", got)
	}
	if got := oauthAccessToken(context.Background(), t.TempDir()); got != "" {
		t.Fatalf("custom dir without credentials read the keychain: %q", got)
	}
}
