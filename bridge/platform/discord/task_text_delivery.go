package discord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func (p *Platform) PrepareTaskText(text string) []string {
	return core.SplitMessageCodeFenceAware(wrapTablesInCodeBlocks(linkTeamMentions(text, p.selfID())), maxDiscordLen)
}

// A task fragment has one owner. Only the connection layer may replay it,
// using the same enforced nonce if the first receipt was lost.
func taskMessageOptions(ctx context.Context, ch, key string) []discordgo.RequestOption {
	if key != "" {
		digest := sha256.Sum256([]byte(ch + "\x00" + key))
		ctx = context.WithValue(ctx, messageNonceKey{}, hex.EncodeToString(digest[:12]))
	}
	return []discordgo.RequestOption{discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false), discordgo.WithRestRetries(0)}
}

func checkTaskReceipt(msg *discordgo.Message, ch string) error {
	if msg == nil || msg.ChannelID == "" || msg.ChannelID != ch {
		return errors.New("discord: task receipt missing or from a different channel")
	}
	id, err := strconv.ParseUint(msg.ID, 10, 64)
	if err != nil || id == 0 {
		return errors.New("discord: invalid task message ID")
	}
	return nil
}

func (p *Platform) SendTaskTextPart(ctx context.Context, target, key, text string) (string, error) {
	if ctx.Err() != nil {
		return "", core.ErrTaskTextNotAccepted
	}
	if p.session == nil {
		return "", core.ErrTaskTextNotAccepted
	}
	rctx, err := p.ReconstructReplyCtx(target)
	if err != nil {
		return "", core.ErrTaskTextRejected
	}
	rc, ok := rctx.(replyContext)
	if !ok {
		return "", core.ErrTaskTextRejected
	}
	// No interaction fallback, routing rewrite or SDK rate-limit retry: this
	// part belongs to its persisted target and has exactly one sending owner.
	ch := rc.targetChannelID()
	receipted := strings.HasPrefix(key, "whole:") || strings.HasPrefix(key, "stage:")
	if !receipted {
		key = ""
	}
	msg, err := p.session.ChannelMessageSendComplex(ch, &discordgo.MessageSend{
		Content:         text,
		AllowedMentions: p.outboundAllowedMentions(ctx, ch, true),
	}, taskMessageOptions(ctx, ch, key)...)
	if err != nil {
		var rate *discordgo.RateLimitError
		if errors.As(err, &rate) {
			return "", core.ErrTaskTextNotAccepted
		}
		var rest *discordgo.RESTError
		if errors.As(err, &rest) && rest.Response != nil {
			switch rest.Response.StatusCode {
			case http.StatusTooManyRequests:
				return "", core.ErrTaskTextNotAccepted
			case http.StatusBadRequest, http.StatusUnauthorized:
				if rest.Message != nil {
					return "", core.ErrTaskTextRejected
				}
			}
		}
		if discordUnrecoverable(err) {
			return "", core.ErrTaskTextRejected
		}
		return "", err
	}
	if receipted {
		if err := checkTaskReceipt(msg, ch); err != nil {
			return "", err
		}
	}
	if msg == nil {
		return "", nil
	}
	return msg.ID, nil
}
