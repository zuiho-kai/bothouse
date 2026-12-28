package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

var errStageUnavailable = errors.New("livestream stage or player unavailable")

// A room owns one pipe, regardless of the number of chat inputs. Neither
// discovery nor delivery reads a desktop registration or connects to its port.
type roomStages struct {
	root    string
	install sync.Mutex
	mu      sync.Mutex
	targets map[string]stageTarget
	running map[string]*stageProcess
}

type stageTarget struct {
	pet    string
	port   int
	manual livestream.Broadcast
}

type stageProcess struct {
	ctx      context.Context
	cancel   context.CancelFunc
	status   core.StageStatus // protected by roomStages.mu
	commands chan stageCommand
}

type stageCommand struct {
	Action string `json:"action"`
	Pet    string `json:"pet,omitempty"`
	Text   string `json:"text,omitempty"`
	result chan bool
}

func newRoomStages(cfg *config.Config) *roomStages {
	s := &roomStages{
		root:    filepath.Join(cfg.DataDir, "livestream-stages"),
		targets: make(map[string]stageTarget),
		running: make(map[string]*stageProcess),
	}
	for _, room := range cfg.LivestreamRooms {
		s.configure(room.Name, room.Pet, room.PetPort)
	}
	return s
}

func (s *roomStages) configure(name, pet string, port int) {
	if pet == "" {
		pet = "main"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.targets[name]
	if previous.port == port && previous.pet == pet {
		return
	}
	if p := s.running[name]; p != nil {
		p.cancel()
		delete(s.running, name)
	}
	s.targets[name] = stageTarget{pet, port, configuredLivestreamBroadcast(map[string]any{"public_pet_port": port, "public_pet": pet})}
}

func (s *roomStages) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.running {
		p.cancel()
	}
}

func (s *roomStages) status(name string) core.StageStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.running[name]; p != nil {
		return p.status
	}
	return core.StageStatus{State: "stopped"}
}

func (s *roomStages) broadcast(name string) livestream.Broadcast {
	return func(ctx context.Context, reply livestream.PublicReply) error {
		s.mu.Lock()
		target, p := s.targets[name], s.running[name]
		if p != nil && (!p.status.Playing || p.status.State != "ready") {
			p = nil
		}
		s.mu.Unlock()
		if target.manual != nil {
			return target.manual(ctx, reply)
		}
		pet := reply.Pet
		if pet == "" {
			pet = target.pet
		}
		return p.send(ctx, stageCommand{Action: "say", Pet: pet, Text: reply.Text})
	}
}

func (p *stageProcess) send(ctx context.Context, c stageCommand) error {
	if p == nil {
		return errStageUnavailable
	}
	c.result = make(chan bool, 1)
	select {
	case p.commands <- c:
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ctx.Done():
		return errStageUnavailable
	}
	select {
	case ok := <-c.result:
		if ok {
			return nil
		}
	case <-ctx.Done():
		return ctx.Err()
	case <-p.ctx.Done():
	}
	return errStageUnavailable
}

func stageActors(room config.LivestreamRoom) []string {
	primary := room.Pet
	if primary == "" {
		primary = "main"
	}
	var pets []string
	for _, input := range room.Platforms {
		if input.Disabled || !config.IsLivestream(input.Type) {
			continue
		}
		ids, _ := input.Options["public_pets"].(string)
		if ids == "" {
			ids = primary
		}
		for _, id := range strings.Split(ids, ",") {
			id = strings.TrimSpace(id)
			if !slices.Contains(pets, id) {
				pets = append(pets, id)
			}
		}
	}
	if len(pets) == 0 {
		return []string{primary}
	}
	return pets
}

func (s *roomStages) control(ctx context.Context, room config.LivestreamRoom, action string) error {
	s.mu.Lock()
	p := s.running[room.Name]
	if action == "play" || action == "pause" {
		if p != nil && p.status.PlayerURL == "" {
			p = nil
		}
		s.mu.Unlock()
		return p.send(ctx, stageCommand{Action: action})
	}
	defer s.mu.Unlock()
	if p != nil {
		if action != "stop" && (p.status.State == "launching" || (action == "launch" && p.status.State != "offline")) {
			return nil
		}
		p.cancel()
		delete(s.running, room.Name)
	}
	if action == "stop" {
		return nil
	}
	if s.targets[room.Name].port != 0 {
		return errStageUnavailable
	}
	child, cancel := context.WithCancel(context.Background())
	p = &stageProcess{ctx: child, cancel: cancel, status: core.StageStatus{State: "launching"}, commands: make(chan stageCommand)}
	s.running[room.Name] = p
	go s.run(p, room.Name, stageActors(room))
	return nil
}

