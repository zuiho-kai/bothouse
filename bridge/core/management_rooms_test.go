package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

type filterListener struct {
	LivestreamListener
	applied []RoomFilters
}

func (l *filterListener) ApplyLivestreamFilters(f RoomFilters) { l.applied = append(l.applied, f) }

func TestLivestreamRoomSettingsValidation(t *testing.T) {
	var saved []RoomEdit
	m := &ManagementServer{token: "fixture", rooms: RoomActions{
		Test: func(_ context.Context, c RoomEdit) (string, error) {
			if c.ModelURL != "https://example.test/custom?version=1" || c.ModelHeaders["Authorization"] != "Bearer demo" {
				t.Error("incorrect request settings")
			}
			return "sample", nil
		},
		List:   func() ([]RoomView, error) { return []RoomView{}, nil },
		Update: func(c RoomEdit) error { saved = append(saved, c); return nil },
	}}
	post := func(data string) int {
		rec := httptest.NewRecorder()
		m.handleRooms(rec, httptest.NewRequest("POST", "/", strings.NewReader(data)))
		return rec.Code
	}
	const good = `{"action":"public","name":"studio","public_model":"qwen","public_model_port":11434,"public_pet":"host","public_pet_port":4000}`
	for _, body := range []string{strings.ReplaceAll(good, "qwen", "https://remote"), strings.ReplaceAll(good, "qwen", "qwen:cloud"), strings.ReplaceAll(good, "4000", "0"), strings.ReplaceAll(good, "11434", "65536"), `{"action":"move","name":"new"}`, `{"action":"create","name":"${TOKEN}"}`} {
		if post(body) != 400 {
			t.Error("accepted invalid request", body)
		}
	}
	if post(good) != 200 || len(saved) != 1 || saved[0].Name != "studio" {
		t.Fatal("valid edit failed")
	}
	const endpoint = `{"action":"public","name":"studio","public_model":"chat","public_model_url":"https://example.test/custom?version=1","public_model_headers":{"Authorization":"Bearer demo"},"public_pet":"host","public_pet_port":4000}`
	if post(strings.Replace(endpoint, `"public"`, `"test"`, 1)) != 200 || len(saved) != 1 {
		t.Fatal("sample must not save")
	}
	if post(endpoint) != 200 {
		t.Fatal("direct model URL rejected")
	}
	for _, bad := range []string{
		strings.Replace(endpoint, "https://", "file://", 1),
		strings.Replace(endpoint, "https://", "https://user:pass@", 1),
		strings.Replace(endpoint, "Authorization", "Content-Length", 1),
		strings.Replace(endpoint, "Authorization", "Bad Name", 1),
		strings.Replace(endpoint, "Bearer demo", `bad\r\nextra`, 1),
	} {
		if post(bad) != 400 {
			t.Error("invalid URL or header accepted")
		}
	}
	const filters = `{"action":"filters","name":"studio","kind":"twitch_channel","id":"42","filters":{"chat":{"priority":"normal","cooldown":"5s"},"paid":{"priority":"high","cooldown":"0s"},"gift":{"priority":"high","cooldown":"1s"},"blocked_terms":["spam"],"queue_capacity":15,"duplicate_window":"500ms"}}`
	selected, other := &filterListener{}, &filterListener{}
	m.rooms.Listeners = map[LivestreamTarget]LivestreamListener{
		{Room: "studio", Kind: "twitch_channel", ID: "42"}: selected,
		{Room: "other", Kind: "twitch_channel", ID: "42"}:  other,
	}
	rec := httptest.NewRecorder()
	m.handleRooms(rec, httptest.NewRequest("POST", "/", strings.NewReader(filters)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"restart_required":false`) || len(selected.applied) != 1 || len(other.applied) != 0 {
		t.Fatalf("live filter update %s", rec.Body)
	}
	m.rooms.Update = func(RoomEdit) error { return context.Canceled }
	if post(filters) != 409 || len(selected.applied) != 1 {
		t.Fatal("failed save changed live filters")
	}
	for _, bad := range []string{strings.Replace(filters, "normal", "wrong", 1), strings.Replace(filters, "500ms", "-1s", 1), strings.Replace(filters, "15", "0", 1), strings.Replace(filters, "spam", "${TOKEN}", 1), strings.Replace(filters, "1s", "-1s", 1)} {
		if post(bad) != 400 {
			t.Error("accepted invalid filters", bad)
		}
	}
	m.token = ""
	if post(good) != 403 {
		t.Fatal("saved settings without management auth")
	}
}

func TestLivestreamRoomWizardTargetsOnlyRoom(t *testing.T) {
	original := checkYouTubeSetup
	t.Cleanup(func() { checkYouTubeSetup = original })
	checkYouTubeSetup = func(_ context.Context, key, link, channel, viewers string) (YouTubeSetupStatus, string) {
		if key != "fixture" || viewers != "all" {
			t.Error("wrong credential or filter")
		}
		return YouTubeSetupStatus{Code: "ready", VideoID: link}, viewers
	}
	projects, room := newMemStore(), newMemStore()
	room.extra = []string{RoomScope("studio")}
	m := &ManagementServer{token: "fixture", wizardStore: projects, wizardDataDir: t.TempDir(), rooms: RoomActions{Store: func(name string) WizardStore {
		if name != "studio" {
			t.Fatal("wrong room")
		}
		return room
	}}}
	const body = `{"platform":"youtube","room":"studio","roles":[],"youtube":{"api_key":"fixture","allow_from":"all","broadcast":"tt7u8k19TAA"}}`
	rec := httptest.NewRecorder()
	m.handleSetupApply(rec, httptest.NewRequest("POST", "/", strings.NewReader(body)))
	if rec.Code != 200 || room.batches != 1 || projects.batches != 0 || strings.Contains(rec.Body.String(), "fixture") {
		t.Fatalf("room save: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	m.handleSetupApply(rec, httptest.NewRequest("POST", "/", strings.NewReader(strings.ReplaceAll(body, "[]", `[{"reuse_project":"host"}]`))))
	if rec.Code != 400 || room.batches != 1 || projects.batches != 0 {
		t.Fatal("accepted ambiguous project and room")
	}
}
