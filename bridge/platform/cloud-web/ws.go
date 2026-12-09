package cloudweb

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	wsPingInterval = 25 * time.Second
	wsPongWait     = 90 * time.Second
	wsReconnectMin = 2 * time.Second
	wsReconnectMax = 5 * time.Minute
)

type wsTransport struct {
	wsURL        string
	token        string
	name         string
	project      string
	agentType    string
	model        string
	localDSHRoom int
	localDSHName string

	mu             sync.RWMutex
	caps           map[string]bool
	capsKnown      bool // the gateway has told its capabilities (register or capabilities_changed)
	dshChannels    bool // the WebSocket register acknowledgement identifies the DSH gateway
	conn           *websocket.Conn
	writeMu        sync.Mutex
	cancel         context.CancelFunc
	onInbound      inboundHandler
	onConnected    func()
	onDisconnected func(error)

	// Reconnect backoff bounds; zero means wsReconnectMin / wsReconnectMax (tests shrink them).
	reconnectMin time.Duration
	reconnectMax time.Duration
	pingInterval time.Duration // zero means wsPingInterval (tests only)
	// onEstablished is called by connectOnce once the register handshake succeeded.
	onEstablished func()

	previewMu       sync.Mutex
	previewRequests map[string]chan string
}

func newWSTransport(wsURL, token, name, project string) *wsTransport {
	return &wsTransport{
		wsURL:           wsURL,
		token:           token,
		name:            name,
		project:         project,
		caps:            defaultCapabilities(),
		previewRequests: make(map[string]chan string),
	}
}

func (t *wsTransport) Capabilities() map[string]bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return cloneCapabilities(t.caps)
}

func (t *wsTransport) setCaps(caps map[string]bool) {
	t.mu.Lock()
	t.caps = caps
	t.capsKnown = true
	t.mu.Unlock()
}

// CapabilitiesKnown: false until the gateway has told its capabilities.
func (t *wsTransport) CapabilitiesKnown() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.capsKnown
}

func (t *wsTransport) usesDSHChannels() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.dshChannels
}

func (t *wsTransport) Start(ctx context.Context, onInbound inboundHandler) error {
	t.onInbound = onInbound
	runCtx, cancel := context.WithCancel(ctx)
	t.cancel = cancel
	go t.connectLoop(runCtx)
	return nil
}

func (t *wsTransport) Stop() error {
	if t.cancel != nil {
		t.cancel()
	}
	t.mu.Lock()
	conn := t.conn
	t.conn = nil
	t.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	return nil
}

