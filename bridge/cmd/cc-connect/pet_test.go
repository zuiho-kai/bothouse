package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPetRelayFollowsOnlyBoundRoles(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.bound = petBoundRoles(map[string][]petBinding{
		"bridge:maomao": {{PluginID: "dsh-pet", Enabled: true}},
		"bridge:other":  {{PluginID: "dsh-pet", Enabled: false}},
	})
	sse := strings.Join([]string{
		"event: snapshot",
		`data: {"roles":[{"role_key":"bridge:maomao","display_name":"橘","status":"idle"},{"role_key":"bridge:other","status":"working"}]}`,
		"",
		"event: working",
		`data: {"type":"working","role_key":"bridge:other","role":{"role_key":"bridge:other","status":"working"}}`,
		"",
		"event: thinking",
		`data: {"type":"thinking","role_key":"bridge:maomao","role":{"role_key":"bridge:maomao","display_name":"橘","status":"thinking"}}`,
		"",
		"event: working",
		`data: {"type":"working","role_key":"bridge:maomao","role":{"role_key":"bridge:maomao","display_name":"橘","status":"working"}}`,
		"",
		"event: speech",
		`data: {"type":"speech","role_key":"bridge:maomao","text":"草稿","draft":true,"role":{"role_key":"bridge:maomao","status":"working"}}`,
		"",
		"event: speech",
		`data: {"type":"speech","role_key":"bridge:maomao","text":"做完了","role":{"role_key":"bridge:maomao","status":"working"}}`,
		"",
		"event: celebrate",
		`data: {"type":"celebrate","category":"delivery","role_key":"bridge:maomao","role":{"role_key":"bridge:maomao","display_name":"橘","status":"idle"}}`,
		"",
		"event: idle",
		`data: {"type":"idle","role_key":"bridge:maomao","role":{"role_key":"bridge:maomao","display_name":"橘","status":"idle"}}`,
		"",
		"event: error",
		`data: {"type":"error","role_key":"bridge:maomao","role":{"role_key":"bridge:maomao","display_name":"橘","status":"error"}}`,
		"",
	}, "\n")
	_ = r.readSSE(strings.NewReader(sse))
	// No name rides along with the state (11-26 21:34: no name bubble over the pet); speech still does.
	want := []string{"main||", "main|thinking|", "main|working|", "main|speech|做完了", "main|success|", "main|error|"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestPetRelayTurnEndIsNotDelivery(t *testing.T) {
	var states []string
	relay := newPetRelay(nil)
	relay.logf = func(string, ...any) {}
	relay.out = func(pet, kind, text string) { states = append(states, kind) }
	relay.bound["bridge:cat"] = ""
	relay.handle("snapshot", []byte(`{"roles":[{"role_key":"bridge:cat","status":"thinking"}]}`))
	relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","role":{"status":"working"}}`))
	relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","role":{"status":"celebrate"}}`))
	relay.handle("snapshot", []byte(`{"roles":[{"role_key":"bridge:cat","status":"celebrate"}]}`))
	relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","category":"delivery","role":{"status":"working"}}`))
	relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","category":"delivery","role":{"status":"celebrate"}}`))
	if got := strings.Join(states, ","); got != "thinking,working,,working,success" {
		t.Fatalf("unexpected work states: %q", got)
	}
}

func TestPetRelayDeliveryDuringAcceptance(t *testing.T) {
	for _, idle := range []string{"snapshot", "celebrate", "idle"} {
		t.Run(idle, func(t *testing.T) {
			var states []string
			relay := newPetRelay(nil)
			relay.logf = func(string, ...any) {}
			relay.out = func(pet, kind, text string) { states = append(states, kind) }
			relay.bound["bridge:cat"] = ""
			relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","category":"delivery","role":{"status":"thinking"}}`))
			relay.handle("celebrate", []byte(`{"role_key":"bridge:cat","role":{"status":"working"}}`))
			relay.handle("snapshot", []byte(`{"roles":[{"role_key":"bridge:cat","status":"idle","waiting_on_task_board":true}]}`))
			if idle == "snapshot" {
				relay.handle(idle, []byte(`{"roles":[{"role_key":"bridge:cat","status":"idle"}]}`))
			} else {
				relay.handle(idle, []byte(`{"role_key":"bridge:cat","role":{"status":"idle"}}`))
			}
			relay.handle("idle", []byte(`{"role_key":"bridge:cat","role":{"status":"idle"}}`))
			if got := strings.Join(states, ","); got != "thinking,working,waiting,success" {
				t.Fatalf("unexpected delivery sequence: %q", got)
			}
		})
	}
}

func TestPetRelayWorkActivityMapping(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.bound["bridge:cat"] = ""
	r.handle("snapshot", []byte(`{"roles":[{"role_key":"bridge:cat","status":"working","activity":"waiting"}]}`))
	for _, activity := range []string{"research", "edit", "command", "command", ""} {
		r.handle("working", []byte(`{"role_key":"bridge:cat","role":{"status":"working","activity":"`+activity+`"}}`))
	}
	r.handle("error", []byte(`{"role_key":"bridge:cat","role":{"status":"error"}}`))
	want := []string{"main|waiting|waiting", "main|thinking|research", "main|working|edit", "main|working|command", "main|working|", "main|error|"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestPetRelayTaskBoardAsk(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.bound["bridge:cat"] = ""
	r.handle("snapshot", []byte(`{"roles":[{"role_key":"bridge:cat","status":"idle","waiting_on_task_board":true}]}`))
	r.handle("thinking", []byte(`{"role_key":"bridge:cat","role":{"status":"thinking","waiting_on_task_board":true}}`))
	r.handle("celebrate", []byte(`{"role_key":"bridge:cat","role":{"status":"celebrate","waiting_on_task_board":true}}`))
	r.handle("idle", []byte(`{"role_key":"bridge:cat","role":{"status":"idle","waiting_on_task_board":true}}`))
	r.handle("idle", []byte(`{"role_key":"bridge:cat","role":{"status":"idle"}}`))
	want := []string{"main|waiting|waiting", "main|thinking|", "main|waiting|waiting", "main||"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

// #549: two bound roles drive two pets, each only with its own role's status and lines.
func TestPetRelayOnePetPerRole(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.bound = petBoundRoles(map[string][]petBinding{
		"bridge:deep": {{PluginID: "dsh-pet", Enabled: true, AvatarPack: "dsh1"}},
		"bridge:cj":   {{PluginID: "dsh-pet", Enabled: true, AvatarPack: "claude"}},
	})
	for _, a := range petPlan([]string{"bridge:deep", "bridge:cj"}) {
		r.assign[a.Role] = a
	}
	sse := strings.Join([]string{
		"event: working",
		`data: {"type":"working","role_key":"bridge:deep","role":{"role_key":"bridge:deep","display_name":"肥鱼","status":"working"}}`,
		"",
		"event: thinking",
		`data: {"type":"thinking","role_key":"bridge:cj","role":{"role_key":"bridge:cj","display_name":"C酱","status":"thinking"}}`,
		"",
		"event: speech",
		`data: {"type":"speech","role_key":"bridge:cj","session_key":"s1","text":"好了","role":{"role_key":"bridge:cj","status":"thinking"}}`,
		"",
	}, "\n")
	_ = r.readSSE(strings.NewReader(sse))
	want := []string{"bh-bridge-deep|working|", "main||", "main|thinking|", "main|speech|好了"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	if r.roleOf("main") != "bridge:cj" {
		t.Fatalf("roleOf: %q", r.roleOf("main"))
	}
	a := &petAPI{relay: r}
	if role, _, err := a.chatTarget("main", ""); err != nil || role != "bridge:cj" {
		t.Fatalf("chatTarget = %q, %v", role, err)
	}
	if role, _, err := a.chatTarget("bh-bridge-deep", ""); err != nil || role != "bridge:deep" {
		t.Fatalf("desktop chat for a role with no channel activity: role=%q, err=%v", role, err)
	}
}

type petTestTransport func(*http.Request) (*http.Response, error)

func (transport petTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestPetChatErrorLanguage(t *testing.T) {
	for _, test := range []struct {
		name, language, role, want string
		timeout                    bool
		status                     int
	}{
		{"unbound English", "en", "", "No role is bound to this desktop pet. Enable the pet for a role on the Plugins page.", false, http.StatusConflict},
		{"unbound Chinese", "zh", "", "还没有角色绑定桌宠：在管理页「插件」里给角色打开桌宠", false, http.StatusConflict},
		{"unbound legacy", "", "", "还没有角色绑定桌宠：在管理页「插件」里给角色打开桌宠", false, http.StatusConflict},
		{"unsupported English", "en", "dsh:fish", "The bound role does not support desktop pet chat.", false, http.StatusConflict},
		{"timeout English", "en", "bridge:fish", "Desktop pet chat timed out. Check whether the pet received the message.", true, http.StatusGatewayTimeout},
		{"timeout Chinese", "zh", "bridge:fish", "桌宠对话请求超时，请查看桌宠是否已收到这条消息", true, http.StatusGatewayTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			relay := newPetRelay(nil)
			if test.role != "" {
				relay.bound = map[string]string{test.role: ""}
				relay.assign[test.role] = petPlan([]string{test.role})[0]
			}
			api := &petAPI{relay: relay, secret: "test", local: &http.Client{Transport: petTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Accept-Language") != test.language {
					t.Errorf("forwarded Accept-Language = %q, want %q", req.Header.Get("Accept-Language"), test.language)
				}
				return nil, req.Context().Err()
			})}}
			req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"text":"hello"}`))
			req.Header.Set("Authorization", "Bearer test")
			req.Header.Set("Accept-Language", test.language)
			if test.timeout {
				ctx, cancel := context.WithDeadline(req.Context(), time.Now().Add(-time.Second))
				defer cancel()
				req = req.WithContext(ctx)
			}
			res := httptest.NewRecorder()
			api.handler().ServeHTTP(res, req)
			var body struct {
				Message string `json:"message"`
			}
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if res.Code != test.status || body.Message != test.want {
				t.Fatalf("got HTTP %d with %q, want HTTP %d with %q", res.Code, body.Message, test.status, test.want)
			}
		})
	}
}

func TestPetRelayDesktopReplyStaysWithItsBoundRole(t *testing.T) {
	var got []string
	var replyDetails []string
	var replyTo []string
	host := &dshPetClient{base: "http://pet", http: &http.Client{Transport: petTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.Path != "/broadcast" || req.URL.Query().Get("surface") != "any" {
			t.Fatalf("unexpected pet host request: %s %s", req.Method, req.URL)
		}
		var body struct {
			Text         string `json:"text"`
			ChatReply    bool   `json:"chatReply"`
			ReplyDetails string `json:"replyDetails"`
			ReplyTo      string `json:"replyTo"`
			Anim         *bool  `json:"anim"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if !body.ChatReply || body.Anim == nil || *body.Anim {
			t.Fatalf("desktop text reply should take bubble priority without needing a speech animation: %+v", body)
		}
		got = append(got, req.URL.Query().Get("pet")+"|"+body.Text)
		replyDetails = append(replyDetails, body.ReplyDetails)
		replyTo = append(replyTo, body.ReplyTo)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}}
	r := newPetRelay(host)
	r.bound = map[string]string{"bridge:bird": "", "bridge:fish": ""}
	for _, assignment := range petPlan([]string{"bridge:bird", "bridge:fish"}) {
		r.assign[assignment.Role] = assignment
	}
	sse := strings.Join([]string{
		"event: desktop-reply",
		`data: {"role_key":"bridge:fish","text":"fish reply","reply_details":"model · ctx 10%","reply_to":"fish question"}`,
		"",
		"event: desktop-reply",
		`data: {"role_key":"bridge:other","text":"unbound reply"}`,
		"",
		"",
	}, "\n")
	_ = r.readSSE(strings.NewReader(sse))
	if len(got) != 1 || got[0] != "bh-bridge-fish|fish reply" {
		t.Fatalf("desktop replies routed as %v", got)
	}
	if len(replyDetails) != 1 || replyDetails[0] != "model · ctx 10%" {
		t.Fatalf("desktop footer routing = %v", replyDetails)
	}
	if len(replyTo) != 1 || replyTo[0] != "fish question" {
		t.Fatalf("desktop question routing = %v", replyTo)
	}
	if len(r.talk.recent) != 0 {
		t.Fatal("private desktop reply reached the whisper menu")
	}
}

// petRebind points the relay at new bindings the way petLayout.once does, then resends.
func petRebind(r *petRelay, bound map[string]string) {
	r.bound = bound
	roles := []string{}
	for role := range bound {
		roles = append(roles, role)
	}
	r.assign = map[string]petAssign{}
	for _, a := range petPlan(roles) {
		r.assign[a.Role] = a
	}
	r.resend()
}

// #566 R1: an idle role taking over a pet clears what the previous role left in that pet's slot.
func TestPetRelayRebindToIdleRoleClearsPet(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.status = map[string]string{"bridge:cj": "working"}
	r.names = map[string]string{"bridge:cj": "C酱", "bridge:deep": "肥鱼"}
	petRebind(r, map[string]string{"bridge:cj": ""})
	got = nil
	petRebind(r, map[string]string{"bridge:deep": ""})
	want := []string{"main||"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

// #566 R1: unbinding every role clears every pet that was driven.
func TestPetRelayUnbindAllClearsPets(t *testing.T) {
	var got []string
	r := newPetRelay(nil)
	r.logf = func(string, ...any) {}
	r.out = func(pet, kind, text string) { got = append(got, pet+"|"+kind+"|"+text) }
	r.status = map[string]string{"bridge:cj": "working", "bridge:deep": "thinking"}
	petRebind(r, map[string]string{"bridge:cj": "", "bridge:deep": ""})
	got = nil
	petRebind(r, map[string]string{})
	want := []string{"bh-bridge-deep||", "main||"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestPetPlanAndKindFiles(t *testing.T) {
	plan := petPlan([]string{"bridge:deep"})
	if len(plan) != 1 || plan[0].Pet != "main" {
		t.Fatalf("one bound role keeps the main pet: %+v", plan)
	}
	plan = petPlan([]string{"bridge:gge", "bridge:cjiang", "bridge:deep"})
	got := []string{}
	for _, a := range plan {
		got = append(got, a.Role+"="+a.Pet)
	}
	if want := "bridge:cjiang=main,bridge:deep=bh-bridge-deep,bridge:gge=bh-bridge-gge"; strings.Join(got, ",") != want {
		t.Fatalf("got %s\nwant %s", strings.Join(got, ","), want)
	}
	look := petMainLook{Size: 462, Corner: "top-right", MarginX: 24, MarginY: 100}
	paths := petLayoutPaths{petDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(paths.petDir, "bh-bridge-gge-config.json"),
		[]byte(`{"pets":[{"id":"bh-bridge-gge","size":360,"questionPreviewEnabled":false}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	files := petKindFiles(plan, look, readPetKept(paths), map[string]any{"idle": []string{"x"}}, map[string]any{})
	deep, gge := string(files["bh-bridge-deep-config.json"]), string(files["bh-bridge-gge-config.json"])
	// New pets are 260 (not main's 462) and staggered; a size the user picked survives the rewrite.
	if len(files) != 2 || !strings.Contains(deep, `"size": 260`) || !strings.Contains(deep, `"marginX": 154`) ||
		!strings.Contains(gge, `"size": 360`) || !strings.Contains(gge, `"marginX": 284`) {
		t.Fatalf("kind files / size / stagger:\n%s\n%s", deep, gge)
	}
	if strings.Contains(deep, `"questionPreviewEnabled"`) || !strings.Contains(gge, `"questionPreviewEnabled": false`) {
		t.Fatalf("kind files must retain the saved preview setting and leave the default unset:\n%s\n%s", deep, gge)
	}
}

// #609: /skin hands each pet its role's downloaded avatar pack; a role without one, or with a pack that is
// not on disk, gets only its role (the pet then falls back to its built-in skin).
func TestPetSkinReportsDownloadedPack(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "dsh1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dsh1", "actions.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newPetRelay(nil)
	r.bound = petBoundRoles(map[string][]petBinding{
		"bridge:cj":     {{PluginID: "dsh-pet", Enabled: true}},
		"bridge:deep":   {{PluginID: "dsh-pet", Enabled: true, AvatarPack: "dsh1"}},
		"bridge:gjiang": {{PluginID: "dsh-pet", Enabled: true, AvatarPack: "gemini"}},
	})
	for _, a := range petPlan([]string{"bridge:cj", "bridge:deep", "bridge:gjiang"}) {
		r.assign[a.Role] = a
	}
	a := &petAPI{relay: r, packs: root}
	get := func(q string) map[string]any {
		w := httptest.NewRecorder()
		a.handleSkin(w, httptest.NewRequest("GET", "/skin"+q, nil))
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := get("?pet=bh-bridge-deep"); got["role"] != "deep" || got["pack"] != "dsh1" || got["packDir"] != filepath.Join(root, "dsh1") {
		t.Fatalf("deep: %v", got)
	}
	if got := get("?pet=bh-bridge-gjiang"); got["role"] != "gjiang" || got["pack"] != nil || got["packDir"] != nil || got["skin"] != "gemini" {
		t.Fatalf("a look that is no downloaded pack is handed over as a skin id: %v", got)
	}
	if got := get(""); got["role"] != "cj" || got["packDir"] != nil {
		t.Fatalf("main: %v", got)
	}
	if petPackDir(root, "../dsh1") != "" || petPackDir(root, ".") != "" {
		t.Fatal("pack name must not leave the pets folder")
	}
}

// 11-26: `bothouse pet skin` writes the look into the same role binding the plugin page uses, keeps other
// plugins' entries, and "-" clears it.
func TestPetSkinCmd(t *testing.T) {
	file := filepath.Join(t.TempDir(), "plugins", "role-bindings.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"bindings":{"bridge:deep":[{"plugin_id":"journal","enabled":true},{"plugin_id":"dsh-pet","enabled":true,"avatar_pack":"dsh1"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, args := range [][]string{{"deep", "dsh-pet-whale"}, {"bridge:gjiang", "caihongmao"}, {"cjiang", "maomao"}, {"cjiang", "-"}} {
		if err := petSkinCmd(&out, file, args); err != nil {
			t.Fatal(err)
		}
	}
	if err := petSkinCmd(&out, file, []string{"deep", "../x"}); err == nil {
		t.Fatal("a look must not leave its folder")
	}
	raw, _ := os.ReadFile(file)
	var doc struct {
		Bindings map[string][]petBinding `json:"bindings"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := petBoundRoles(doc.Bindings)
	if got["bridge:deep"] != "dsh-pet-whale" || got["bridge:gjiang"] != "caihongmao" || got["bridge:cjiang"] != "" || len(doc.Bindings["bridge:deep"]) != 2 {
		t.Fatalf("bindings: %s", raw)
	}
	out.Reset()
	if err := petSkinCmd(&out, file, nil); err != nil || !strings.Contains(out.String(), "bridge:deep\tdsh-pet-whale") {
		t.Fatalf("list: %v %q", err, out.String())
	}
}
