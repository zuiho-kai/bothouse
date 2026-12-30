package livestream

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type PreviewSource struct {
	Input io.ReadCloser
}

func (PreviewSource) Name() string { return "preview" }
func (PreviewSource) Room() string { return "local" }

func (source PreviewSource) Run(ctx context.Context, ready func(), emit func(Message)) error {
	stop := context.AfterFunc(ctx, func() { source.Input.Close() })
	defer stop()
	lines := bufio.NewScanner(source.Input)
	lines.Buffer(make([]byte, 4096), 4096)
	ready()
	line := 0
	for lines.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line++
		var event struct {
			ViewerID string `json:"viewer_id"`
			Text     string `json:"text"`
		}
		data := lines.Bytes()
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if !utf8.Valid(data) || !json.Valid(data) || decoder.Decode(&event) != nil ||
			!validViewerID(event.ViewerID) || strings.TrimSpace(event.Text) == "" || utf8.RuneCountInString(event.Text) > 300 {
			return Permanent(fmt.Errorf("preview: invalid chat on line %d", line))
		}
		emit(Message{ViewerID: event.ViewerID, Text: event.Text})
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if lines.Err() != nil {
		return Permanent(fmt.Errorf("preview: could not read line %d (limit 4096 bytes)", line+1))
	}
	return nil
}

func validViewerID(id string) bool {
	return id != "" && len(id) <= 64 && !strings.ContainsAny(id, ", \t\r\n")
}

type PreviewOptions struct {
	Activity      StageActivity
	AllowFrom     string
	Pet           string
	Pets          string
	Model         LocalModel
	YouTubeChatID string
}

type SayCue struct {
	Type string `json:"type"`
	Pet  string `json:"pet"`
	Text string `json:"text,omitempty"`
	Turn string `json:"turn,omitempty"`
}

type livePreviewSource struct {
	Source
	cancel context.CancelCauseFunc
}

func (source livePreviewSource) Run(ctx context.Context, ready func(), emit func(Message)) error {
	err := source.Source.Run(ctx, ready, emit)
	if err != nil && ctx.Err() == nil {
		source.cancel(err)
	}
	return err
}

func Preview(ctx context.Context, input io.ReadCloser, preview PreviewOptions, send func(context.Context, SayCue) error) error {
	var source Source = PreviewSource{Input: input}
	validate := validViewerID
	if preview.YouTubeChatID != "" {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		source = livePreviewSource{Source: YouTubeSource{ChatID: preview.YouTubeChatID}, cancel: cancel}
		validate = validChannelID
	}
	settings := map[string]any{"allow_from": preview.AllowFrom}
	if preview.Pets != "" {
		settings["public_pets"] = preview.Pets
	}
	options, err := ParseOptions(source.Name(), settings, validate)
	if err != nil {
		return err
	}
	if preview.Pet == "" {
		preview.Pet = "main"
	}
	options.Model = preview.Model
	options.Activity = preview.Activity
	if send == nil {
		return fmt.Errorf("preview: public broadcast required")
	}
	room := NewRoom(source, options)
	room.stdinPreview = preview.YouTubeChatID == ""
	err = room.Run(ctx, func(ctx context.Context, reply PublicReply) error {
		pet := reply.Pet
		if pet == "" {
			pet = preview.Pet
		}
		return send(ctx, SayCue{Type: "say", Pet: pet, Text: reply.Text, Turn: reply.Turn})
	})
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}
