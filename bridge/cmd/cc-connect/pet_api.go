package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The pet's own local API (#1296). `bothouse pet run` serves it on 127.0.0.1 and hands its address to the
// bundled pet (plugins/desktop-pet, a fork of dsh-pet) as BOTHOUSE_PET_API / BOTHOUSE_PET_TOKEN; the pet's
// right-click menu calls it instead of its own model, balance provider and todo file
// (plugins/desktop-pet/src/host/bothouse.ts):
//
//	POST /chat?pet=<id>    {"text"} → send into that role's desktop conversation
//	GET  /chat?pet=<id>             → the role's active desktop transcript
//	GET  /whisper?pet=<id>          → a line that pet's role said lately
//	GET  /balance                   → {"rows": [...]} bothouse usage today / this month, then per bound role
//	                                  (/api/v1/usage/roles)
//
// One pet per bound role (#549): ?pet= picks the role (relay.roleOf); without it use the main pet.
// The pet host sets Accept-Language to the resolved chat message language ("en" or "zh").
//	GET  /todos             → {"items": [{"id","text"}]} open team task board items (/api/v1/team/board)

// petTalk keeps what the API needs from the role event stream.
type petTalk struct {
	mu     sync.Mutex
	recent []string            // final lines of bound roles, newest last
	byRole map[string][]string // role_key → its final lines, newest last
}

func newPetTalk() *petTalk {
	return &petTalk{byRole: map[string][]string{}}
}

// spoke records a final line for the whisper menu.
func (t *petTalk) spoke(role, text string) {
	text = strings.TrimSpace(text)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recent = append(t.recent, text)
	if len(t.recent) > 30 {
		t.recent = t.recent[len(t.recent)-30:]
	}
	mine := append(t.byRole[role], text)
	if len(mine) > 30 { // same window as recent
		mine = mine[len(mine)-30:]
	}
	t.byRole[role] = mine
}

type petAPI struct {
	relay  *petRelay
	bridge string // management base URL
	token  string // management token
	secret string // bearer token of this API
	http   *http.Client
	local  *http.Client // desktop ingress and replies over the bridge's Unix socket
	packs  string       // <data dir>/pets: where the plugin page downloads avatar packs (#609)
}

func newPetAPI(relay *petRelay, bridge, token, socket string) *petAPI {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return &petAPI{
		relay: relay, bridge: bridge, token: token, secret: hex.EncodeToString(b),
		http: &http.Client{Timeout: 10 * time.Second},
		local: &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}},
	}
}

// serve listens on a free loopback port and returns its base URL.
func (a *petAPI) serve(ctx context.Context) (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(l) }()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	return "http://" + l.Addr().String(), nil
}

