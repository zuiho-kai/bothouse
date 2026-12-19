//go:build nextmac

package core

func init() {
	RegisterTapTool(TapTool{
		Name:        "propose_work",
		Description: "Propose work for the current Next ticket only. Never execute, delegate or approve. Single background task or one author and an independent reviewer. Use the user's original language for criteria. Set repair only when requested.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"ticket", "lead", "criteria"}, "properties": map[string]any{
			"reference": map[string]string{"type": "string", "description": "For independent tests against existing code, the exact absolute source path the person specified. Omit if none."},
			"ticket":    map[string]string{"type": "string"},
			"lead":      map[string]string{"type": "string", "description": "Author CLI identifier from this turn"},
			"reviewer":  map[string]string{"type": "string", "description": "Distinct CLI identifier for independent review"},
			"criteria":  map[string]string{"type": "string", "description": "Testable delivery conditions from this request"},
			"artifact":  map[string]string{"type": "string", "description": "Filename for code, no path. Required for review."},
			"repair":    map[string]string{"type": "boolean", "description": "Allow one correction and recheck"},
		}},
		Handle: proposeNextWork,
	})
}
