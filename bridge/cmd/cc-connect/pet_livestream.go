package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/chenhg5/cc-connect/internal/livestage"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func init() {
	topLevelCommandHandlers["livestream-preview"] = runLivestreamPreview
}

func runLivestreamPreview(args []string) {
	flags := flag.NewFlagSet("bothouse livestream-preview", flag.ContinueOnError)
	var options livestream.PreviewOptions
	flags.Func("youtube-chat-id", "read a public YouTube live chat ID instead of stdin", func(id string) error {
		if id == "" {
			return errors.New("expected a live chat ID")
		}
		options.YouTubeChatID = id
		return nil
	})
	flags.StringVar(&options.AllowFrom, "allow-from", "", "comma-separated viewer IDs or all")
	flags.StringVar(&options.Pet, "pet", "main", "preview pet ID")
	flags.StringVar(&options.Pets, "pets", "", "comma-separated public stage pet IDs")
	flags.StringVar(&options.Model.Topic, "topic", "", "current public topic to return to after an answer")
	flags.StringVar(&options.Model.Name, "model", "", "local chat model name")
	flags.IntVar(&options.Model.Port, "model-port", 0, "loopback chat model port")
	port := flags.Int("pet-port", 0, "local preview port (default: print say cues only)")
	if len(args) == 0 || isHelpArg(args[0]) {
		flags.Usage()
		return
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if flags.NArg() != 0 || *port < 0 || *port > 65535 {
		flags.Usage()
		os.Exit(2)
	}
	ctx := context.Background()
	if options.YouTubeChatID != "" || *port > 0 {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	output := json.NewEncoder(os.Stdout)
	send := func(_ context.Context, cue livestream.SayCue) error { return output.Encode(cue) }
	if *port > 0 {
		if options.Pets != "" {
			options.Pet = strings.TrimSpace(strings.SplitN(options.Pets, ",", 2)[0])
		}
		stage, stop, err := livestage.Follow(ctx, *port, options.Pet, options.Model.Topic)
		if err != nil {
			if ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		defer stop()
		ctx = stage
		send = newLivePetClient(*port).sayLive
		fmt.Fprintln(os.Stderr, "livestream-preview: following stage transitions")
	}
	if err := livestream.Preview(ctx, os.Stdin, options, send); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func configuredLivestreamBroadcast(opts map[string]any) livestream.Broadcast {
	var port int64
	switch value := opts["public_pet_port"].(type) {
	case int64:
		port = value
	case int:
		port = int64(value)
	}
	if port < 1 || port > 65535 {
		return nil
	}
	pet, _ := opts["public_pet"].(string)
	if pet == "" {
		pet = "main"
	}
	client := newLivePetClient(int(port))
	return func(ctx context.Context, reply livestream.PublicReply) error {
		target := reply.Pet
		if target == "" {
			target = pet
		}
		return client.sayLive(ctx, livestream.SayCue{Type: "say", Pet: target, Text: reply.Text})
	}
}

var livePetTransport = &http.Transport{IdleConnTimeout: 10 * time.Second}

func newLivePetClient(port int) *dshPetClient {
	client := newDshPetClient(port)
	client.http.Transport = livePetTransport
	client.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.http.Timeout = 20 * time.Second
	return client
}

func (client *dshPetClient) sayLive(ctx context.Context, cue livestream.SayCue) error {
	if cue.Type != "say" {
		return errors.New("livestream preview accepts only say cues")
	}
	data, err := json.Marshal(cue)
	if err != nil {
		return fmt.Errorf("encode live cue: %w", err)
	}
	endpoint := client.liveBase
	if endpoint == "" {
		endpoint = fmt.Sprintf("http://127.0.0.1:%d", client.port)
	}
	endpoint += "/live/cue"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create live cue: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	var receipt struct {
		OK        bool   `json:"ok"`
		Type      string `json:"type"`
		Pet       string `json:"pet"`
		Receivers int    `json:"receivers"`
	}
	if err := client.sendJSON(request, &receipt); err != nil {
		return errors.New("live cue failed: check the pet server, token and voice service")
	}
	if !receipt.OK || receipt.Type != "say" || receipt.Pet != cue.Pet || receipt.Receivers < 1 {
		return errors.New("pet server did not accept the reply for the selected pet")
	}
	return nil
}
