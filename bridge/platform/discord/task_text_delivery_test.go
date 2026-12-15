package discord

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func TestWholeTaskTextNonce(t *testing.T) {
	session, _ := discordgo.New("Bot fixture")
	var nonces []string
	session.Client = &http.Client{Transport: &stallRetryTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var body struct {
			Nonce   string `json:"nonce"`
			Enforce bool   `json:"enforce_nonce"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || !body.Enforce || body.Nonce == "" || len(body.Nonce) > 25 {
			t.Fatalf("invalid nonce: %+v, err=%v", body, err)
		}
		nonces = append(nonces, body.Nonce)
		channel := strings.Split(req.URL.Path, "/channels/")[1]
		channel = strings.TrimSuffix(channel, "/messages")
		receipt := `{"id":"123","channel_id":"` + channel + `"}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(receipt))}, nil
	})}}
	platform := &Platform{session: session}
	key := "whole:" + strings.Repeat("long-key", 20)
	for _, send := range []struct{ channel, key string }{
		{"100", key}, {"100", key}, {"100", key + "/1"}, {"200", key},
		{"100", "ordinary"}, {"100", "ordinary"},
	} {
		id, err := platform.SendTaskTextPart(context.Background(), "discord:"+send.channel, send.key, "body")
		if err != nil || id != "123" {
			t.Fatal(id, err)
		}
	}
	if len(nonces) != 6 || nonces[0] != nonces[1] || nonces[0] == nonces[2] || nonces[0] == nonces[3] || nonces[4] == nonces[5] {
		t.Fatalf("unexpected nonce reuse: %q", nonces)
	}
}

func TestWholeTaskTextInvalidReceipt(t *testing.T) {
	for _, receipt := range []string{
		`{"id":"123","channel_id":"200"}`, `{"id":"123"}`, `{"channel_id":"100"}`,
		`{"id":"bad","channel_id":"100"}`, `{"id":"0","channel_id":"100"}`,
	} {
		session, _ := discordgo.New("Bot fixture")
		session.Client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(receipt))}, nil
		})}
		platform := &Platform{session: session}
		id, err := platform.SendTaskTextPart(context.Background(), "discord:100", "whole:report", "body")
		if id != "" || err == nil || errors.Is(err, core.ErrTaskTextNotAccepted) || errors.Is(err, core.ErrTaskTextRejected) {
			t.Fatalf("receipt %s should leave delivery unknown: id=%q err=%v", receipt, id, err)
		}
	}
}

func TestTaskTextReceiptAndLostAck(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "receipt", true: "lost"}[lost], func(t *testing.T) {
			r := &progressREST{messages: map[string][]*discordgo.Message{}, anyMentions: true, loseACK: lost}
			s, _ := discordgo.New("Bot fixture")
			s.Client = &http.Client{Transport: r}
			p := &Platform{session: s}
			parts := p.PrepareTaskText(strings.Repeat("x", maxDiscordLen+1))
			if len(parts) != 2 {
				t.Fatal("missing fragment plan")
			}
			id, err := p.SendTaskTextPart(context.Background(), "discord:room", "key", parts[0])
			if lost {
				if err == nil || id != "" || errors.Is(err, core.ErrTaskTextNotAccepted) {
					t.Fatal("lost ACK classified safe", id, err)
				}
			} else if err != nil || id == "" {
				t.Fatal(id, err)
			}
			if r.sends != 1 {
				t.Fatal("hidden retry", r.sends)
			}
		})
	}
}
