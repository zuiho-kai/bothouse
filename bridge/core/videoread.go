package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	videoReadDefaultModel     = "gpt-6.3-astra"
	videoReadDefaultExecution = "client"
	videoReadDefaultBaseURL   = "https://api.openai.com/v1"
	videoReadDefaultPrompt    = "Analyze this video thoroughly, including visual scenes, camera movement, on-screen text, actions with timestamps, and speech or audio cues."

	// videoReadTimeout bounds one complete video_read session. 来源：沿用 core/media.go watchvidTimeout 的 10 分钟媒体处理预算。
	videoReadTimeout = 10 * time.Minute
	// videoReadMaxInlineBytes caps cumulative inline data URLs across stateless replay. 来源：沿用 core/imagegen.go imageGenMaxBytes（20 MiB）控制守护进程内存峰值。
	videoReadMaxInlineBytes = int(imageGenMaxBytes)
	// videoReadMaxVideoFrames bounds frames returned per read call. 来源：OpenAI client_side_video_understanding SPEC MAX_VIDEO_FRAMES。
	videoReadMaxVideoFrames = 16384
	// videoReadMaxJPEGBytes bounds a single decoded JPEG frame. 来源：OpenAI client_side_video_understanding SPEC MAX_JPEG_BYTES。
	videoReadMaxJPEGBytes = 50 * 1024 * 1024
	// videoReadMaxAudioURLBytes bounds a single audio data URL. 来源：OpenAI client_side_video_understanding SPEC MAX_AUDIO_URL_BYTES。
	videoReadMaxAudioURLBytes = 50 * 1024 * 1024
	// videoReadMaxRespBytes bounds a single Responses API JSON body. 来源：沿用 core/imagegen.go imageGenMaxBytes（20 MiB）。
	videoReadMaxRespBytes int64 = imageGenMaxBytes
	// videoReadAudioRate is the target sample rate for client WAV extraction. 来源：OpenAI client_side_video_understanding SPEC AUDIO_RATE。
	videoReadAudioRate = 24000
	// videoReadMinAudioSec is the minimum audio clip duration accepted by the API. 来源：OpenAI video understanding SPEC 12.5 ms 下限。
	videoReadMinAudioSec = 0.0125
	// videoReadMaxRounds prevents unbounded tool loops on malformed server responses. 来源：沿用 contrib/tools/watchvid.py MAX_FRAMES=40 作为多轮读取上限。
	videoReadMaxRounds = 40
	// videoReadJPEGQuality sets ffmpeg -q:v for sampled frames. 来源：沿用 contrib/tools/watchvid.py 的 -q:v 3。
	videoReadJPEGQuality = 3
)

var (
	// ErrVideoReadDisabled means [video_read] is off or has no API credentials.
	ErrVideoReadDisabled = errors.New("video_read is not configured")
	videoReadTooLargeMsg = "This read would exceed the inline media limit. Try a shorter interval or smaller frames."
)

// VideoReadConfig configures native Responses API video understanding.
type VideoReadConfig struct {
	Enabled     bool
	Execution   string // "client" (default) or "server"
	APIKey      string
	BaseURL     string // default https://api.openai.com/v1
	Model       string // default gpt-6.3-astra
	FFmpegPath  string
	FFprobePath string
	Timeout     time.Duration
}

// VideoReadRequest asks the model to read a local video file.
type VideoReadRequest struct {
	Path      string
	Prompt    string
	Execution string // optional override ("client" or "server")
	Model     string // optional override
}

