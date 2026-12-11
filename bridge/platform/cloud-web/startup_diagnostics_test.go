package cloudweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/core"
)

type startupFailingAgent struct{ err error }

func (a startupFailingAgent) Name() string { return "test-agent" }
func (a startupFailingAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return nil, a.err
}
func (a startupFailingAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (a startupFailingAgent) Stop() error { return nil }

type startupReplyTransport struct {
	ackingTransport
	replies chan string
}

func (p *startupReplyTransport) Send(ctx context.Context, frame map[string]any) error {
	if frame["type"] == "reply" {
		p.replies <- fmt.Sprint(frame["content"])
		return nil
	}
	return p.ackingTransport.Send(ctx, frame)
}

func captureAgentStartupDiagnostics(t *testing.T, startupErr error) (reply, bridgeLog, eventError string) {
	t.Helper()
	dir := t.TempDir()
	logFile, err := os.Create(filepath.Join(dir, "bridge.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logFile.Close() })
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logFile, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	tp := &startupReplyTransport{replies: make(chan string, 4)}
	p := &Platform{name: "cloud_web", tp: tp, replyCtxs: map[string]string{}}
	e := core.NewEngine("test-project", startupFailingAgent{startupErr}, []core.Platform{p}, filepath.Join(dir, "sessions.json"), core.LangEnglish)
	e.SetDataDir(dir)
	events := make(chan core.HookEvent, 1)
	hookServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event core.HookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		events <- event
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(hookServer.Close)
	async := false
	e.SetHooks(core.NewHookManager("test-project", []core.HookConfig{{
		Event: string(core.HookEventError), Type: "http", URL: hookServer.URL, Async: &async,
	}}, "", "", ""))
	t.Cleanup(func() { _ = e.Stop() })
	rc := replyContext{SessionKey: "cloud_web:test-room", ReplyCtx: "test-room"}
	e.ReceiveMessage(p, &core.Message{
		SessionKey: rc.SessionKey, Platform: p.name, MessageID: "test-message",
		UserID: "test-user", Content: "hello", ReplyCtx: rc,
	})

	select {
	case reply = <-tp.replies:
	case <-time.After(8 * time.Second):
		t.Fatal("no reply frame reached the cloud-web transport")
	}
	logBytes, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.Event != core.HookEventError || event.SessionKey != rc.SessionKey {
			t.Fatal("startup error hook received incorrect event metadata")
		}
		eventError = event.Error
	case <-time.After(8 * time.Second):
		t.Fatal("startup error hook received no event")
	}
	return reply, string(logBytes), eventError
}

func TestAgentStartupFailureRedactsCloudWebReplyAndLog(t *testing.T) {
	const user = "fake-url-user"
	const password = "fake-url-password"
	const query = "fake-query-value"
	const bearer = "fake-header-value"
	const bareBearer = "fake-bare-bearer"
	const apiKey = "fake-api-key-value"
	const secretStart = "fake-quoted-start"
	const secretEnd = "fake-quoted-end"
	const secret = secretStart + ` \"quoted\" ` + secretEnd
	const cause = "startup handshake rejected"
	const maskedURL = "https://***@relay.example.invalid/?token=***&mode=local"
	const endpoint = "https://" + user + ":" + password + "@relay.example.invalid/?token=" + query + "&mode=local"
	const rpcPrefix = "codex app-server initialize: "
	prefix := "launch failed: " + strings.Repeat("目录/é/", 30000)
	upstream := prefix + "\nOPENAI_API_KEY=" + apiKey + ", Bearer " + bareBearer +
		`, "client_secret": "` + secret + `"` + "\n" + endpoint + "\nAuthorization: Bearer " + bearer + "\n" + cause
	startupErr := fmt.Errorf("%s%w", rpcPrefix, errors.New(upstream))
	reply, bridgeLog, eventError := captureAgentStartupDiagnostics(t, startupErr)
	for i, credential := range []string{user, password, query, bearer, bareBearer, apiKey, secretStart, secretEnd} {
		inReply, inLog := strings.Contains(reply, credential), strings.Contains(bridgeLog, credential)
		if inReply || inLog {
			t.Errorf("synthetic credential %d leaked (reply=%t, log=%t)", i, inReply, inLog)
		}
	}
	title, hint, _ := strings.Cut(reply, "\n")
	_, summary, _ := strings.Cut(title, "：")
	if summaryRunes, replyRunes := utf8.RuneCountInString(summary), utf8.RuneCountInString(reply); summaryRunes != 200 || replyRunes > 450 {
		t.Errorf("startup reply length: summary=%d runes, full reply=%d runes", summaryRunes, replyRunes)
	}
	if !strings.Contains(summary, maskedURL+" Authorization: Bearer *** "+cause) ||
		!strings.Contains(hint, "bothouse daemon logs") || !strings.Contains(hint, "failed to start interactive session") {
		t.Error("reply frame omitted the masked credentials, final cause, or log hint")
	}
	wantLog := rpcPrefix + prefix + "\nOPENAI_API_KEY=***, Bearer ***, \"client_secret\": ***\n" +
		maskedURL + "\nAuthorization: Bearer ***\n" + cause
	if !strings.Contains(bridgeLog, strconv.Quote(wantLog)) || !strings.Contains(bridgeLog, "session_key=cloud_web:test-room") {
		t.Error("bridge log omitted the complete masked diagnostic or session key")
	}
	if eventError != "failed to start session: "+wantLog {
		t.Error("startup error hook omitted the complete masked diagnostic")
	}
	t.Logf("input=%d runes, reply=%d runes", utf8.RuneCountInString(startupErr.Error()), utf8.RuneCountInString(reply))
}

func TestAgentStartupFailureRedactsPlainAPIKeyAndPreservesTokenStatus(t *testing.T) {
	const rpcPrefix = "codex app-server initialize: "
	const fakeAPIKey = "fake-plain-api-key-value"
	for _, tt := range []struct {
		name  string
		input string
		want  string
	}{
		{"plain API key", "API key: " + fakeAPIKey, "API key: ***"},
		{"expired token", "token: expired", "token: expired"},
		{"invalid token", "Token: INVALID", "Token: INVALID"},
		{"missing token", "token: missing", "token: missing"},
		{"status-like credentials", `token: expired-fake; "token": "expired"; TOKEN=invalid; ACCESS_TOKEN: missing`,
			`token: ***; "token": ***; TOKEN=***; ACCESS_TOKEN: ***`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			want := rpcPrefix + tt.want
			reply, bridgeLog, eventError := captureAgentStartupDiagnostics(t, errors.New(rpcPrefix+tt.input))
			if !strings.Contains(reply, want) || strings.Contains(reply, fakeAPIKey) {
				t.Error("channel reply omitted the expected diagnostic or exposed the synthetic API key")
			}
			if !strings.Contains(bridgeLog, strconv.Quote(want)) || strings.Contains(bridgeLog, fakeAPIKey) {
				t.Error("bridge log omitted the expected diagnostic or exposed the synthetic API key")
			}
			if eventError != "failed to start session: "+want {
				t.Error("startup error hook received a different diagnostic")
			}
		})
	}
}
