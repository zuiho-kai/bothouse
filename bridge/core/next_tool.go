//go:build nextmac

package core

func init() {
	RegisterTapTool(TapTool{
		Name:        "follow_work",
		Description: "Interpret an explicit follow-up to a listed Next item from the current human turn. Never use for scheduled tasks. Do not approve on the person's behalf. Ask a question if ambiguous.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"ticket", "action"}, "properties": map[string]any{
			"ticket": map[string]string{"type": "string"},
			"action": map[string]any{"type": "string", "enum": []string{"confirm", "discard", "progress", "result", "revise", "cancel", "accept", "reject"}, "description": "confirm or discard a proposal. progress lists tasks. result reads a receipt. revise applies the person's change or request to redo. cancel stops work. accept or reject records an explicit human verdict only."},
			"slot":   map[string]string{"type": "integer", "description": "Current target slot. Omit only for general progress."},
		}},
		Handle: followNextWork,
	})
	RegisterTapTool(TapTool{
		Name:        "propose_work",
		Description: "Propose work for the current Next ticket only. Never execute, delegate or approve. Never for scheduling or reminders. Single one-off background task or one author and an independent reviewer. Use the user's original language for criteria. For software delivery propose a runnable artifact, independent review and repair when available unless the person asks otherwise.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"ticket", "lead", "criteria"}, "properties": map[string]any{
			"reference":    map[string]string{"type": "string", "description": "For independent tests against existing code, the exact absolute source path the person specified. Omit if none."},
			"ticket":       map[string]string{"type": "string"},
			"lead":         map[string]string{"type": "string", "description": "Author CLI identifier from this turn"},
			"reviewer":     map[string]string{"type": "string", "description": "Reviewer CLI identifier. The bridge starts a fresh read-only session, which may use the same CLI as the author. Honor requested roles."},
			"criteria":     map[string]string{"type": "string", "description": "Testable delivery conditions from this request"},
			"artifact":     map[string]string{"type": "string", "description": "One filename, no path. Required for review. For a multi-file project, use a .zip filename. The bridge packages the project files. For a single file, keep its original extension."},
			"repair":       map[string]string{"type": "boolean", "description": "Propose correction and recheck for actionable failures until verified, stopped or blocked."},
			"repairRounds": map[string]any{"type": "integer", "minimum": 0, "description": "Only when the person explicitly specifies a maximum number of corrections, excluding the initial implementation. Zero means review without correction. Otherwise omit this field. Never invent a count."},
		}},
		Handle: proposeNextWork,
	})
}
