package livestream

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/livestage"
)

func TestPreviewFollowsSelectedStageBetweenViewerTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	transition := make(chan struct{})
	stage := httptest.NewServer(http.HandlerFunc(func(output http.ResponseWriter, request *http.Request) {
		if request.URL.RequestURI() != "/live/events?pet=host" {
			t.Error("wrong stage subscription")
		}
		output.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		fmt.Fprint(output, "data: {\"type\":\"start\"}\n\n")
		output.(http.Flusher).Flush()
		select {
		case <-request.Context().Done():
			return
		case <-transition:
		}
		fmt.Fprint(output, "data: {\"type\":\"transition\",\"text\":\"painting\"}\n\n")
		output.(http.Flusher).Flush()
		<-request.Context().Done()
	}))
	defer stage.Close()
	show, stop, err := livestage.Follow(ctx, stage.Listener.Addr().(*net.TCPAddr).Port, "host", "shelter")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	old, _, finish := livestage.Turn(show, "shelter")
	defer finish()
	model := httptest.NewServer(http.HandlerFunc(func(output http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Error(err)
		}
		topic := "unexpected"
		if strings.Contains(string(body), "shelter") {
			topic = "shelter"
		} else if strings.Contains(string(body), "painting") {
			topic = "painting"
		}
		fmt.Fprintf(output, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, topic)
	}))
	defer model.Close()
	options := PreviewOptions{Pet: "host", AllowFrom: "first,second", Model: LocalModel{
		Name: "fixture", Port: model.Listener.Addr().(*net.TCPAddr).Port, Topic: "shelter",
	}}
	input := io.NopCloser(strings.NewReader(`{"viewer_id":"first","text":"What to bring?"}
{"viewer_id":"second","text":"What to bring?"}`))
	var answers []string
	err = Preview(show, input, options, func(_ context.Context, cue SayCue) error {
		answers = append(answers, cue.Text)
		if len(answers) == 1 {
			close(transition)
			<-old.Done()
		}
		return nil
	})
	if err != nil || strings.Join(answers, ",") != "shelter,painting" {
		t.Fatalf("preview replies %v, error %v", answers, err)
	}
}
