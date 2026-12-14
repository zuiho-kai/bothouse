package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// An image that cannot be saved locally must still reach the model as base64.
func TestClaudeSendImageSaveFailureKeepsImage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// workDir is a regular file, so the attachments dir cannot be created.
	workDir := filepath.Join(t.TempDir(), "notadir")
	if err := os.WriteFile(workDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	stdin := &bufWriteCloser{}
	cs := &claudeSession{events: make(chan core.Event, 8), ctx: ctx, stdin: stdin, workDir: workDir}
	cs.alive.Store(true)

	img := core.ImageAttachment{MimeType: "image/png", Data: []byte("png")}
	if err := cs.Send("看图", "", []core.ImageAttachment{img}, nil); err != nil {
		t.Fatal(err)
	}
	var msg struct {
		Message struct {
			Content []map[string]any `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdin.Bytes()), &msg); err != nil {
		t.Fatalf("stdin %q: %v", stdin.String(), err)
	}
	for _, p := range msg.Message.Content {
		if p["type"] == "image" {
			return
		}
	}
	t.Fatalf("image part dropped: %s", stdin.String())
}