// VideoMetadata describes probed properties of a local video file.
type VideoMetadata struct {
	DurationSeconds float64 `json:"duration_seconds"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	SourceFPS       float64 `json:"source_fps"`
	HasAudio        bool    `json:"has_audio"`
}

// VideoReadResult is the final answer and metadata from one video_read session.
type VideoReadResult struct {
	Answer    string         `json:"answer"`
	Metadata  *VideoMetadata `json:"metadata,omitempty"`
	Calls     int            `json:"calls"`
	Execution string         `json:"execution"`
	Model     string         `json:"model"`
}

// VideoReader executes native Responses API video_read sessions.
type VideoReader struct {
	cfg    VideoReadConfig
	client *http.Client
	sem    chan struct{}
}

// NewVideoReader constructs a VideoReader with normalized defaults.
func NewVideoReader(cfg VideoReadConfig) *VideoReader {
	if strings.TrimSpace(cfg.Execution) == "" {
		cfg.Execution = videoReadDefaultExecution
	} else {
		cfg.Execution = strings.ToLower(strings.TrimSpace(cfg.Execution))
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = videoReadDefaultBaseURL
	} else {
		cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		cfg.Model = videoReadDefaultModel
	} else {
		cfg.Model = strings.TrimSpace(cfg.Model)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = videoReadTimeout
	}
	cfg.Timeout = timeout
	return &VideoReader{
		cfg:    cfg,
		client: &http.Client{Timeout: timeout},
		sem:    make(chan struct{}, 1),
	}
}

// Ready reports whether the reader is enabled and configured cleanly.
func (r *VideoReader) Ready() error {
	if r == nil || !r.cfg.Enabled {
		return ErrVideoReadDisabled
	}
	if strings.TrimSpace(r.cfg.APIKey) == "" {
		return fmt.Errorf("%w: api_key is empty", ErrVideoReadDisabled)
	}
	switch r.cfg.Execution {
	case "client", "server":
	default:
		return fmt.Errorf("video_read: unsupported execution %q (want client or server)", r.cfg.Execution)
	}
	return nil
}

// Read inspects a local video file using Responses API video_read.
func (r *VideoReader) Read(ctx context.Context, req VideoReadRequest) (*VideoReadResult, error) {
	if err := r.Ready(); err != nil {
		return nil, err
	}
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return nil, errors.New("video_read: path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("video_read: stat video: %w", err)
	}
	if info.IsDir() {
		return nil, errors.New("video_read: path is a directory, expected a video file")
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = videoReadDefaultPrompt
	}
	execution := strings.ToLower(strings.TrimSpace(req.Execution))
	if execution == "" {
		execution = r.cfg.Execution
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = r.cfg.Model
	}

	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()

	if r.sem != nil {
		select {
		case r.sem <- struct{}{}:
			defer func() { <-r.sem }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	switch execution {
	case "client":
		return r.readClient(ctx, path, prompt, model)
	case "server":
		return r.readServer(ctx, path, prompt, model)
	default:
		return nil, fmt.Errorf("video_read: unsupported execution %q (want client or server)", execution)
	}
}

func (r *VideoReader) readClient(ctx context.Context, path, prompt, model string) (*VideoReadResult, error) {
	ffprobeBin, err := r.findBinary(r.cfg.FFprobePath, "ffprobe")
	if err != nil {
		return nil, err
	}
	ffmpegBin, err := r.findBinary(r.cfg.FFmpegPath, "ffmpeg")
	if err != nil {
		return nil, err
	}
	meta, err := probeVideoMetadata(ctx, ffprobeBin, path)
	if err != nil {
		return nil, err
	}

	const videoID = "clip"
	history := []any{
		map[string]any{
			"role": "user",
			"content": []any{
				map[string]any{"type": "input_video_reference", "execution": "client", "video_id": videoID},
				map[string]any{"type": "input_text", "text": prompt},
			},
		},
	}

	remaining := videoReadMaxInlineBytes
	readCalls := 0
	for round := 0; round < videoReadMaxRounds; round++ {
		resp, err := r.createResponse(ctx, map[string]any{
			"model":               model,
			"store":               false,
			"include":             []string{"reasoning.encrypted_content"},
			"parallel_tool_calls": false,
			"tools":               []any{map[string]any{"type": "video_read", "execution": "client"}},
			"input":               history,
		})
		if err != nil {
			return nil, err
		}
		if resp.Status != "completed" {
			return nil, fmt.Errorf("video_read: response did not complete (status: %s)", resp.Status)
		}

		calls, replay, err := parseClientVideoCalls(resp.Output, videoID)
		if err != nil {
			return nil, err
		}
		if len(calls) == 0 {
			answer, err := extractResponseAnswer(resp)
			if err != nil {
				return nil, err
			}
			return &VideoReadResult{
				Answer:    answer,
				Metadata:  meta,
				Calls:     readCalls,
				Execution: "client",
				Model:     model,
			}, nil
		}

		history = append(history, replay...)
		for _, call := range calls {
			switch call.Type {
			case "video_metadata_call":
				history = append(history, map[string]any{
					"type":      "video_metadata_call_output",
					"execution": "client",
					"call_id":   call.CallID,
					"output":    meta,
				})
			case "video_read_call":
				if call.Status != "completed" {
					return nil, fmt.Errorf("video_read: read call %s is incomplete (%s)", call.CallID, call.Status)
				}
				readCalls++
				out, used := fulfillClientVideoRead(ctx, ffmpegBin, path, meta, call, remaining)
				remaining -= used
				history = append(history, map[string]any{
					"type":      "video_read_call_output",
					"execution": "client",
					"call_id":   call.CallID,
					"status":    "completed",
					"output":    out,
				})
			}
		}
	}
	return nil, fmt.Errorf("video_read: exceeded %d client rounds without a final answer", videoReadMaxRounds)
}

func (r *VideoReader) readServer(ctx context.Context, path, prompt, model string) (*VideoReadResult, error) {
	var meta *VideoMetadata
	if ffprobeBin, err := r.findBinary(r.cfg.FFprobePath, "ffprobe"); err == nil {
		if m, perr := probeVideoMetadata(ctx, ffprobeBin, path); perr == nil {
			meta = m
		}
	}
	fileID, err := r.uploadVideoFile(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() {
		delCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = r.deleteFile(delCtx, fileID)
	}()

	resp, err := r.createResponse(ctx, map[string]any{
		"model": model,
		"tools": []any{map[string]any{"type": "video_read", "execution": "server"}},
		"input": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_video_reference", "execution": "server", "file_id": fileID},
					map[string]any{"type": "input_text", "text": prompt},
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}
	if resp.Status != "completed" {
		return nil, fmt.Errorf("video_read: response did not complete (status: %s)", resp.Status)
	}
	answer, err := extractResponseAnswer(resp)
	if err != nil {
		return nil, err
	}
	calls := 0
	for _, raw := range resp.Output {
		var hdr struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &hdr) == nil && hdr.Type == "video_read_call" {
			calls++
		}
	}
	return &VideoReadResult{
		Answer:    answer,
		Metadata:  meta,
		Calls:     calls,
		Execution: "server",
		Model:     model,
	}, nil
}

type responsesEnvelope struct {
	ID         string            `json:"id"`
	Status     string            `json:"status"`
	OutputText string            `json:"output_text"`
	Output     []json.RawMessage `json:"output"`
}

func (r *VideoReader) createResponse(ctx context.Context, body map[string]any) (*responsesEnvelope, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("video_read: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.cfg.BaseURL+"/responses", bytes.NewReader(payload))
	if err != nil {
		return nil, redactedWrap("video_read: build request: ", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "bothouse-video/0.1 (+curl-compatible)")

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, redactedWrap("video_read: request: ", err)
	}
	defer resp.Body.Close()
	raw, err := readLimitedBody(resp.Body, videoReadMaxRespBytes, "response")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("video_read: provider returned %d: %s", resp.StatusCode, redactURLSecrets(truncateForError(raw)))
	}
	var env responsesEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("video_read: parse response: %w", err)
	}
	return &env, nil
}

func (r *VideoReader) uploadVideoFile(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("video_read: open video: %w", err)
	}
	defer f.Close()

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		defer pw.Close()
		if err := mw.WriteField("purpose", "user_data"); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		part, err := mw.CreateFormFile("file", filepath.Base(path))
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, f); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.cfg.BaseURL+"/files", pr)
	if err != nil {
		return "", redactedWrap("video_read: build upload: ", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("User-Agent", "bothouse-video/0.1 (+curl-compatible)")

	resp, err := r.client.Do(req)
	if err != nil {
		return "", redactedWrap("video_read: upload file: ", err)
	}
	defer resp.Body.Close()
	raw, err := readLimitedBody(resp.Body, videoReadMaxRespBytes, "upload response")
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("video_read: file upload returned %d: %s", resp.StatusCode, redactURLSecrets(truncateForError(raw)))
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.ID) == "" {
		return "", errors.New("video_read: file upload returned no file id")
	}
	return out.ID, nil
}

func readLimitedBody(r io.Reader, limit int64, label string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("video_read: read %s: %w", label, err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("video_read: %s exceeded %d MiB limit", label, limit>>20)
	}
	return raw, nil
}

func (r *VideoReader) deleteFile(ctx context.Context, fileID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, r.cfg.BaseURL+"/files/"+fileID, nil)
	if err != nil {
		slog.Warn("video_read: build cleanup request", "file_id", fileID, "error", err)
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.APIKey)
	resp, err := r.client.Do(req)
	if err != nil {
		slog.Warn("video_read: cleanup file failed", "file_id", fileID, "error", err)
		return err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("video_read: cleanup file returned %d: %s", resp.StatusCode, redactURLSecrets(truncateForError(body)))
		slog.Warn("video_read: cleanup file error", "file_id", fileID, "error", err)
		return err
	}
	return nil
}

type videoFrameCrop struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type videoFrameSize struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type videoFrameOptions struct {
	FPS  float64         `json:"fps"`
	Crop *videoFrameCrop `json:"crop,omitempty"`
	Size *videoFrameSize `json:"size,omitempty"`
}

type clientVideoCall struct {
	Type         string             `json:"type"`
	ID           string             `json:"id"`
	CallID       string             `json:"call_id"`
	Status       string             `json:"status"`
	Execution    string             `json:"execution"`
	FileID       string             `json:"file_id"`
	VideoID      string             `json:"video_id"`
	StartSeconds *float64           `json:"start_seconds"`
	EndSeconds   *float64           `json:"end_seconds"`
	Modalities   []string           `json:"modalities"`
	Frames       *videoFrameOptions `json:"frames"`
	Compression  *float64           `json:"compression,omitempty"`
}

func parseClientVideoCalls(output []json.RawMessage, expectedVideoID string) ([]clientVideoCall, []any, error) {
	var calls []clientVideoCall
	replay := make([]any, 0, len(output))
	for _, raw := range output {
		var item map[string]any
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, nil, fmt.Errorf("video_read: parse output item: %w", err)
		}
		typ, _ := item["type"].(string)
		if typ == "video_metadata_call" || typ == "video_read_call" {
			var call clientVideoCall
			if err := json.Unmarshal(raw, &call); err != nil {
				return nil, nil, fmt.Errorf("video_read: parse %s: %w", typ, err)
			}
			implicitClient := call.Type == "video_read_call" && call.Execution == ""
			if (call.Execution != "client" && !implicitClient) || call.FileID != "" || call.VideoID != expectedVideoID || call.CallID == "" {
				return nil, nil, fmt.Errorf("video_read: unexpected video call or unknown video reference")
			}
			if call.Type == "video_read_call" && item["execution"] == nil {
				// Per OpenAI client video spec, replay requires explicit execution: "client".
				item["execution"] = "client"
			}
			calls = append(calls, call)
		}
		replay = append(replay, item)
	}
	return calls, replay, nil
}

func extractResponseAnswer(resp *responsesEnvelope) (string, error) {
	if s := strings.TrimSpace(resp.OutputText); s != "" {
		return s, nil
	}
	var parts []string
	var refusals []string
	for _, raw := range resp.Output {
		var msg struct {
			Type    string `json:"type"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		}
		if json.Unmarshal(raw, &msg) != nil || msg.Type != "message" {
			continue
		}
		for _, c := range msg.Content {
			switch c.Type {
			case "output_text", "text":
				if t := strings.TrimSpace(c.Text); t != "" {
					parts = append(parts, t)
				}
			case "refusal":
				if r := strings.TrimSpace(c.Refusal); r != "" {
					refusals = append(refusals, r)
				}
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n\n"), nil
	}
	if len(refusals) > 0 {
		return strings.Join(refusals, "\n\n"), nil
	}
	return "", errors.New("video_read: model returned no answer")
}

