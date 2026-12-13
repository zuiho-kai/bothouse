package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// VideoReadToolName is the MCP bridge tool name exposed through `bothouse mcp-tap`.
const VideoReadToolName = "video_read"

var videoReadEnabled atomic.Bool

// SetVideoReadEnabled toggles whether the video_read bridge MCP tool is advertised and callable.
func SetVideoReadEnabled(enabled bool) {
	videoReadEnabled.Store(enabled)
}

// VideoReadEnabled reports whether the bridge has video_read enabled.
func VideoReadEnabled() bool {
	return videoReadEnabled.Load()
}

func init() {
	type videoReadArgs struct {
		Path      string `json:"path"`
		Prompt    string `json:"prompt,omitempty"`
		Execution string `json:"execution,omitempty"`
	}
	RegisterTapTool(TapTool{
		Name:        VideoReadToolName,
		Enabled:     VideoReadEnabled,
		Description: "Inspect a local video file natively using the Responses API video_read tool (samples frames and audio on demand across timestamps). Use this on local video attachments or downloaded videos before planning edits.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Local path to the video file (for example .mp4, .mov, .webm, .mkv).",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "Question or analysis instructions for reading the video (visual details, timestamps, audio/dialogue).",
				},
				"execution": map[string]any{
					"type":        "string",
					"enum":        []string{"client", "server"},
					"description": "Optional override: client keeps the file local via ffmpeg sampling; server uploads via Files API.",
				},
			},
			"required": []string{"path"},
		},
		Handle: func(ctx context.Context, call TapCall) (string, error) {
			var args videoReadArgs
			if len(call.Args) > 0 {
				if err := json.Unmarshal(call.Args, &args); err != nil {
					return "", fmt.Errorf("video_read: invalid arguments: %w", err)
				}
			}
			path := strings.TrimSpace(args.Path)
			if path == "" {
				return "", errors.New("video_read: path is required")
			}
			if !filepath.IsAbs(path) && strings.TrimSpace(call.Caller.WorkDir) != "" {
				path = filepath.Join(call.Caller.WorkDir, path)
			}
			if wd := strings.TrimSpace(call.Caller.WorkDir); wd != "" && AccessLevelOfMode(call.Caller.Mode) != AccessFull {
				allowed := append([]string{wd}, call.Caller.AddDirs...)
				inside, err := PathInsideDirs(path, allowed)
				if err != nil || !inside {
					return "", errors.New("video_read: path is outside the channel folder")
				}
			}
			var vr *VideoReader
			if call.Server != nil {
				vr = call.Server.VideoReader()
			}
			if vr == nil {
				return "", fmt.Errorf("%w: enable [video_read] with an API key in config.toml", ErrVideoReadDisabled)
			}
			res, err := vr.Read(ctx, VideoReadRequest{
				Path:      path,
				Prompt:    args.Prompt,
				Execution: args.Execution,
			})
			if err != nil {
				return "", err
			}
			return FormatVideoReadResult(res), nil
		},
	})
}

// FormatVideoReadResult formats a VideoReadResult with a concise metadata header.
func FormatVideoReadResult(res *VideoReadResult) string {
	if res == nil {
		return ""
	}
	if res.Metadata == nil {
		return res.Answer
	}
	header := fmt.Sprintf("[video_read: %.2fs, %dx%d, %.2ffps, audio=%t, calls=%d, mode=%s]",
		res.Metadata.DurationSeconds,
		res.Metadata.Width,
		res.Metadata.Height,
		res.Metadata.SourceFPS,
		res.Metadata.HasAudio,
		res.Calls,
		res.Execution,
	)
	if strings.TrimSpace(res.Answer) == "" {
		return header
	}
	return header + "\n\n" + res.Answer
}
