package discord

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stallProxy forwards TCP to target; after stall() the connections open so far stop forwarding
// (packets vanish, nothing is closed), as the shared Discord connection did on 12-07.
type stallProxy struct {
	ln      net.Listener
	mu      sync.Mutex
	stalled []*atomic.Bool
	conns   int32
}

func newStallProxy(t *testing.T, target string) *stallProxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &stallProxy{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			atomic.AddInt32(&p.conns, 1)
			up, err := net.Dial("tcp", target)
			if err != nil {
				c.Close()
				continue
			}
			flag := &atomic.Bool{}
			p.mu.Lock()
			p.stalled = append(p.stalled, flag)
			p.mu.Unlock()
			pipe := func(dst, src net.Conn) {
				buf := make([]byte, 32<<10)
				for {
					n, err := src.Read(buf)
					if err != nil {
						dst.Close()
						return
					}
					if flag.Load() {
						continue // dropped on the floor
					}
					if _, err := dst.Write(buf[:n]); err != nil {
						return
					}
				}
			}
			go pipe(up, c)
			go pipe(c, up)
		}
	}()
	return p
}

func (p *stallProxy) stall() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, f := range p.stalled {
		f.Store(true)
	}
}

func TestRESTTransportLeavesStalledConnection(t *testing.T) {
	oldAfter, oldTimeout := restPingAfter, restPingTimeout
	restPingAfter, restPingTimeout = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { restPingAfter, restPingTimeout = oldAfter, oldTimeout })

	var nonces []string
	var mu sync.Mutex
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			nonces = append(nonces, body["nonce"].(string)+"/"+strings.TrimSpace(func() string { b, _ := json.Marshal(body["enforce_nonce"]); return string(b) }()))
			mu.Unlock()
		}
		_, _ = io.WriteString(w, `{"id":"1"}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	proxy := newStallProxy(t, srv.Listener.Addr().String())

	tr := newRESTTransport(nil)
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("tcp", proxy.ln.Addr().String())
	}
	client := &http.Client{Transport: &stallRetryTransport{base: tr}, Timeout: 60 * time.Second}
	url := srv.URL + "/api/v9/channels/123/messages"

	// Warm the connection, then make it go silent.
	if resp, err := client.Get(url); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.ProtoMajor != 2 {
			t.Fatalf("want HTTP/2, got %s", resp.Proto)
		}
	}
	proxy.stall()

	start := time.Now()
	resp, err := client.Post(url, "application/json", strings.NewReader(`{"content":"hi"}`))
	if err != nil {
		t.Fatalf("post on a stalled connection failed: %v", err)
	}
	resp.Body.Close()
	took := time.Since(start)
	if took > 3*time.Second {
		t.Fatalf("post waited %s on the stalled connection", took)
	}
	if n := atomic.LoadInt32(&proxy.conns); n < 2 {
		t.Fatalf("want a new connection, got %d", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(nonces) != 1 || !strings.HasSuffix(nonces[0], "/true") || len(nonces[0]) < 6 {
		t.Fatalf("message create should carry one enforced nonce, got %q", nonces)
	}
	t.Logf("post on a stalled connection answered in %s over a new connection", took.Round(time.Millisecond))
}

// The transport before #2464 (shared default, no ping) waits out the whole stall.
func TestOldSharedTransportWaitsOutStall(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "{}") }))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	proxy := newStallProxy(t, srv.Listener.Addr().String())
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("tcp", proxy.ln.Addr().String())
	}
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	url := srv.URL + "/api/v9/channels/123/messages"
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	proxy.stall()
	start := time.Now()
	if _, err := client.Post(url, "application/json", strings.NewReader(`{"content":"hi"}`)); err == nil {
		t.Fatal("old transport answered through a stalled connection")
	}
	t.Logf("old transport: post hung %s until the client timeout", time.Since(start).Round(time.Millisecond))
}

func TestStallRetryDoesNotReplayPlainPost(t *testing.T) {
	calls := 0
	tr := &stallRetryTransport{base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return nil, io.ErrUnexpectedEOF
	})}
	req, _ := http.NewRequest(http.MethodPost, "https://discord.com/api/v9/channels/1/threads", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	if _, err := tr.RoundTrip(req); err == nil {
		t.Fatal("want the error back")
	}
	if calls != 1 {
		t.Fatalf("a thread create must not be sent twice, sent %d", calls)
	}
}

func TestMessageNonceReplaysWithContextNonce(t *testing.T) {
	ctx := context.WithValue(context.Background(), messageNonceKey{}, "stable")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://discord.com/api/v9/channels/1/messages", strings.NewReader(`{"content":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	attempts := 0
	transport := &stallRetryTransport{base: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		defer request.Body.Close()
		attempts++
		var body map[string]any
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body["nonce"] != "stable" || body["enforce_nonce"] != true || body["content"] != "x" {
			t.Fatalf("attempt %d: body=%v err=%v", attempts, body, err)
		}
		if attempts == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	if _, err := transport.RoundTrip(req); err != nil || attempts != 2 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
}

func TestMessageNonceKeepsCallerNonce(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://discord.com/api/v9/channels/1/messages", strings.NewReader(`{"content":"x","nonce":"abc"}`))
	req.Header.Set("Content-Type", "application/json")
	r, nonced := withMessageNonce(req)
	b, _ := io.ReadAll(r.Body)
	if nonced || !strings.Contains(string(b), `"nonce":"abc"`) || strings.Contains(string(b), "enforce_nonce") {
		t.Fatalf("caller nonce changed: nonced=%v body=%s", nonced, b)
	}
}