func (r *VideoReader) findBinary(configured, fallback string) (string, error) {
	if configured = strings.TrimSpace(configured); configured != "" {
		return configured, nil
	}
	p, err := exec.LookPath(fallback)
	if err != nil {
		return "", fmt.Errorf("video_read: %s not found on PATH: %w", fallback, err)
	}
	return p, nil
}

func probeVideoMetadata(ctx context.Context, ffprobeBin, path string) (*VideoMetadata, error) {
	out, errOut, err := runProcessGroup(ctx, ffprobeBin, "-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", path)
	if err != nil {
		return nil, fmt.Errorf("video_read: ffprobe failed: %w (%s)", err, truncateForError([]byte(errOut)))
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType         string            `json:"codec_type"`
			Width             int               `json:"width"`
			Height            int               `json:"height"`
			SampleAspectRatio string            `json:"sample_aspect_ratio"`
			AvgFrameRate      string            `json:"avg_frame_rate"`
			RFrameRate        string            `json:"r_frame_rate"`
			Duration          string            `json:"duration"`
			Tags              map[string]string `json:"tags"`
			Disposition       map[string]int    `json:"disposition"`
			SideDataList      []struct {
				Rotation *float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		return nil, fmt.Errorf("video_read: parse ffprobe output: %w", err)
	}
	videoIdx := -1
	hasAudio := false
	for i, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if st.Disposition["attached_pic"] == 1 {
				continue
			}
			if videoIdx < 0 || st.Disposition["default"] == 1 {
				videoIdx = i
			}
		case "audio":
			hasAudio = true
		}
	}
	if videoIdx < 0 {
		return nil, errors.New("video_read: file has no video stream")
	}
	vst := parsed.Streams[videoIdx]
	duration, _ := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64)
	if duration <= 0 {
		duration, _ = strconv.ParseFloat(strings.TrimSpace(vst.Duration), 64)
	}
	fps := parseFraction(vst.AvgFrameRate)
	if fps <= 0 {
		fps = parseFraction(vst.RFrameRate)
	}
	if duration <= 0 || fps <= 0 {
		return nil, errors.New("video_read: file needs a positive duration and frame rate")
	}
	width, height := vst.Width, vst.Height
	if sar := parseFraction(vst.SampleAspectRatio); sar > 0 && sar != 1 {
		width = int(math.Max(1, math.Round(float64(width)*sar)))
	}
	rot := 0
	if rStr := strings.TrimSpace(vst.Tags["rotate"]); rStr != "" {
		if rVal, err := strconv.Atoi(rStr); err == nil {
			rot = ((rVal % 360) + 360) % 360
		}
	}
	for _, sd := range vst.SideDataList {
		if sd.Rotation != nil {
			rot = ((int(math.Round(*sd.Rotation)) % 360) + 360) % 360
			break
		}
	}
	if rot == 90 || rot == 270 {
		width, height = height, width
	}
	if width <= 0 || height <= 0 {
		return nil, errors.New("video_read: invalid video dimensions")
	}
	return &VideoMetadata{
		DurationSeconds: duration,
		Width:           width,
		Height:          height,
		SourceFPS:       fps,
		HasAudio:        hasAudio,
	}, nil
}

