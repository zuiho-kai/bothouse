package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// stubOptionalButtonPlatform is an InlineButtonSender whose buttons depend on
// the connected client, like cloud_web and bridge adapters.
type stubOptionalButtonPlatform struct {
	stubInlineButtonPlatform
	available bool
}

func (p *stubOptionalButtonPlatform) InlineButtonsAvailable(any) bool { return p.available }

func (p *stubOptionalButtonPlatform) SendWithButtons(ctx context.Context, rc any, content string, buttons [][]ButtonOption) error {
	if !p.available {
		return p.Send(ctx, rc, content)
	}
	return p.stubInlineButtonPlatform.SendWithButtons(ctx, rc, content, buttons)
}

// The reply sentence must stay the exact tail of the full prompt in every
// language, or sendPermissionPrompt can no longer drop it for button platforms.
func TestPermissionReplyLineIsPromptTail(t *testing.T) {
	for lang, prompt := range messages[MsgPermissionPrompt] {
		line := messages[MsgPermissionReplyLine][lang]
		if line == "" || !strings.HasSuffix(prompt, "\n\n"+line) {
			t.Errorf("%s: MsgPermissionPrompt must end with MsgPermissionReplyLine %q", lang, line)
		}
	}
}

func TestSendPermissionPrompt_ReplyLineOnlyWithoutButtons(t *testing.T) {
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		e := newTestEngine()
		e.i18n.SetLang(lang)
		line := e.i18n.T(MsgPermissionReplyLine)
		prompt := fmt.Sprintf(e.i18n.T(MsgPermissionPrompt), "Bash", "rm -rf /tmp/x") + "\n\ndelegation suffix"
		body := fmt.Sprintf(e.i18n.T(MsgPermCardBody), "Bash", "rm -rf /tmp/x")

		// Buttons render: tool and input stay, the reply sentence goes.
		for name, p := range map[string]*stubInlineButtonPlatform{
			"always":    {stubPlatformEngine: stubPlatformEngine{n: "discord"}},
			"available": nil,
		} {
			var target Platform = p
			if p == nil {
				op := &stubOptionalButtonPlatform{available: true}
				op.n = "cloud_web"
				p, target = &op.stubInlineButtonPlatform, op
			}
			e.sendPermissionPrompt(target, "ctx", prompt, "Bash", "rm -rf /tmp/x")
			if strings.Contains(p.buttonContent, line) {
				t.Errorf("%s/%s: button prompt still carries the reply sentence: %q", lang, name, p.buttonContent)
			}
			if !strings.Contains(p.buttonContent, body) || !strings.HasSuffix(p.buttonContent, "delegation suffix") {
				t.Errorf("%s/%s: button prompt lost tool body or suffix: %q", lang, name, p.buttonContent)
			}
			if len(p.buttonRows) != 2 {
				t.Errorf("%s/%s: expected 2 button rows, got %d", lang, name, len(p.buttonRows))
			}
		}

		// No buttons: the reply sentence is the only way to answer, keep it.
		plain := &stubPlatformEngine{n: "plain"}
		e.sendPermissionPrompt(plain, "ctx", prompt, "Bash", "rm -rf /tmp/x")
		if len(plain.sent) != 1 || !strings.Contains(plain.sent[0], line) {
			t.Errorf("%s/plain: expected reply sentence in %v", lang, plain.sent)
		}
		off := &stubOptionalButtonPlatform{available: false}
		off.n = "cloud_web"
		e.sendPermissionPrompt(off, "ctx", prompt, "Bash", "rm -rf /tmp/x")
		if len(off.sent) != 1 || !strings.Contains(off.sent[0], line) {
			t.Errorf("%s/buttons-undeclared: expected reply sentence in %v", lang, off.sent)
		}
	}
}
