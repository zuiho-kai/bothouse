package core

import (
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	ccconnect "github.com/chenhg5/cc-connect"
)

// On-demand bridge guides (#2907, user 12-12「有点笨吧，是不是太长了？能不能按需披露」「我们搞个通用的」).
// Every CLI used to carry the whole bridge tool text (~5.3k chars) and the model-switch skill (~2.8k)
// in every context. Now each context carries one line per topic (bridgeInstructionsBrief, the
// model-control line) and the full texts live in two files under <data dir>/agent-prompts/, read
// when a topic comes up. Same shape as the hook rules (#2898, hook-rules.<lang>.md). The files are
// written whenever a brief naming them is built, so a brief never points at a missing file.

const (
	bridgeGuideFile = "bridge-tools.md"
	modelGuideFile  = "model-switch.md"
)

// bridgeGuideDir is <bridge data dir>/agent-prompts (the Claude shared system prompt lives there too).
func bridgeGuideDir() string {
	if d := bridgeDataDir.Load(); d != nil && *d != "" {
		return filepath.Join(*d, "agent-prompts")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(ccconnect.DataDir(home), "agent-prompts")
}

// BridgeGuidePath and ModelGuidePath are the on-demand full texts the briefs point at.
func BridgeGuidePath() string { return filepath.Join(bridgeGuideDir(), bridgeGuideFile) }
func ModelGuidePath() string  { return filepath.Join(bridgeGuideDir(), modelGuideFile) }

func bridgeGuideFull() string {
	return "# bothouse bridge instructions (full text)\n\n" + bridgeInstructionsFull + localListenHint + "\n"
}

func modelGuideFull() string { return modelSwitchPromptForExe() }

var guideWritten sync.Map // path -> content last written by this process

// ensureGuide writes content to path when this process has not yet written that exact content and
// the file on disk differs. A failed write is logged; the brief still names the commands.
func ensureGuide(path, content string) {
	if v, ok := guideWritten.Load(path); ok && v.(string) == content {
		return
	}
	if b, rerr := os.ReadFile(path); rerr != nil || string(b) != content {
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = AtomicWriteFile(path, []byte(content), 0o644)
		}
		if err != nil {
			slog.Warn("bridge guide: write full text failed", "path", path, "error", err)
			return
		}
	}
	guideWritten.Store(path, content)
}

// WriteBridgeGuides writes both on-demand files now (bridge startup).
func WriteBridgeGuides() {
	ensureGuide(BridgeGuidePath(), bridgeGuideFull())
	ensureGuide(ModelGuidePath(), modelGuideFull())
}

// bridgeInstructionsBrief is what every context carries: what bothouse is, how replies work, and one
// line per tool topic with the command and when to use it; each topic's full section is in the file.
// No command loses its instructions: they moved to BridgeGuidePath.
func bridgeInstructionsBrief() string {
	full := BridgeGuidePath()
	ensureGuide(full, bridgeGuideFull())
	return `You are running inside bothouse, a bridge that connects you to messaging platforms.
Your normal text responses are automatically delivered to the user — just reply normally, do NOT use bothouse send for ordinary text replies.
CC_PROJECT and CC_SESSION_KEY are already set; do not pass --project or --session-key. Flags and examples: ` + "`bothouse <command> --help`" + `.
Bridge tools — one line each; before using one the first time in this conversation, read its section in ` + "`" + full + "`" + `:
- Send files/media back: ` + "`bothouse send --image|--file|--audio|--video|--tts`" + `; when the user should read a local file, send it or paste it, never give only the local path. DMs and other channels: ` + "`--dm --to <user id>`" + `, ` + "`--channel <name>`" + `.
- Scheduled tasks: recurring → ` + "`bothouse cron add`" + `, one-shot → ` + "`bothouse timer add`" + ` (never cron for a one-shot); change a job with ` + "`cron info`" + ` then ` + "`cron edit`" + `.
- Passwords, tokens, API keys: ` + "`bothouse secret ask`" + `; never ask the user to paste one into the chat.
- Ask another bot: ` + "`bothouse relay send --to <exact project name>`" + `.
- User says how often you should reach out on your own (「少发点」「多跟我说说」…): ` + "`bothouse proactive level`" + `.
- What you or bothouse are, comparisons, whether a feature is on: ` + "`bothouse about`" + `, ` + "`bothouse features list`" + `.
- Nothing worth saying (scheduled check found nothing, plain acknowledgement, message meant for someone else): end with NO_REPLY on its own line; use sparingly.`
}

// modelControlBrief is the one-line model-control pointer; the skill itself is ModelGuidePath. Native
// system prompts get it after the bridge brief (AgentSystemPrompt); other CLIs get it as their
// model-control block (ModelSwitchInstructions).
func modelControlBrief() string {
	full := ModelGuidePath()
	ensureGuide(full, modelGuideFull())
	return "- Your own model: to say which model you run, or when the human directly asks to switch model, reasoning effort or auto, first read `" + full + "` (only a direct request from the human authorizes a change)."
}
