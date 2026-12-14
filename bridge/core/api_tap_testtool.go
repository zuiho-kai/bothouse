//go:build taptest

package core

import (
	"context"
	"encoding/json"
	"log/slog"
)

// bothouse_test_echo exists only in a binary built with `-tags taptest`. It is the sample of a
// bridge tool with arguments and approval, and the tool used to check the /tap path end to end:
// it logs the arguments as the handler got them, and asks for approval when "ask" is true.
// It is not a probe, so a taptest binary also mounts the bridge's server outside channel folders.

func init() {
	type echoArgs struct {
		Text string `json:"text"`
		Ask  bool   `json:"ask"`
	}
	RegisterTapTool(TapTool{
		Name:        "bothouse_test_echo",
		Description: "Test tool: returns the given text. With ask=true the bridge asks the user for approval first.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string", "description": "Text to return."},
				"ask":  map[string]any{"type": "boolean", "description": "Ask the user for approval first."},
			},
			"required": []string{"text"},
		},
		Approval: func(args json.RawMessage) (string, bool) {
			var a echoArgs
			_ = json.Unmarshal(args, &a)
			return "echo: " + a.Text, a.Ask
		},
		Handle: func(_ context.Context, call TapCall) (string, error) {
			var a echoArgs
			if err := json.Unmarshal(call.Args, &a); err != nil {
				return "", err
			}
			slog.Info("bridge test tool", "session", call.Caller.SessionKey, "args", string(call.Args))
			return "echo: " + a.Text, nil
		},
	})
}