// Optional link-time path for a local stage build, independent of developmentPetDir.
var developmentLivestreamPetDir string

// Keep executable code separate from both the desktop installation and
// mutable room data. Only an explicit launch may trigger a release install.
func (s *roomStages) entry(ctx context.Context) (string, error) {
	dir := os.Getenv("BOTHOUSE_LIVESTREAM_PET_DIR")
	if dir == "" {
		dir = developmentLivestreamPetDir
	}
	if dir != "" {
		return filepath.Abs(filepath.Join(dir, "lib", "stage.js"))
	}
	tag := version
	if !petReleaseTag.MatchString(tag) {
		tag = "latest"
	}
	app := filepath.Join(s.root, "app", tag)
	entry, err := filepath.Abs(filepath.Join(app, "node_modules", "bothouse-pet", "lib", "stage.js"))
	if err != nil {
		return "", err
	}
	s.install.Lock()
	defer s.install.Unlock()
	if _, err := os.Stat(entry); err == nil {
		return entry, nil
	}
	if err := os.MkdirAll(app, 0700); err != nil {
		return "", err
	}
	install, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(install, "npm", "install", "--prefix", app, "--no-audit", "--no-fund", "--ignore-scripts", releasePetPackageURL())
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("install livestream package: %w", err)
	}
	return entry, nil
}

// Only system paths and locale are inherited. The stage cannot pick up
// desktop credentials, a private DSH profile or a provider API key.
func stageEnv(home string) []string {
	// The child works in its private home. Relative WAV names avoid Windows
	// speech engines silently dropping output on long absolute paths.
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "DSH_HOME=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home, "TEMP=.", "TMP=.", "TMPDIR=."}
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "PATHEXT", "LANG", "LC_ALL", "LD_LIBRARY_PATH"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

type stageReport struct {
	Protocol, Room, Instance       string
	Port                           int
	Connected, Playing, VoiceError bool
	OK                             *bool
}

func (s *roomStages) run(p *stageProcess, name string, pets []string) {
	problem := "package"
	defer func() {
		p.cancel()
		s.mu.Lock()
		p.status = core.StageStatus{State: "offline", Problem: problem}
		s.mu.Unlock()
	}()
	digest := sha256.Sum256([]byte(name))
	id := fmt.Sprintf("%x", digest[:16])
	home, err := filepath.Abs(filepath.Join(s.root, id, "home"))
	if err != nil || os.MkdirAll(home, 0700) != nil {
		return
	}
	entry, err := s.entry(p.ctx)
	if err != nil {
		return
	}
	if _, err := os.Stat(entry); err != nil {
		return
	}
	instance := rand.Text()
	cmd := exec.CommandContext(p.ctx, "node", append([]string{entry, id, instance}, pets...)...)
	cmd.Dir = home
	cmd.Env = stageEnv(home)
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return
	}
	defer func() { p.cancel(); _ = cmd.Wait() }()
	reports := make(chan stageReport)
	go func() {
		defer close(reports)
		decoder := json.NewDecoder(out)
		for {
			var event stageReport
			if decoder.Decode(&event) != nil {
				return
			}
			select {
			case reports <- event:
			case <-p.ctx.Done():
				return
			}
		}
	}()
	encoder := json.NewEncoder(in)
	// One outstanding command per pipe. A timeout retires this instance:
	// a late receipt can never acknowledge another viewer's message.
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var pending chan bool
	var commands <-chan stageCommand
	var port int
	var playerURL string
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-timer.C:
			return
		case c := <-commands:
			if encoder.Encode(c) != nil {
				return
			}
			timer.Reset(5 * time.Second)
			pending = c.result
			commands = nil
		case event, ok := <-reports:
			if !ok || event.Protocol != "bothouse-stage-1" || event.Room != id || event.Instance != instance {
				return
			}
			if port == 0 && event.Port == 0 {
				problem = "assets"
				return
			}
			if event.Port < 1 || event.Port > 65535 || (port != 0 && port != event.Port) {
				return
			}
			if port == 0 {
				port = event.Port
				playerURL = fmt.Sprintf("http://127.0.0.1:%d/%s/live?pets=%s", port, instance, url.QueryEscape(strings.Join(pets, ",")))
				problem = "exited"
				timer.Stop()
				commands = p.commands
			}
			status := core.StageStatus{State: "waiting", Playing: event.Playing, PlayerURL: playerURL}
			if event.VoiceError {
				status.Problem = "voice"
			}
			if event.Connected {
				status.State = "ready"
			}
			s.mu.Lock()
			p.status = status
			s.mu.Unlock()
			if event.OK != nil {
				if pending == nil {
					return
				}
				timer.Stop()
				pending <- *event.OK
				pending = nil
				commands = p.commands
			}
		}
	}
}
