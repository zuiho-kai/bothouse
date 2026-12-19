package discord

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func (p *Platform) SetMilestoneConfirm(confirm core.MilestoneConfirm) {
	p.mu.Lock()
	p.milestoneConfirm = confirm
	p.mu.Unlock()
}

func (p *Platform) handleMilestoneConfirmation(session *discordgo.Session, interaction *discordgo.InteractionCreate, user, action string) {
	p.mu.RLock()
	confirm := p.milestoneConfirm
	p.mu.RUnlock()
	var id int
	var version int64
	response := &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}
	_, err := fmt.Sscanf(action, "cc-goal:%d:%d", &id, &version)
	if err != nil || action != fmt.Sprintf("cc-goal:%d:%d", id, version) || confirm == nil || interaction.Message == nil || !confirm(interaction.ChannelID, interaction.Message.ID, user, id, version) {
		response.Type = discordgo.InteractionResponseChannelMessageWithSource
		response.Data = &discordgo.InteractionResponseData{Content: "⚠️ 未确认 · Not confirmed", Flags: discordgo.MessageFlagsEphemeral}
	}
	if err := session.InteractionRespond(interaction.Interaction, response); err != nil {
		slog.Warn("milestone interaction response", "error", err)
	}
}

func (p *Platform) UpsertMilestoneCard(ctx context.Context, channel, message, marker, title, body, label, action string) (string, error) {
	session := p.boardSession()
	if session == nil || p.selfID() == "" {
		return "", errors.New("discord: not connected")
	}
	embeds := []*discordgo.MessageEmbed{{Title: title, Description: body, Color: 0x428878, Footer: &discordgo.MessageEmbedFooter{Text: marker}}}
	components := []discordgo.MessageComponent{}
	if action != "" {
		components = append(components, discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Style: discordgo.PrimaryButton, CustomID: action, Label: label}}})
	}
	if message == "" {
		pinned, err := session.ChannelMessagesPinned(channel, discordgo.WithContext(ctx))
		if err != nil {
			return "", err
		}
		message = p.findMarkedBoard(pinned, marker)
		if message == "" {
			recent, err := session.ChannelMessages(channel, 50, "", "", "", discordgo.WithContext(ctx))
			if err != nil {
				return "", err
			}
			message = p.findMarkedBoard(recent, marker)
		}
	}
	if message != "" {
		edit := discordgo.NewMessageEdit(channel, message)
		edit.SetEmbeds(embeds)
		edit.Components, edit.AllowedMentions = &components, noMentions()
		_, err := session.ChannelMessageEditComplex(edit, discordgo.WithContext(ctx))
		if err == nil {
			return message, nil
		}
		if !isDiscordUnknownMessage(err) {
			return "", err
		}
	}
	digest := sha256.Sum256([]byte(channel + "\x00" + marker))
	ctx = context.WithValue(ctx, messageNonceKey{}, hex.EncodeToString(digest[:12]))
	posted, err := session.ChannelMessageSendComplex(channel, &discordgo.MessageSend{Embeds: embeds, Components: components, AllowedMentions: noMentions()}, discordgo.WithContext(ctx))
	if err != nil {
		return "", err
	}
	if posted == nil || posted.ChannelID != channel || posted.ID == "" {
		return "", errors.New("discord: invalid milestone receipt")
	}
	return posted.ID, nil
}
