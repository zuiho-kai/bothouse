package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLivestreamStageControlUsesSavedRoom(t *testing.T) {
	var actions []string
	m := &ManagementServer{token: "fixture", rooms: RoomActions{
		List: func() ([]RoomView, error) { return nil, nil },
		StageControl: func(_ context.Context, name, action string) error {
			actions = append(actions, name+"/"+action)
			return nil
		},
	}}
	for _, action := range []string{"start-stage", "stop-stage"} {
		w := httptest.NewRecorder()
		m.handleRooms(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"action":"`+action+`","name":"studio","public_pet_port":9999}`)))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	if strings.Join(actions, ",") != "studio/start-stage,studio/stop-stage" {
		t.Fatal(actions)
	}
}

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
	for _, body := range []string{strings.ReplaceAll(good, "qwen", "https://remote"), strings.ReplaceAll(good, "qwen", "qwen:cloud"), strings.ReplaceAll(good, "4000", "-1"), strings.ReplaceAll(good, "4000", "65536"), strings.ReplaceAll(good, "11434", "65536"), `{"action":"move","name":"new"}`, `{"action":"create","name":"${TOKEN}"}`} {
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
	if post(strings.ReplaceAll(good, "4000", "0")) != 200 || saved[len(saved)-1].PetPort != 0 {
		t.Fatal("automatic discovery should not require a saved port")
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

func TestPetServerURL(t *testing.T) {
	for _, path := range []string{"", "/", "/live", "/live?pet=main", "/live?pets=one%2Ctwo"} {
		if base, ok := PetServerURL("https://pet.example:444" + path); !ok || base != "https://pet.example:444" {
			t.Fatal(path)
		}
	}
	for _, raw := range []string{"file:///live", "http://user:pass@example.org", "http://example.org:0", "https://pet.example/redirect", "https://pet.example/live?token=test", "http://pet.example/live#token"} {
		if _, ok := PetServerURL(raw); ok {
			t.Fatal("expected rejection", raw)
		}
	}
	if ValidPetTarget(3080, "https://pet.example") {
		t.Fatal("ambiguous target")
	}
}
