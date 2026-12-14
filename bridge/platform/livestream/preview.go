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
	AllowFrom string
	Pet       string
	Model     LocalModel
}

type SayCue struct {
	Type string `json:"type"`
	Pet  string `json:"pet"`
	Text string `json:"text"`
}

func Preview(ctx context.Context, input io.ReadCloser, preview PreviewOptions, send func(context.Context, SayCue) error) error {
	options, err := ParseOptions("preview", map[string]any{"allow_from": preview.AllowFrom}, validViewerID)
	if err != nil {
		return err
	}
	if preview.Pet == "" {
		preview.Pet = "main"
	}
	options.Model = preview.Model
	if send == nil {
		return fmt.Errorf("preview: public broadcast required")
	}
	return NewRoom(PreviewSource{Input: input}, options).Run(ctx, func(ctx context.Context, reply PublicReply) error {
		return send(ctx, SayCue{Type: "say", Pet: preview.Pet, Text: reply.Text})
	})
}
