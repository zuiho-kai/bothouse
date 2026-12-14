package livestream

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestPublicReplyRejectsToolCallsAndNonFinalText(t *testing.T) {
	for _, response := range []string{
		`{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"say this"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"say this","tool_calls":[{}]}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"say this","function_call":{}}}]}`,
		`{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"partial"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"<think>draft</think>"}}]}`,
	} {
		if _, err := decodeReply(strings.NewReader(response)); err == nil {
			t.Errorf("unexpected public reply for %s", response)
		}
	}
}

func TestPreviewRejectsControlFieldsAndMissingModel(t *testing.T) {
	for _, field := range []string{"kind", "type", "topic", "model", "pet", "tools", "role"} {
		input := `{"viewer_id":"viewer","text":"hello","` + field + `":"override"}`
		source := PreviewSource{Input: io.NopCloser(strings.NewReader(input))}
		err := source.Run(t.Context(), func() {}, func(Message) { t.Error("control field passed admission") })
		if err == nil {
			t.Errorf("accepted %q", field)
		}
	}
	input := io.NopCloser(strings.NewReader(`{"viewer_id":"viewer","text":"hello"}`))
	err := Preview(t.Context(), input, PreviewOptions{AllowFrom: "all"}, func(context.Context, SayCue) error {
		t.Error("missing model produced a broadcast")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "model unavailable") {
		t.Fatalf("expected missing model error, got %v", err)
	}
}
