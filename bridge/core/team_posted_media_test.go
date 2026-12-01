package core

import (
	"context"
	"strings"
	"testing"
)

// A file the lead already released for the task is not posted again when the report that hands
// the same file back is released; a changed file with the same name is.
func TestHeldReportSkipsFileAlreadyPostedForTask(t *testing.T) {
	for _, tc := range []struct {
		name, chat string
		board      int
		data       string
		want       string
	}{
		{"same task and content", "discord:111", 1885, "mp4", "compare.jpg"},
		{"same name, new content", "discord:111", 1885, "old cut", "compare.jpg|demo-v3.mp4"},
		{"posted for another task", "discord:111", 7, "mp4", "compare.jpg|demo-v3.mp4"},
		{"posted in another chat", "discord:999", 1885, "mp4", "compare.jpg|demo-v3.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p, key := heldMediaFixture(t, "")
			e.attachmentSendEnabled = true
			sent := []FileAttachment{{FileName: "demo-v3.mp4", MimeType: "video/mp4", Data: []byte(tc.data)}}
			if err := e.SendToSessionWithOptions(tc.chat, "成片", nil, sent, SendOptions{BoardID: tc.board}); err != nil {
				t.Fatal(err)
			}
			before := len(p.sentMedia())
			if before != 1 {
				t.Fatalf("early release posted %d files", before)
			}
			if err := e.deliverHeldReport(key, "合格", false); err != nil {
				t.Fatal(err)
			}
			checkPosted(t, p.sentMedia()[before:], tc.want)
		})
	}
}

// The release that carries the file itself: the report leaves its copy to that send.
func TestHeldReportLeavesCarriedFileToTheRelease(t *testing.T) {
	e, p, key := heldMediaFixture(t, "")
	if err := e.deliverHeldReport(key, "合格", false, mediaSum([]byte("mp4"))); err != nil {
		t.Fatal(err)
	}
	checkPosted(t, p.sentMedia(), "compare.jpg")
}

// A second report of the task with the same files (batch, rework of the text) posts no second copy;
// the record names the original also when the posted copy was re-encoded.
func TestExitFilesPostedOncePerTask(t *testing.T) {
	e, p, _ := heldMediaFixture(t, "")
	enc := exitVideoTranscoder
	t.Cleanup(func() { exitVideoTranscoder = enc })
	exitVideoTranscoder = func(context.Context, []byte, string, int) ([]byte, error) { return []byte("small"), nil }
	big := []FileAttachment{{FileName: "cut.mp4", MimeType: "video/mp4", Data: make([]byte, exitVideoMaxBytes+1)}}
	for i := 0; i < 2; i++ {
		e.postExitFiles(context.Background(), p, "discord:111", "discord:111", 1885, big, nil)
	}
	if got := p.sentMedia(); len(got) != 1 {
		t.Fatalf("posted %q, want one copy", got)
	}
}

func checkPosted(t *testing.T, got []string, want string) {
	t.Helper()
	var names []string
	for _, g := range got {
		f := strings.Fields(g)
		n := f[len(f)-1]
		if strings.HasSuffix(n, ".mp4") {
			n = "demo-v3.mp4" // uploaded under an ASCII name
		}
		names = append(names, n)
	}
	if strings.Join(names, "|") != want {
		t.Fatalf("posted %q, want %q", names, want)
	}
}
