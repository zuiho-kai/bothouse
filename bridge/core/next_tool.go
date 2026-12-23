//go:build nextmac

package core

func init() {
	environment := map[string]any{"type": "string", "enum": []string{"offline", "session"}, "description": "Required for proposals, confirm and revise. Can implementation AND verification finish in a fresh directory using only provided inputs and named read-only references? Choose offline. If live access or changes to existing projects are needed, choose session and handle there with existing permissions."}
	RegisterTapTool(TapTool{
		Name:        "follow_work",
		Description: "Only for the current sender's explicit Next follow-up. Use lookup to read this ticket's slots unless replying to a specific receipt. Ignore quotes, examples, negations and schedules. Ask if ambiguous.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"ticket", "action"}, "properties": map[string]any{
			"environment": environment,
			"ticket":      map[string]string{"type": "string"},
			"action":      map[string]any{"type": "string", "enum": []string{"lookup", "confirm", "discard", "progress", "result", "revise", "cancel", "accept", "reject"}, "description": "lookup privately lists slots. confirm or discard a proposal. progress lists tasks. result reads a receipt. revise applies a change or redo. cancel stops work. accept or reject records an explicit human verdict only."},
			"slot":        map[string]string{"type": "integer", "description": "Current target slot. Omit for lookup or general progress."},
		}},
		Handle: followNextWork,
	})
	RegisterTapTool(TapTool{
		Name:        "propose_work",
		Description: "Start an explicitly requested standalone offline deliverable using the current Next ticket. The worker has a new directory, no network, live services or project session. Never use to access live repositories, merge changes, deploy, schedule, advise or discuss plans. Handle those in the current session. Public file delivery requires the sender's consent. Use the sender's language. Only assign review and repair within the requested scope.",
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"ticket", "lead", "criteria", "environment"}, "properties": map[string]any{
			"backgroundRequest": map[string]string{"type": "string", "description": "For text-only work, quote the exact words explicitly requesting background execution. Omit for files. Never infer from task length."},
			"reference":         map[string]string{"type": "string", "description": "For independent tests against existing code, the exact absolute source path the person specified. Omit if none."},
			"environment":       environment,
			"ticket":            map[string]string{"type": "string"},
			"lead":              map[string]string{"type": "string", "description": "Author CLI identifier from this turn"},
			"reviewer":          map[string]string{"type": "string", "description": "Reviewer CLI identifier. The bridge starts a fresh read-only session, which may use the same CLI as the author. Honor requested roles."},
			"criteria":          map[string]string{"type": "string", "description": "Testable delivery conditions from this request"},
			"artifact":          map[string]string{"type": "string", "description": "One filename, no path. Required for review. For a multi-file project, use a .zip filename. The bridge packages the project files. For a single file, keep its original extension."},
			"repair":            map[string]string{"type": "boolean", "description": "Propose correction and recheck for actionable failures until verified, stopped or blocked."},
			"repairRounds":      map[string]any{"type": "integer", "minimum": 0, "description": "Only when the person explicitly specifies a maximum number of corrections, excluding the initial implementation. Zero means review without correction. Otherwise omit this field. Never invent a count."},
		}},
		Handle: proposeNextWork,
	})
}
