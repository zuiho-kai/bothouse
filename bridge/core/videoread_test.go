package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func createTestVideoMP4(t *testing.T) (ffmpegBin, ffprobeBin, videoPath string) {
	t.Helper()
	var err error
	ffmpegBin, err = exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found on PATH")
	}
	ffprobeBin, err = exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not found on PATH")
	}
	videoPath = filepath.Join(t.TempDir(), "sample.mp4")
	cmd := exec.Command(ffmpegBin,
		"-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-y", videoPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg failed to generate fixture: %v (%s)", err, string(out))
	}
	return ffmpegBin, ffprobeBin, videoPath
}

func TestVideoReader_ClientLoopWithRealFFmpeg(t *testing.T) {
	ffmpegBin, ffprobeBin, videoPath := createTestVideoMP4(t)

	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req["model"] != "gpt-6.3-astra" || req["store"] != false {
			t.Fatalf("unexpected model/store: %v", req)
		}

		n := round.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "resp_1",
				"status": "completed",
				"output": []any{
					map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "enc_1"},
					map[string]any{
						"type":      "video_metadata_call",
						"id":        "vmc_1",
						"call_id":   "call_meta_1",
						"execution": "client",
						"video_id":  "clip",
						"status":    "completed",
					},
				},
			})
		case 2:
			input := req["input"].([]any)
			last := input[len(input)-1].(map[string]any)
			if last["type"] != "video_metadata_call_output" || last["call_id"] != "call_meta_1" {
				t.Fatalf("unexpected metadata output item: %+v", last)
			}
			metaOut := last["output"].(map[string]any)
			if metaOut["width"].(float64) != 320 || metaOut["height"].(float64) != 240 || metaOut["has_audio"] != true {
				t.Fatalf("unexpected probed metadata: %+v", metaOut)
			}
			// Intentionally omit "execution" on video_read_call to verify replay normalization.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "resp_2",
				"status": "completed",
				"output": []any{
					map[string]any{
						"type":          "video_read_call",
						"id":            "vrc_1",
						"call_id":       "call_read_1",
						"video_id":      "clip",
						"status":        "completed",
						"start_seconds": 0.5,
						"end_seconds":   1.5,
						"modalities":    []string{"frames", "audio"},
						"frames": map[string]any{
							"fps":  2,
							"crop": map[string]any{"x": 10, "y": 10, "width": 160, "height": 120},
							"size": map[string]any{"width": 80, "height": 60},
						},
						"compression": 0.05,
					},
				},
			})
		case 3:
			input := req["input"].([]any)
			// Verify replayed video_read_call carries execution="client" and compression=0.05.
			var replayedCall, callOut map[string]any
			for _, item := range input {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if m["type"] == "video_read_call" {
					replayedCall = m
				}
				if m["type"] == "video_read_call_output" {
					callOut = m
				}
			}
			if replayedCall == nil || replayedCall["execution"] != "client" || replayedCall["compression"].(float64) != 0.05 {
				t.Fatalf("replayed video_read_call malformed: %+v", replayedCall)
			}
			if callOut == nil || callOut["call_id"] != "call_read_1" || callOut["status"] != "completed" {
				t.Fatalf("unexpected video_read_call_output: %+v", callOut)
			}
			outMap := callOut["output"].(map[string]any)
			frames := outMap["frames"].([]any)
			if len(frames) != 2 {
				t.Fatalf("got %d frames, want 2: %+v", len(frames), frames)
			}
			for i, f := range frames {
				fm := f.(map[string]any)
				if !strings.HasPrefix(fm["image_url"].(string), "data:image/jpeg;base64,") {
					t.Fatalf("frame %d not jpeg data url", i)
				}
				if ts := fm["timestamp_seconds"].(float64); ts < 0.5 || ts >= 1.5 {
					t.Fatalf("frame %d timestamp %v out of [0.5, 1.5)", i, ts)
				}
			}
			audio := outMap["audio"].(map[string]any)
			if !strings.HasPrefix(audio["audio_url"].(string), "data:audio/wav;base64,") {
				t.Fatalf("audio not wav data url")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "resp_3",
				"status": "completed",
				"output": []any{
					map[string]any{
						"type": "message",
						"content": []any{
							map[string]any{"type": "output_text", "text": "Observed color bars and a 440Hz tone."},
						},
					},
				},
			})
		default:
			t.Fatalf("unexpected round %d", n)
		}
	}))
	defer srv.Close()

	vr := NewVideoReader(VideoReadConfig{
		Enabled:     true,
		Execution:   "client",
		APIKey:      "test-key",
		BaseURL:     srv.URL + "/v1",
		Model:       "gpt-6.3-astra",
		FFmpegPath:  ffmpegBin,
		FFprobePath: ffprobeBin,
	})
	res, err := vr.Read(context.Background(), VideoReadRequest{
		Path:   videoPath,
		Prompt: "What happens between 0.5s and 1.5s?",
	})
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if res.Answer != "Observed color bars and a 440Hz tone." || res.Calls != 1 || res.Execution != "client" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestVideoReader_InvalidIntervalDoesNotLeakPath(t *testing.T) {
	vr := NewVideoReader(VideoReadConfig{Enabled: true, APIKey: "k"})
	_ = vr
	meta := &VideoMetadata{DurationSeconds: 5, Width: 640, Height: 360, SourceFPS: 30, HasAudio: true}
	start, end := 6.0, 8.0
	out, used := fulfillClientVideoRead(context.Background(), "ffmpeg", "/secret/local/path/clip.mp4", meta, clientVideoCall{
		CallID:       "c1",
		StartSeconds: &start,
		EndSeconds:   &end,
		Modalities:   []string{"frames"},
		Frames:       &videoFrameOptions{FPS: 1},
	}, videoReadMaxInlineBytes)
	msg, ok := out.(string)
	if !ok || used != 0 || strings.Contains(msg, "/secret/local/path") {
		t.Fatalf("unexpected invalid-interval output: %#v (used=%d)", out, used)
	}
}

