package discord

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// Every REST call of a bot rides one HTTP/2 connection to discord.com. Before #2464 all bots of
// the bridge shared http.DefaultTransport, which never checks that connection: on 12-07 it went
// silent for 43 s (12:17:41-12:18:24) and 86 s (14:16:11-14:17:37), and every post of every bot
// (the lead's pass report, forum nodes, progress cards) waited out the whole stall, then all
// finished within a second of each other. A dead connection is now found by a ping and the
// request is sent again once on a new connection.
var (
	restPingAfter   = 5 * time.Second // no frame read for this long: send a ping
	restPingTimeout = 5 * time.Second // ping unanswered this long: drop the connection
)

// newRESTTransport is one bot's own REST transport, so a stalled connection of one bot does not
// hold the others' posts.
func newRESTTransport(proxy *url.URL) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if proxy != nil {
		t.Proxy = http.ProxyURL(proxy)
	}
	t.ForceAttemptHTTP2 = true
	t.HTTP2 = &http.HTTP2Config{SendPingTimeout: restPingAfter, PingTimeout: restPingTimeout}
	return t
}

// stallRetryTransport sends a request again, once, when its connection died under it (the ping
// above found it dead, or it was reset) while the caller still waits. Only requests that cannot
// act twice are sent again: reads and idempotent writes, and new channel messages, which carry a
// nonce Discord enforces, so a first copy that did arrive is returned instead of posted twice.
type stallRetryTransport struct {
	base http.RoundTripper
}

var typingPath = regexp.MustCompile(`/channels/\d+/typing$`)

func (t *stallRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req, nonced := withMessageNonce(req)
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	if err == nil || req.Context().Err() != nil || !replaySafe(req, nonced) {
		return resp, err
	}
	again := req
	if req.Body != nil && req.Body != http.NoBody {
		body, berr := req.GetBody()
		if berr != nil {
			return resp, err
		}
		again = req.Clone(req.Context())
		again.Body = body
	}
	resp, err2 := t.base.RoundTrip(again)
	slog.Warn("discord: REST connection lost, sent again on a new connection",
		"method", req.Method, "path", req.URL.Path, "first_error", err, "waited", time.Since(start).Round(time.Millisecond), "retry_ok", err2 == nil)
	return resp, err2
}

func replaySafe(req *http.Request, nonced bool) bool {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodPatch:
	case http.MethodPost:
		if typingPath.MatchString(req.URL.Path) {
			break
		}
		if !nonced {
			return false
		}
	default:
		return false
	}
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

type messageNonceKey struct{}

// withMessageNonce gives a new channel message sent as JSON an enforced nonce; nonced is true when
// the message carries one Discord enforces.
func withMessageNonce(req *http.Request) (_ *http.Request, nonced bool) {
	if req.Method != http.MethodPost || req.Body == nil || req.Body == http.NoBody || !channelMessageCreatePath.MatchString(req.URL.Path) {
		return req, false
	}
	if mt, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type")); mt != "application/json" {
		return req, false
	}
	body, err := io.ReadAll(req.Body)
	req.Body.Close()
	restore := func(b []byte) *http.Request {
		r := req.Clone(req.Context())
		r.Body = io.NopCloser(bytes.NewReader(b))
		r.ContentLength = int64(len(b))
		r.Header.Set("Content-Length", strconv.Itoa(len(b)))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
		return r
	}
	if err != nil {
		return restore(body), false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return restore(body), false
	}
	if _, has := obj["nonce"]; has {
		return restore(body), string(obj["enforce_nonce"]) == "true"
	}
	nonce, _ := req.Context().Value(messageNonceKey{}).(string)
	if nonce == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		n := binary.BigEndian.Uint64(b[:]) >> 1 // a positive int64: at most 19 digits, under Discord's 25
		nonce = strconv.FormatUint(n, 10)
	}
	obj["nonce"], _ = json.Marshal(nonce)
	obj["enforce_nonce"] = json.RawMessage("true")
	out, err := json.Marshal(obj)
	if err != nil {
		return restore(body), false
	}
	return restore(out), true
}

var channelMessageCreatePath = regexp.MustCompile(`/channels/\d+/messages$`)