func (a *petAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/chat", a.handleChat)
	mux.HandleFunc("/whisper", a.handleWhisper)
	mux.HandleFunc("/balance", a.handleBalance)
	mux.HandleFunc("/todos", a.handleTodos)
	mux.HandleFunc("/skin", a.handleSkin)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+a.secret {
			petAPIFail(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func petAPIJSON(w http.ResponseWriter, v map[string]any) {
	v["ok"] = true
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func petAPIFail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": msg})
}

func petChatText(language, chinese, english string) string {
	if language == "en" {
		return english
	}
	return chinese
}

// chatTarget resolves the pet's binding independently of any channel activity.
func (a *petAPI) chatTarget(pet, language string) (role, name string, err error) {
	r := a.relay
	if pet == "" {
		pet = "main"
	}
	role = r.roleOf(pet)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, bound := r.bound[role]; !bound {
		return "", "", errors.New(petChatText(language, "还没有角色绑定桌宠：在管理页「插件」里给角色打开桌宠",
			"No role is bound to this desktop pet. Enable the pet for a role on the Plugins page."))
	}
	if !strings.HasPrefix(role, "bridge:") {
		return "", "", errors.New(petChatText(language, "当前绑定的角色不支持桌宠对话",
			"The bound role does not support desktop pet chat."))
	}
	return role, petNameOr(r.names[role], strings.TrimPrefix(role, "bridge:")), nil
}

func petNameOr(name, key string) string {
	if name != "" {
		return name
	}
	return key
}

func (a *petAPI) handleChat(w http.ResponseWriter, r *http.Request) {
	language := r.Header.Get("Accept-Language") // The pet host sends its resolved "en" or "zh" locale.
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		petAPIFail(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	role, name, err := a.chatTarget(r.URL.Query().Get("pet"), language)
	if err != nil {
		petAPIFail(w, http.StatusConflict, err.Error())
		return
	}
	project := strings.TrimPrefix(role, "bridge:")
	endpoint := "http://unix/desktop-chat"
	var payload []byte
	if r.Method == http.MethodGet {
		endpoint += "?project=" + url.QueryEscape(project)
	} else {
		var input struct {
			Text string `json:"text"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input) != nil || strings.TrimSpace(input.Text) == "" {
			petAPIFail(w, http.StatusBadRequest, "text is required")
			return
		}
		payload, _ = json.Marshal(map[string]string{"project": project, "text": input.Text})
	}
	timeout := 10 * time.Second
	if r.Method == http.MethodPost {
		// Chat commands can close an existing backend before acknowledging.
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, endpoint, bytes.NewReader(payload))
	if err != nil {
		petAPIFail(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Accept-Language", language)
	resp, err := a.local.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			petAPIFail(w, http.StatusGatewayTimeout, petChatText(language, "桌宠对话请求超时，请查看桌宠是否已收到这条消息",
				"Desktop pet chat timed out. Check whether the pet received the message."))
		} else if r.Context().Err() == nil {
			petAPIFail(w, http.StatusBadGateway, petChatText(language, "连接 bothouse 失败：", "Could not connect to bothouse. ")+err.Error())
		}
		return
	}
	defer resp.Body.Close()
	var reply struct {
		Error          string          `json:"error"`
		ConversationID string          `json:"conversation_id"`
		History        json.RawMessage `json:"history"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		petAPIFail(w, http.StatusBadGateway, fmt.Sprintf(petChatText(language,
			"bothouse 桌宠接口返回无效响应（HTTP %d）", "bothouse returned an invalid desktop chat response (HTTP %d)."), resp.StatusCode))
		return
	}
	if resp.StatusCode == http.StatusAccepted {
		petAPIJSON(w, map[string]any{"role": name})
		return
	}
	if resp.StatusCode != http.StatusOK {
		petAPIFail(w, resp.StatusCode, reply.Error)
		return
	}
	petAPIJSON(w, map[string]any{"role": name, "conversation_id": reply.ConversationID, "history": reply.History})
}

func (a *petAPI) followDesktopChat(ctx context.Context) {
	defer a.local.CloseIdleConnections()
	for ctx.Err() == nil {
		if err := a.streamDesktopChat(ctx); err != nil && ctx.Err() == nil {
			a.relay.logf("desktop chat replies: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (a *petAPI) streamDesktopChat(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/desktop-chat/events", nil)
	if err != nil {
		return err
	}
	resp, err := a.local.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return a.relay.readSSE(resp.Body)
}

func (a *petAPI) handleWhisper(w http.ResponseWriter, r *http.Request) {
	t := a.relay.talk
	role := ""
	if pet := r.URL.Query().Get("pet"); pet != "" {
		role = a.relay.roleOf(pet)
	}
	t.mu.Lock()
	lines := append([]string(nil), t.recent...)
	if role != "" {
		lines = append([]string(nil), t.byRole[role]...)
	}
	t.mu.Unlock()
	if len(lines) == 0 {
		petAPIFail(w, http.StatusConflict, "绑定的角色这次启动后还没说过话")
		return
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(lines))))
	line := []rune(lines[n.Int64()])
	if len(line) > 120 {
		line = append(line[:120], '…')
	}
	petAPIJSON(w, map[string]any{"text": string(line)})
}

// mgmtGet reads a management API endpoint's data field into out.
func (a *petAPI) mgmtGet(path string, out any) error {
	req, _ := http.NewRequest("GET", a.bridge+path, nil)
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(&struct {
		Data any `json:"data"`
	}{Data: out})
}

type petUsageRow struct {
	Role    string   `json:"role"`
	Total   int64    `json:"total_tokens"`
	Replies int64    `json:"replies"`
	Cost    *float64 `json:"estimated_cost"`
}

func petUsageLine(label string, rows []petUsageRow) string {
	var tokens, replies int64
	var cost float64
	priced := false
	for _, r := range rows {
		tokens += r.Total
		replies += r.Replies
		if r.Cost != nil {
			cost += *r.Cost
			priced = true
		}
	}
	s := fmt.Sprintf("%s：%d 次回复 · %s tokens", label, replies, petTokens(tokens))
	if priced {
		s += fmt.Sprintf(" · 约 $%.2f", cost)
	}
	return s
}

func petTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

func (a *petAPI) handleBalance(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	day := now.Format("2006-01-02")
	month := now.Format("2006-01") + "-01"
	var today, mon struct {
		Items []petUsageRow `json:"items"`
	}
	if err := a.mgmtGet("/api/v1/usage/roles?from="+day+"&to="+day, &today); err != nil {
		petAPIFail(w, http.StatusBadGateway, "读 bothouse 用量失败："+err.Error())
		return
	}
	if err := a.mgmtGet("/api/v1/usage/roles?from="+month+"&to="+day, &mon); err != nil {
		petAPIFail(w, http.StatusBadGateway, "读 bothouse 用量失败："+err.Error())
		return
	}
	rows := []string{petUsageLine("今天", today.Items), petUsageLine("本月", mon.Items)}
	// Each pet is one role now: add every bound role's own line, so a pet's 查看余额 shows its role too.
	rows = append(rows, a.roleUsageLines(today.Items)...)
	petAPIJSON(w, map[string]any{"rows": rows})
}

// roleUsageLines gives each bound role's usage today. Usage rows name the project (bridge:<project> without
// the prefix); DSH roles have no bothouse usage.
func (a *petAPI) roleUsageLines(rows []petUsageRow) []string {
	r := a.relay
	r.mu.Lock()
	keys := make([]string, 0, len(r.bound))
	for k := range r.bound {
		keys = append(keys, k)
	}
	names := map[string]string{}
	for _, k := range keys {
		names[k] = petNameOr(r.names[k], k)
	}
	r.mu.Unlock()
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		project, ok := strings.CutPrefix(k, "bridge:")
		if !ok {
			continue
		}
		var mine []petUsageRow
		for _, row := range rows {
			if row.Role == project || row.Role == k {
				mine = append(mine, row)
			}
		}
		out = append(out, petUsageLine(names[k]+" 今天", mine))
	}
	return out
}

func (a *petAPI) handleTodos(w http.ResponseWriter, r *http.Request) {
	var board struct {
		Team  bool `json:"team"`
		Items []struct {
			ID     int    `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Who    string `json:"who"`
			Paused bool   `json:"paused"`
		} `json:"items"`
	}
	if err := a.mgmtGet("/api/v1/team/board", &board); err != nil {
		petAPIFail(w, http.StatusBadGateway, "读任务板失败："+err.Error())
		return
	}
	items := make([]map[string]any, 0, len(board.Items))
	for _, it := range board.Items {
		text := fmt.Sprintf("#%d %s", it.ID, it.Name)
		if it.Who != "" {
			text += " · " + it.Who
		}
		if it.Paused {
			text += " · 暂停"
		}
		if r := []rune(text); len(r) > 200 { // the pet's todo text limit (TODO_TEXT_MAX)
			text = string(r[:199]) + "…"
		}
		items = append(items, map[string]any{"id": it.ID, "text": text})
	}
	petAPIJSON(w, map[string]any{"items": items})
}

// handleSkin tells a pet whose look to wear. Without ?pet= (or for "main") it is the first bound role (by
// key, same order as chatTarget and petPlan); with ?pet=<pet id> it is the role that pet belongs to (#549,
// one pet per role). The pet maps the role to its built-in skin (assets/roles, skins.json aliases) only
// when the binding names no look.
// #609: when that role picked an avatar pack on the plugin page and the pack is downloaded, packDir is its
// folder and the pet wears it instead (plugins/desktop-pet/src/host/skin-pack.ts).
func (a *petAPI) handleSkin(w http.ResponseWriter, r *http.Request) {
	role := ""
	if pet := r.URL.Query().Get("pet"); pet != "" && pet != "main" {
		role = a.relay.roleOf(pet)
	} else {
		a.relay.mu.Lock()
		keys := make([]string, 0, len(a.relay.bound))
		for k := range a.relay.bound {
			keys = append(keys, k)
		}
		a.relay.mu.Unlock()
		sort.Strings(keys)
		if len(keys) > 0 {
			role = keys[0]
		}
	}
	a.relay.mu.Lock()
	pack := a.relay.bound[role]
	a.relay.mu.Unlock()
	out := map[string]any{"role": strings.TrimPrefix(role, "bridge:")}
	if dir := petPackDir(a.packs, pack); dir != "" {
		out["pack"] = pack
		out["packDir"] = dir
	} else if pack != "" {
		// Not a downloaded pack: it names one of the pet's own skins (built-in or installed recommended,
		// e.g. dsh-pet-whale), set with `bothouse pet skin`. The pet wears it if it has it.
		out["skin"] = pack
	}
	petAPIJSON(w, out)
}

// petPackDir is the downloaded avatar pack folder (<data dir>/pets/<pack>) when it holds a pack, else "".
func petPackDir(root, pack string) string {
	if root == "" || pack == "" || pack != filepath.Base(pack) || strings.HasPrefix(pack, ".") {
		return ""
	}
	dir := filepath.Join(root, pack)
	for _, f := range []string{"actions.json", "manifest.json"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err == nil && !st.IsDir() {
			return dir
		}
	}
	return ""
}