// connectLoop reconnects with exponential backoff (wsReconnectMin up to
// wsReconnectMax). The delay resets once a connection was established. Within
// one outage only the first failure is logged at WARN; later ones are DEBUG,
// and recovery logs one INFO with the outage length and failure count.
func (t *wsTransport) connectLoop(ctx context.Context) {
	minDelay, maxDelay := t.reconnectMin, t.reconnectMax
	if minDelay <= 0 {
		minDelay = wsReconnectMin
	}
	if maxDelay <= 0 {
		maxDelay = wsReconnectMax
	}
	delay := minDelay
	var downSince time.Time
	failures := 0
	// Runs inside connectOnce right after the register handshake succeeds.
	t.onEstablished = func() {
		if failures > 0 {
			slog.Info("cloud_web: websocket reconnected",
				"down_for", time.Since(downSince).Round(time.Second), "failed_attempts", failures)
		}
		failures = 0
		delay = minDelay
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		err := t.connectOnce(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if failures == 0 {
				downSince = time.Now()
				slog.Warn("cloud_web: websocket connect failed; retrying with backoff, further failures are logged at debug level", "error", err, "retry_in", delay)
			} else {
				slog.Debug("cloud_web: websocket connect failed", "error", err, "retry_in", delay, "failures", failures+1)
			}
			failures++
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay < maxDelay {
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
		}
	}
}

func (t *wsTransport) connectOnce(ctx context.Context) error {
	wsURL, token := t.wsURL, t.token
	if t.localDSHRoom > 0 {
		origin, localToken, err := findLocalDSHGateway()
		if err != nil {
			return err
		}
		token = localToken
		query := url.Values{
			"bot":  {t.project},
			"name": {t.localDSHName},
			"room": {strconv.Itoa(t.localDSHRoom)},
		}
		wsURL = resolveWSURL(origin, "") + "?" + query.Encode()
	}
	u, err := url.Parse(wsURL)
	if err != nil {
		return fmt.Errorf("parse ws url: %w", err)
	}
	if token != "" && t.localDSHRoom == 0 {
		q := u.Query()
		if q.Get("token") == "" {
			q.Set("token", token)
			u.RawQuery = q.Encode()
		}
	}

	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
		header.Set("X-Cloud-Web-Token", token)
	}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, u.String(), header)
	if err != nil {
		return err
	}

	reg, err := json.Marshal(buildRegisterPayload(t.name, t.project, "websocket", t.agentType, t.model))
	if err != nil {
		_ = conn.Close()
		return err
	}
	if err := conn.WriteMessage(websocket.TextMessage, reg); err != nil {
		_ = conn.Close()
		return err
	}

	if err := conn.SetReadDeadline(time.Now().Add(wsPongWait)); err != nil {
		_ = conn.Close()
		return err
	}
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})

	_, raw, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("read register_ack: %w", err)
	}
	ack, err := decodeRegisterAck(raw)
	if err != nil {
		_ = conn.Close()
		return err
	}
	t.mu.Lock()
	t.caps = ack.capabilitySet()
	t.capsKnown = true
	t.dshChannels = ack.Server["name"] == "conest-dsh-collab"
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.conn = conn
	t.mu.Unlock()

	if t.onEstablished != nil {
		t.onEstablished()
	}
	slog.Info("cloud_web: websocket connected", "url", wsURL)

	connected := true
	defer func() {
		if connected && t.onDisconnected != nil {
			t.onDisconnected(fmt.Errorf("cloud_web: websocket disconnected"))
		}
	}()
	if t.onConnected != nil {
		t.onConnected()
	}

	pingDone := make(chan struct{})
	go func() {
		defer close(pingDone)
		pingEvery := t.pingInterval
		if pingEvery <= 0 {
			pingEvery = wsPingInterval
		}
		ticker := time.NewTicker(pingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				t.writeMu.Lock()
				err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
				t.writeMu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close()
			<-pingDone
			return nil
		default:
		}
		if err := conn.SetReadDeadline(time.Now().Add(wsPongWait)); err != nil {
			_ = conn.Close()
			<-pingDone
			return err
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			_ = conn.Close()
			<-pingDone
			return err
		}
		t.dispatch(raw)
	}
}

func (t *wsTransport) dispatch(raw []byte) {
	var base wireMsg
	if err := json.Unmarshal(raw, &base); err != nil {
		slog.Debug("cloud_web: invalid ws json", "error", err)
		return
	}
	switch base.Type {
	case "preview_ack":
		var ack wirePreviewAck
		if err := json.Unmarshal(raw, &ack); err != nil {
			return
		}
		t.previewMu.Lock()
		ch, ok := t.previewRequests[ack.RefID]
		if ok {
			delete(t.previewRequests, ack.RefID)
		}
		t.previewMu.Unlock()
		if ok {
			ch <- ack.PreviewHandle
		}
	case "pong", "register_ack", "capabilities_changed":
		if base.Type == "capabilities_changed" {
			var ch wireCapabilitiesChanged
			if err := json.Unmarshal(raw, &ch); err == nil && len(ch.Capabilities) > 0 {
				t.setCaps(capabilitySet(ch.Capabilities))
			}
		}
	default:
		if t.onInbound != nil {
			t.onInbound(raw)
		}
	}
}

func (t *wsTransport) Send(ctx context.Context, msg map[string]any) error {
	t.mu.RLock()
	conn := t.conn
	t.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("cloud_web: websocket not connected")
	}
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	return conn.WriteJSON(msg)
}

func (t *wsTransport) expectPreviewAck(refID string) func(time.Duration) (string, error) {
	return expectAck(&t.previewMu, t.previewRequests, refID)
}

func resolveWSURL(baseURL, wsURL string) string {
	if strings.TrimSpace(wsURL) != "" {
		return wsURL
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ""
	}
	if strings.HasPrefix(base, "https://") {
		return "wss://" + strings.TrimPrefix(base, "https://") + defaultWSPath
	}
	if strings.HasPrefix(base, "http://") {
		return "ws://" + strings.TrimPrefix(base, "http://") + defaultWSPath
	}
	if strings.Contains(base, "://") {
		return base + defaultWSPath
	}
	return "ws://" + base + defaultWSPath
}
