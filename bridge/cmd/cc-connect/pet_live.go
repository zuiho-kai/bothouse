package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

// Managed stages discover the current port from the room's private runtime record.
// An explicit port or URL selects an independently managed server.
type liveTarget struct {
	dir             string
	solo            bool
	pet             string
	port            int
	endpoint, token string
}

func roomTarget(dataDir, name, pet string, solo bool) liveTarget {
	id := sha256.Sum256([]byte(name))
	return liveTarget{dir: filepath.Join(dataDir, "livestream-stages", fmt.Sprintf("%x", id[:16])), solo: solo, pet: pet}
}

type liveRegistration struct {
	Name                       string
	PID, Port                  int
	Token, Instance, PlayerURL string
}

func (t liveTarget) discover(ctx context.Context) (core.LiveStage, *dshPetClient) {
	if t.port != 0 || t.endpoint != "" {
		return t.external(ctx)
	}
	offline := core.LiveStage{State: "offline"}
	data, err := os.ReadFile(filepath.Join(t.dir, "live-runtime.json"))
	if errors.Is(err, os.ErrNotExist) && t.solo {
		// An independently launched rehearsal can be inferred only for a sole room.
		data, err = os.ReadFile(filepath.Join(dshPetHome(), "dsh-pet", "live-runtime.json"))
	}
	if errors.Is(err, os.ErrNotExist) {
		return core.LiveStage{State: "stopped"}, nil
	}
	var rt liveRegistration
	if err != nil || json.Unmarshal(data, &rt) != nil || rt.Name != "dsh-pet-live" || rt.Instance == "" || rt.PID < 1 || rt.Port < 1 || rt.Port > 65535 || rt.Token == "" {
		return offline, nil
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", rt.Port)
	u, err := url.Parse(rt.PlayerURL)
	if err != nil || u.Scheme+"://"+u.Host != base || u.Path != "/live" || u.User != nil {
		return offline, nil
	}
	client := newLivePetClient(rt.Port)
	beat, err := heartbeat(ctx, client, base)
	if err != nil || beat.Name != rt.Name || beat.Port != rt.Port || beat.PID != rt.PID || beat.Instance != rt.Instance || beat.Live == nil || !*beat.Live {
		return offline, nil
	}
	client.liveToken = rt.Token
	stage := core.LiveStage{State: "waiting", Port: rt.Port}
	// Rebuild the player link using only the public actor selection.
	query := url.Values{}
	q := u.Query()
	pets := strings.Split(q.Get("pets"), ",")
	if q.Get("pets") != "" {
		query.Set("pets", q.Get("pets"))
	} else {
		query.Set("pet", q.Get("pet"))
		pets = []string{q.Get("pet")}
	}
	stage.PlayerURL = base + "/live?" + query.Encode()
	if beat.Playing != nil && *beat.Playing {
		stage.State = "ready"
	}
	if t.pet != "" && !slices.Contains(pets, t.pet) {
		stage.State = "mismatch"
	}
	return stage, client
}

// Resolve the room's selected destination on each delivery. Edits apply even
// while chat is connected, and a failed external stage never falls back to a different pet.
func roomBroadcast(path, dataDir, name string) livestream.Broadcast {
	return func(ctx context.Context, reply livestream.PublicReply) error {
		var cfg struct {
			LivestreamRooms []config.LivestreamRoom `toml:"livestream_rooms"`
		}
		if _, err := toml.DecodeFile(path, &cfg); err != nil {
			return fmt.Errorf("read livestream pet target: %w", err)
		}
		for _, room := range cfg.LivestreamRooms {
			if room.Name != name {
				continue
			}
			target := roomTarget(dataDir, name, room.Pet, len(cfg.LivestreamRooms) == 1)
			target.port, target.endpoint = room.PetPort, room.PetURL
			if target.endpoint != "" && room.PetToken != "" {
				store, err := core.LoadSecretStore(core.SecretStorePath(dataDir))
				if err != nil {
					return fmt.Errorf("load livestream pet credential: %w", err)
				}
				token, missing := core.ResolveSecretRefs(room.PetToken, store)
				if len(missing) > 0 {
					return errors.New("missing livestream pet credential")
				}
				target.token = token
			}
			return target.send(ctx, reply)
		}
		return errors.New("livestream room unavailable")
	}
}

type petHeartbeat struct {
	Name, Instance string
	PID, Port      int
	Live, Playing  *bool
}

func heartbeat(ctx context.Context, client *dshPetClient, base string) (petHeartbeat, error) {
	var beat petHeartbeat
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return beat, err
	}
	res, err := client.http.Do(req)
	if err != nil {
		return beat, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return beat, errors.New("pet unavailable")
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&beat)
	return beat, err
}

// A manually selected server stays under its owner's control. Only local port
// mode may use a matching local registration. A URL gets only its own token.
func (t liveTarget) external(ctx context.Context) (core.LiveStage, *dshPetClient) {
	offline := core.LiveStage{State: "offline"}
	base := fmt.Sprintf("http://127.0.0.1:%d", t.port)
	if t.endpoint != "" {
		var ok bool
		base, ok = core.PetServerURL(t.endpoint)
		if !ok || t.port != 0 {
			return offline, nil
		}
	}
	client := newLivePetClient(t.port)
	client.liveBase = base
	client.liveToken = t.token
	beat, err := heartbeat(ctx, client, base)
	if err != nil || (beat.Name != "dsh-pet-live" && beat.Name != "dsh-pet-standalone") {
		return offline, nil
	}
	if t.port != 0 {
		if beat.Port != t.port {
			return offline, nil
		}
		home := filepath.Join(dshPetHome(), "dsh-pet")
		files := []string{filepath.Join(t.dir, "live-runtime.json"), filepath.Join(home, "live-runtime.json")}
		if beat.Name == "dsh-pet-standalone" {
			files = []string{filepath.Join(home, "standalone-runtime.json")}
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			var rt liveRegistration
			if err == nil && json.Unmarshal(data, &rt) == nil && rt.Name == beat.Name && rt.Port == t.port && rt.PID > 0 && rt.PID == beat.PID && rt.Instance == beat.Instance {
				client.liveToken = rt.Token
				break
			}
		}
	}
	stage := core.LiveStage{State: "connected", Port: t.port, PlayerURL: base + "/live?pet=" + url.QueryEscape(t.pet)}
	if beat.Live != nil && !*beat.Live {
		stage.State = "inactive"
	} else if beat.Playing != nil {
		stage.State = "waiting"
		if *beat.Playing {
			stage.State = "ready"
		}
	}
	return stage, client
}

