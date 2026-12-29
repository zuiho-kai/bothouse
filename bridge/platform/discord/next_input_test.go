package discord

import (
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func TestNextInputOrigin(t *testing.T) {
	p, _ := newAuxTestPlatform(t, map[string]string{"100": "101"})
	p.setIdentity("401", "401")
	p.ReloadOptions(map[string]any{"allow_from": "1", "allow_guilds": "200"})
	m := &discordgo.MessageCreate{Message: &discordgo.Message{
		ID: "500", GuildID: "200", ChannelID: "100", Author: &discordgo.User{ID: "1"},
		Content: "把这个样本转成 JSON", Attachments: []*discordgo.MessageAttachment{{Filename: "sample.csv"}},
	}}
	raw := "<@401> " + m.Content
	files := []core.FileAttachment{{FileName: "sample.csv", Data: []byte("row")}}
	if p.nextCommandOrigin(m, raw, "", nil, nil) != nil || p.nextCommandOrigin(m, m.Content, "", files, nil) != nil {
		t.Fatal("accepted a missing upload or unaddressed group request")
	}
	src := p.nextCommandOrigin(m, raw, "", files, nil)
	if src == nil {
		t.Fatal("addressed development request with a file cannot reach intake")
	}
	src.text = m.Content
	msg := &core.Message{Platform: p.Name(), SessionKey: p.makeSessionKey("100", "1"), UserID: "1", MessageID: "500", ChannelID: "100", Mentioned: true,
		Content: m.Content, Files: files,
		ReplyCtx: replyContext{channelID: "100", msgChannelID: "100", messageID: "500", next: src}}
	if !p.NextReplyAllowed(msg) {
		t.Fatal("original file was not authorized")
	}
	files[0].Data = []byte("substituted")
	if p.NextReplyAllowed(msg) {
		t.Fatal("accepted substituted upload")
	}
	m.Content = "/确认 #00000000"
	if p.nextCommandOrigin(m, "<@401> "+m.Content, "", files, nil) != nil {
		t.Fatal("attachment authorized command instead of proposal")
	}
}
