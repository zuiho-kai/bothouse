// Package progress interprets tool results for platform cards.
package progress

import (
	"strings"

	"github.com/chenhg5/cc-connect/core/model"
)

type Outcome string

const (
	Unknown   Outcome = "unknown"
	Succeeded Outcome = "succeeded"
	Failed    Outcome = "failed"
)

// ToolOutcome gives explicit failures priority. A completed call alone
// gives no evidence that the underlying command succeeded.
func ToolOutcome(item model.ProgressCardEntry) Outcome {
	if (item.Success != nil && !*item.Success) || (item.ExitCode != nil && *item.ExitCode != 0) {
		return Failed
	}
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "failed", "failure", "error":
		return Failed
	case "success", "succeeded", "ok":
		return Succeeded
	}
	if item.Success != nil || item.ExitCode != nil {
		return Succeeded
	}
	return Unknown
}
