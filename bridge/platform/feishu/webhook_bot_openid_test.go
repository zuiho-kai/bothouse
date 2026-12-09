package feishu

import (
	"net/http"
	"net/http/httptest"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"

	"github.com/chenhg5/cc-connect/core"
)

// Webhook mode (encrypt_key set) must also learn the bot open_id, otherwise group
// @-mention filtering is skipped and the bot answers every group message.
func TestStartWebhookModeFetchesBotOpenID(t *testing.T) {
	const appID = "cli_webhook_openid"
	const appSecret = "secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeJSON(t, w, map[string]any{"code": 0, "msg": "success", "expire": 7200, "tenant_access_token": "tok"})
		case "/open-apis/bot/v3/info":
			writeJSON(t, w, map[string]any{"code": 0, "bot": map[string]any{"open_id": "ou_bot"}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	p := &Platform{
		platformName: "feishu",
		domain:       srv.URL,
		appID:        appID,
		appSecret:    appSecret,
		encryptKey:   "enc-key",
		port:         "0",
		callbackPath: "/feishu/webhook",
		dedup:        &core.MessageDedup{},
		client: lark.NewClient(appID, appSecret,
			lark.WithOpenBaseUrl(srv.URL),
			lark.WithHttpClient(srv.Client()),
		),
	}
	if err := p.Start(func(core.Platform, *core.Message) {}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer p.Stop()

	if got := p.getBotOpenID(); got != "ou_bot" {
		t.Fatalf("botOpenID = %q, want %q (webhook mode must fetch it)", got, "ou_bot")
	}
}