func parseFraction(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	for _, sep := range []string{"/", ":"} {
		if a, b, ok := strings.Cut(s, sep); ok {
			num, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
			den, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
			if err1 == nil && err2 == nil && den > 0 {
				return num / den
			}
			return 0
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

type mediaReadError struct{ msg string }

func (e mediaReadError) Error() string { return e.msg }

func fulfillClientVideoRead(ctx context.Context, ffmpegBin, path string, meta *VideoMetadata, call clientVideoCall, remaining int) (any, int) {
	if call.StartSeconds == nil || call.EndSeconds == nil || math.IsNaN(*call.StartSeconds) || math.IsInf(*call.StartSeconds, 0) || math.IsNaN(*call.EndSeconds) || math.IsInf(*call.EndSeconds, 0) {
		return "Specify a finite start and end time.", 0
	}
	start := *call.StartSeconds
	end := math.Min(*call.EndSeconds, meta.DurationSeconds)
	if start < 0 || start >= end {
		return "Choose a nonempty interval inside the video.", 0
	}
	wantFrames, wantAudio, ok := validateReadModalities(call.Modalities, call.Frames)
	if !ok {
		return "Invalid modalities or frame options.", 0
	}

	out := map[string]any{}
	used := 0
	if wantFrames {
		frames, bytesUsed, err := extractVideoFrames(ctx, ffmpegBin, path, meta, start, end, *call.Frames, remaining)
		if err != nil {
			var mre mediaReadError
			if errors.As(err, &mre) {
				return mre.msg, 0
			}
			slog.Debug("video_read: frame extraction failed", "call_id", call.CallID, "error", err)
			return "The decoder could not read this interval.", 0
		}
		if len(frames) == 0 {
			return "No frame falls inside this interval. Try a wider interval.", 0
		}
		out["frames"] = frames
		used += bytesUsed
		remaining -= bytesUsed
	}
	if wantAudio && meta.HasAudio {
		audioURL, bytesUsed, err := extractVideoAudio(ctx, ffmpegBin, path, start, end, remaining)
		if err != nil {
			var mre mediaReadError
			if errors.As(err, &mre) {
				return mre.msg, 0
			}
			slog.Debug("video_read: audio extraction failed", "call_id", call.CallID, "error", err)
			return "The decoder could not read this interval.", 0
		}
		out["audio"] = map[string]any{"start_seconds": start, "audio_url": audioURL}
		used += bytesUsed
	}
	if len(out) == 0 {
		return "This video has no audio track.", 0
	}
	return out, used
}

func validateReadModalities(modalities []string, frames *videoFrameOptions) (wantFrames, wantAudio, ok bool) {
	if len(modalities) == 0 {
		return false, false, false
	}
	for _, m := range modalities {
		switch m {
		case "frames":
			wantFrames = true
		case "audio":
			wantAudio = true
		default:
			return false, false, false
		}
	}
	if wantFrames != (frames != nil) {
		return false, false, false
	}
	return wantFrames, wantAudio, true
}

func extractVideoFrames(ctx context.Context, ffmpegBin, path string, meta *VideoMetadata, start, end float64, opts videoFrameOptions, remaining int) ([]map[string]any, int, error) {
	if math.IsNaN(opts.FPS) || math.IsInf(opts.FPS, 0) || opts.FPS <= 0 {
		return nil, 0, mediaReadError{"Choose a positive frame rate."}
	}
	if math.Ceil((end-start)*opts.FPS) > videoReadMaxVideoFrames {
		return nil, 0, mediaReadError{fmt.Sprintf("Requested too many frames (limit %d). Try a shorter interval or lower fps.", videoReadMaxVideoFrames)}
	}
	var filters []string
	if opts.Crop != nil {
		c := opts.Crop
		if c.X < 0 || c.Y < 0 || c.Width <= 0 || c.Height <= 0 || c.X+c.Width > meta.Width || c.Y+c.Height > meta.Height {
			return nil, 0, mediaReadError{"Requested crop falls outside the video frame."}
		}
		filters = append(filters, fmt.Sprintf("crop=%d:%d:%d:%d", c.Width, c.Height, c.X, c.Y))
	}
	if opts.Size != nil {
		if opts.Size.Width <= 0 || opts.Size.Height <= 0 {
			return nil, 0, mediaReadError{"Requested frame size must be positive."}
		}
		filters = append(filters, fmt.Sprintf("scale=%d:%d", opts.Size.Width, opts.Size.Height))
	}
	filters = append(filters, fmt.Sprintf("fps=%.6g:start_time=0", opts.FPS))

	tmpDir, err := os.MkdirTemp("", "bothouse-vr-*")
	if err != nil {
		return nil, 0, err
	}
	defer os.RemoveAll(tmpDir)

	pattern := filepath.Join(tmpDir, "f_%05d.jpg")
	args := []string{
		"-v", "error",
		"-ss", strconv.FormatFloat(start, 'f', 6, 64),
		"-t", strconv.FormatFloat(end-start, 'f', 6, 64),
		"-i", path,
		"-an",
		"-vf", strings.Join(filters, ","),
		"-q:v", strconv.Itoa(videoReadJPEGQuality),
		pattern,
	}
	if _, errOut, err := runProcessGroup(ctx, ffmpegBin, args...); err != nil {
		return nil, 0, fmt.Errorf("ffmpeg frames: %w (%s)", err, truncateForError([]byte(errOut)))
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, 0, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jpg") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	frames := make([]map[string]any, 0, len(names))
	used := 0
	lastTS := -math.Inf(1)
	for i, name := range names {
		ts := start + float64(i)/opts.FPS
		if ts >= end || ts >= meta.DurationSeconds || ts <= lastTS {
			break
		}
		raw, err := os.ReadFile(filepath.Join(tmpDir, name))
		if err != nil {
			return nil, 0, err
		}
		if len(raw) > videoReadMaxJPEGBytes {
			return nil, 0, mediaReadError{"A sampled frame exceeds the image size limit. Try smaller frames."}
		}
		url := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(raw)
		if used+len(url) > remaining {
			return nil, 0, mediaReadError{videoReadTooLargeMsg}
		}
		used += len(url)
		lastTS = ts
		frames = append(frames, map[string]any{
			"timestamp_seconds": math.Round(ts*1000) / 1000,
			"image_url":         url,
		})
	}
	return frames, used, nil
}

func extractVideoAudio(ctx context.Context, ffmpegBin, path string, start, end float64, remaining int) (string, int, error) {
	dur := end - start
	if dur < videoReadMinAudioSec {
		return "", 0, mediaReadError{"Request at least 12.5 milliseconds of audio."}
	}
	samples := int(math.Round(dur * videoReadAudioRate))
	estBytes := len("data:audio/wav;base64,") + 4*((44+2*samples+2)/3)
	limit := remaining
	if videoReadMaxAudioURLBytes < limit {
		limit = videoReadMaxAudioURLBytes
	}
	if estBytes > limit {
		return "", 0, mediaReadError{videoReadTooLargeMsg}
	}

	cmd := exec.CommandContext(ctx, ffmpegBin,
		"-v", "error",
		"-ss", strconv.FormatFloat(start, 'f', 6, 64),
		"-t", strconv.FormatFloat(dur, 'f', 6, 64),
		"-i", path,
		"-vn",
		"-ac", "1",
		"-ar", strconv.Itoa(videoReadAudioRate),
		"-c:a", "pcm_s16le",
		"-f", "wav",
		"pipe:1",
	)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	killGroupOnCancel(cmd)
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return "", 0, fmt.Errorf("ffmpeg audio: %w (%s)", err, truncateForError(errBuf.Bytes()))
	}
	wav := out.Bytes()
	// A valid WAV needs at least the 44-byte header plus sample payload.
	if len(wav) <= 44 {
		return "", 0, mediaReadError{"The decoder could not extract audio for this interval."}
	}
	url := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)
	if len(url) > limit {
		return "", 0, mediaReadError{videoReadTooLargeMsg}
	}
	return url, len(url), nil
}