func TestVideoReader_ServerModeUploadAndDelete(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(tmp, []byte("fake-mp4-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	var uploaded, deleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/files":
			uploaded.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "file-vid-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
			raw, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(raw), `"file_id":"file-vid-1"`) || !strings.Contains(string(raw), `"type":"video_read"`) {
				t.Fatalf("unexpected server request body: %s", string(raw))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          "resp_srv",
				"status":      "completed",
				"output_text": "Server read complete.",
				"output":      []any{map[string]any{"type": "video_read_call"}},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/files/file-vid-1":
			deleted.Store(true)
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	vr := NewVideoReader(VideoReadConfig{
		Enabled:   true,
		Execution: "server",
		APIKey:    "test-key",
		BaseURL:   srv.URL + "/v1",
		Model:     "gpt-6.3-astra",
	})
	res, err := vr.Read(context.Background(), VideoReadRequest{Path: tmp, Prompt: "Summarize"})
	if err != nil {
		t.Fatalf("server Read failed: %v", err)
	}
	if res.Answer != "Server read complete." || res.Calls != 1 || res.Execution != "server" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !uploaded.Load() || !deleted.Load() {
		t.Fatalf("uploaded=%v deleted=%v, want both true", uploaded.Load(), deleted.Load())
	}
}

func TestTapVideoRead_DispatchAndDisabled(t *testing.T) {
	SetVideoReadEnabled(false)
	t.Cleanup(func() { SetVideoReadEnabled(false) })

	tool, ok := tapTool(VideoReadToolName)
	if !ok || tool.Probe {
		t.Fatalf("video_read tap tool missing or marked Probe: ok=%v tool=%+v", ok, tool)
	}

	e := newTestEngine()
	apiSrv := &APIServer{engines: map[string]*Engine{"p1": e}}

	tmp := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(tmp, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	callTap := func(args string) TapResponse {
		reqBody, _ := json.Marshal(TapRequest{
			Project:    "p1",
			SessionKey: "discord:c1",
			Tool:       VideoReadToolName,
			Args:       json.RawMessage(args),
		})
		req := httptest.NewRequest(http.MethodPost, "/tap", strings.NewReader(string(reqBody)))
		rec := httptest.NewRecorder()
		apiSrv.handleTap(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp TapResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode TapResponse: %v", err)
		}
		return resp
	}

	// Disabled when bridge feature flag is off.
	if resp := callTap(`{"path":"` + tmp + `"}`); !resp.IsError || !strings.Contains(resp.Text, "not enabled") {
		t.Fatalf("expected disabled error, got %+v", resp)
	}

	// Enabled without VideoReader still reports not configured.
	SetVideoReadEnabled(true)
	if resp := callTap(`{"path":"` + tmp + `"}`); !resp.IsError || !strings.Contains(resp.Text, "not configured") {
		t.Fatalf("expected not configured error, got %+v", resp)
	}

	// Enabled via server-mode stub.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/files":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "file-1"})
		case "/v1/responses":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output_text": "Tap ok."})
		case "/v1/files/file-1":
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	apiSrv.SetVideoReader(NewVideoReader(VideoReadConfig{
		Enabled:   true,
		Execution: "server",
		APIKey:    "test-key",
		BaseURL:   srv.URL + "/v1",
	}))
	if resp := callTap(`{"path":"` + tmp + `","prompt":"Check"}`); resp.IsError || !strings.Contains(resp.Text, "Tap ok.") {
		t.Fatalf("handleTap enabled: %+v", resp)
	}
}

func TestTapVideoRead_FolderFence(t *testing.T) {
	tool, ok := tapTool(VideoReadToolName)
	if !ok {
		t.Fatal("video_read tap tool missing")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/files":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "file-fence"})
		case "/v1/responses":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output_text": "Fence ok."})
		case "/v1/files/file-fence":
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	apiSrv := &APIServer{}
	apiSrv.SetVideoReader(NewVideoReader(VideoReadConfig{
		Enabled:   true,
		Execution: "server",
		APIKey:    "test-key",
		BaseURL:   srv.URL + "/v1",
	}))

	workDir := t.TempDir()
	extraDir := t.TempDir()
	outsideDir := t.TempDir()
	insideFile := filepath.Join(workDir, "inside.mp4")
	extraFile := filepath.Join(extraDir, "extra.mp4")
	outsideFile := filepath.Join(outsideDir, "secret.mp4")
	for _, p := range []string{insideFile, extraFile, outsideFile} {
		if err := os.WriteFile(p, []byte("mp4"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	escapeLink := filepath.Join(workDir, "escape.mp4")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	call := func(path, mode string) error {
		args, _ := json.Marshal(map[string]string{"path": path})
		_, err := tool.Handle(context.Background(), TapCall{
			Server: apiSrv,
			Caller: TapResult{
				WorkDir: workDir,
				AddDirs: []string{extraDir},
				Mode:    mode,
			},
			Args: args,
		})
		return err
	}

	if err := call(insideFile, "default"); err != nil {
		t.Fatalf("inside path rejected: %v", err)
	}
	if err := call("inside.mp4", "default"); err != nil {
		t.Fatalf("relative inside path rejected: %v", err)
	}
	if err := call(extraFile, "default"); err != nil {
		t.Fatalf("add-dir path rejected: %v", err)
	}
	if err := call(outsideFile, "default"); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("expected fence rejection for outside file, got %v", err)
	}
	if err := call(escapeLink, "default"); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("expected fence rejection for symlink escape, got %v", err)
	}
	if err := call(outsideFile, "yolo"); err != nil {
		t.Fatalf("full mode should allow outside path, got %v", err)
	}
}

func TestAPIServer_HandleTapTools(t *testing.T) {
	SetVideoReadEnabled(false)
	t.Cleanup(func() { SetVideoReadEnabled(false) })

	apiSrv := &APIServer{}
	list := func() []string {
		req := httptest.NewRequest(http.MethodGet, "/tap/tools", nil)
		rec := httptest.NewRecorder()
		apiSrv.handleTapTools(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode tools: %v", err)
		}
		names := make([]string, 0, len(body.Tools))
		for _, tool := range body.Tools {
			names = append(names, tool.Name)
		}
		return names
	}

	hasVideo := func(names []string) bool {
		for _, name := range names {
			if name == VideoReadToolName {
				return true
			}
		}
		return false
	}

	if hasVideo(list()) {
		t.Fatal("video_read should not be listed when disabled")
	}
	SetVideoReadEnabled(true)
	if !hasVideo(list()) {
		t.Fatal("video_read should be listed when enabled")
	}
}