func (t liveTarget) send(ctx context.Context, reply livestream.PublicReply) error {
	stage, client := t.discover(ctx)
	if client == nil || stage.State == "mismatch" || stage.State == "inactive" {
		return errors.New("livestream pet is unavailable for this room")
	}
	pet := reply.Pet
	if pet == "" {
		pet = t.pet
	}
	if pet == "" {
		pet = "main"
	}
	return client.sayLive(ctx, livestream.SayCue{Type: "say", Pet: pet, Text: reply.Text})
}

func liveCommand(dataDir string, target liveTarget, pets []string) (*exec.Cmd, error) {
	argv, err := findPet(petPathsFor(dataDir))
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], append(argv[1:], "start", "--live")...)
	cmd.Env = append(os.Environ(), "BOTHOUSE_LIVE_DIR="+target.dir, "BOTHOUSE_LIVE_PETS="+strings.Join(pets, ","))
	return cmd, nil
}

func livePets(room config.LivestreamRoom) []string {
	var pets []string
	for _, p := range room.Platforms {
		raw, _ := p.Options["public_pets"].(string)
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(pets, id) {
				pets = append(pets, id)
			}
		}
	}
	if room.Pet != "" && !slices.Contains(pets, room.Pet) {
		pets = append(pets, room.Pet)
	}
	return pets
}

func runLivePet(path, name string) error {
	cfg, err := config.LoadForSetup(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = &config.Config{DataDir: defaultDataDir()}
	} else if err != nil {
		return err
	}
	target := liveTarget{dir: filepath.Join(dshPetHome(), "dsh-pet")}
	var pets []string
	if name != "" {
		i := slices.IndexFunc(cfg.LivestreamRooms, func(r config.LivestreamRoom) bool { return r.Name == name })
		if i < 0 {
			return fmt.Errorf("unknown livestream room %q", name)
		}
		room := cfg.LivestreamRooms[i]
		if room.PetPort != 0 || room.PetURL != "" {
			return errors.New("this room uses an external pet")
		}
		target = roomTarget(cfg.DataDir, name, room.Pet, len(cfg.LivestreamRooms) == 1)
		pets = livePets(room)
	}
	if stage, client := target.discover(context.Background()); client != nil {
		return fmt.Errorf("livestream pet already running on port %d", stage.Port)
	}
	cmd, err := liveCommand(cfg.DataDir, target, pets)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Only explicit launches create processes. Status and delivery also work
// after the manager restarts or when a stage was started from the CLI.
type liveLauncher struct {
	path, dataDir string
	mu            sync.Mutex
	state         map[string]string
}

func (l *liveLauncher) status(ctx context.Context, room core.RoomView, solo bool) core.LiveStage {
	target := roomTarget(l.dataDir, room.Name, room.Pet, solo)
	target.port, target.endpoint = room.PetPort, room.PetURL
	stage, client := target.discover(ctx)
	if client != nil || room.PetPort != 0 || room.PetURL != "" {
		return stage
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.state[room.Name]; s == "failed" || (s == "starting" && stage.State == "stopped") {
		stage.State = s
	}
	return stage
}

func (l *liveLauncher) control(ctx context.Context, name, action string) error {
	var cfg config.Config
	if _, err := toml.DecodeFile(l.path, &cfg); err != nil {
		return err
	}
	i := slices.IndexFunc(cfg.LivestreamRooms, func(r config.LivestreamRoom) bool { return r.Name == name })
	if i < 0 {
		return errors.New("unknown room")
	}
	room := cfg.LivestreamRooms[i]
	if room.PetPort != 0 || room.PetURL != "" {
		return errors.New("this room uses an external pet")
	}
	target := roomTarget(l.dataDir, name, room.Pet, len(cfg.LivestreamRooms) == 1)
	l.mu.Lock()
	defer l.mu.Unlock()
	_, client := target.discover(ctx)
	if action == "stop-stage" {
		if client == nil {
			return errors.New("stage unavailable")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/shutdown", client.port), nil)
		if err != nil {
			return err
		}
		var receipt struct{ OK bool }
		if err := client.sendJSON(req, &receipt); err != nil {
			return err
		}
		if !receipt.OK {
			return errors.New("pet did not accept shutdown")
		}
		return nil
	}
	if client != nil || l.state[name] == "starting" {
		return nil
	}
	l.state[name] = "starting"
	go func() {
		cmd, err := liveCommand(l.dataDir, target, livePets(room))
		if err == nil {
			cmd.Stderr = os.Stderr
			detachPetProcess(cmd)
			err = cmd.Run()
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.state, name)
		if err != nil {
			l.state[name] = "failed"
			slog.Warn("could not start livestream pet", "room", name, "error", err)
		}
	}()
	return nil
}
