package discord

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// An image attachment arriving slowly but steadily is received whole even when the transfer takes
// longer than core.HTTPClient's total timeout (it used to be cut off and the message went on without it).
func TestDownloadURLSlowButSteadyNotCut(t *testing.T) {
	old := core.HTTPClient.Timeout
	core.HTTPClient.Timeout = 300 * time.Millisecond
	t.Cleanup(func() { core.HTTPClient.Timeout = old })
	img := []byte(strings.Repeat("\x89PNG-image-bytes", 4000))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := len(img) / 20
		for i := 0; i < len(img); i += step { // 20 chunks 50ms apart: ~1s
			w.Write(img[i:min(i+step, len(img))])
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	data, err := downloadURL(srv.URL + "/image.png")
	if err != nil {
		t.Fatalf("slow attachment cut off: %v", err)
	}
	if string(data) != string(img) {
		t.Fatalf("got %d bytes, want %d", len(data), len(img))
	}
}
