package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// Never pass a whole room, platform options or credentials on the command line.
type petPublicModel struct {
	Name    string            `json:"model"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

func newPetPublicModel(name, endpoint string, port int, headers map[string]string) petPublicModel {
	if endpoint == "" && port > 0 && port <= 65535 {
		endpoint = fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", port)
	}
	return petPublicModel{Name: name, URL: endpoint, Headers: headers}
}

func selectPetRoom(rooms []config.LivestreamRoom, name string) (petPublicModel, error) {
	if name == "" && len(rooms) > 1 {
		return petPublicModel{}, errors.New("multiple livestream rooms, specify --room <name>")
	}
	for _, room := range rooms {
		if name == "" || room.Name == name {
			if room.Model == "" {
				return petPublicModel{}, nil
			}
			custom := room.ModelURL != "" || len(room.ModelHeaders) != 0
			if !core.ValidPublicModelName(room.Model) || (custom && !core.ValidModelEndpoint(room.ModelURL, room.ModelHeaders)) {
				return petPublicModel{}, errors.New("invalid public model settings, check Bothouse Livestreams")
			}
			return newPetPublicModel(room.Model, room.ModelURL, room.ModelPort, room.ModelHeaders), nil
		}
	}
	if name != "" {
		return petPublicModel{}, fmt.Errorf("unknown livestream room %q", name)
	}
	return petPublicModel{}, nil
}

func (m petPublicModel) pipeTo(cmd *exec.Cmd) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode public model: %w", err)
	}
	cmd.Stdin = bytes.NewReader(data)
	return nil
}

func startLivePet(path, name string) error {
	cfg, err := config.LoadForSetup(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = &config.Config{DataDir: defaultDataDir()}
	} else if err != nil {
		return err
	}
	model, err := selectPetRoom(cfg.LivestreamRooms, name)
	if err != nil {
		return err
	}
	argv, err := findPet(petPathsFor(cfg.DataDir))
	if err != nil {
		return err
	}
	cmd := exec.Command(argv[0], append(argv[1:], "start", "--live", "--public-model-stdin")...)
	if err := model.pipeTo(cmd); err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Test the editor's draft without starting a player, saving it, or reading a sample reply.
func (m petPublicModel) check(ctx context.Context, dataDir string) (string, error) {
	argv, err := findPet(petPathsFor(dataDir))
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], "--check-public-model")...)
	if err := m.pipeTo(cmd); err != nil {
		return "", err
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("check public model: %w", err)
	}
	switch status := strings.TrimSpace(string(out)); status {
	case "ready", "unavailable", "unconfigured":
		return status, nil
	default:
		return "", errors.New("invalid public model status")
	}
}
