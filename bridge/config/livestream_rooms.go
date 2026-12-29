package config

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

// LivestreamRoom owns the shared public settings. Viewer IDs and authorization
// remain specific to each input. Never serialize Platforms into a web response.
type LivestreamRoom struct {
	Name         string            `toml:"name"`
	Model        string            `toml:"public_model"`
	ModelPort    int               `toml:"public_model_port,omitempty"`
	ModelURL     string            `toml:"public_model_url,omitempty"`
	ModelHeaders map[string]string `toml:"public_model_headers,omitempty"`
	Pet          string            `toml:"public_pet"`
	PetPort      int               `toml:"public_pet_port"`
	PetURL       string            `toml:"public_pet_url,omitempty"`
	PetToken     string            `toml:"public_pet_token,omitempty"`
	Topic        string            `toml:"public_topic"`
	Platforms    []PlatformConfig  `toml:"platforms"`
}

func IsLivestream(t string) bool { return t == "twitch" || t == "youtube" }

func (c *Config) validateRooms() error {
	seen := map[string]bool{}
	for _, room := range c.LivestreamRooms {
		if !core.ValidRoomName(room.Name) || seen[room.Name] {
			return fmt.Errorf("invalid or duplicate livestream room %q", room.Name)
		}
		seen[room.Name] = true
		if !core.ValidPetTarget(room.PetPort, room.PetURL) || (room.PetToken != "" && room.PetURL == "") {
			return fmt.Errorf("invalid livestream pet target for room %q", room.Name)
		}
		if (room.ModelURL != "" || len(room.ModelHeaders) > 0) && !core.ValidModelEndpoint(room.ModelURL, room.ModelHeaders) {
			return fmt.Errorf("invalid model endpoint or headers for room %q", room.Name)
		}
		inputs := map[string]bool{}
		for _, p := range room.Platforms {
			if !IsLivestream(p.Type) || inputs[p.Type] {
				return fmt.Errorf("unsupported or duplicate input in room %q", room.Name)
			}
			inputs[p.Type] = true
		}
	}
	return nil
}

// Room mutations operate on the unexpanded document, under the same lock and
// with the same backup convention as the setup wizard.
func editRooms(fn func(doc map[string]any, rooms []map[string]any) error) (string, error) {
	configMu.Lock()
	defer configMu.Unlock()
	raw, err := os.ReadFile(ConfigPath)
	if err != nil {
		return "", err
	}
	var doc map[string]any
	if err = toml.Unmarshal(raw, &doc); err != nil {
		return "", err
	}
	rooms, err := tableList(doc, "livestream_rooms")
	if err != nil {
		return "", err
	}
	if err = fn(doc, rooms); err != nil {
		return "", err
	}
	var buf strings.Builder
	if err = toml.NewEncoder(&buf).Encode(doc); err != nil {
		return "", err
	}
	var check Config
	if err = toml.Unmarshal([]byte(buf.String()), &check); err != nil {
		return "", err
	}
	if err = check.validateRooms(); err != nil {
		return "", err
	}
	backup := backupPath(ConfigPath, time.Now())
	if err = atomicWrite(backup, raw, 0600); err != nil {
		return "", err
	}
	return backup, writeConfigText(buf.String())
}

func roomByName(rooms []map[string]any, name string) (map[string]any, error) {
	for _, room := range rooms {
		if room["name"] == name {
			return room, nil
		}
	}
	return nil, errors.New("livestream room not found")
}

func UpdateLivestreamRoom(change core.RoomEdit, dataDir string) error {
	var undo []func() error
	_, err := editRooms(func(doc map[string]any, rooms []map[string]any) error {
		room, err := roomByName(rooms, change.Name)
		switch change.Action {
		case "create", "move":
			if room != nil {
				return errors.New("room already exists")
			}
			room = map[string]any{"name": change.Name}
			if change.Action == "move" {
				if err := moveInput(doc, room, change); err != nil {
					return err
				}
			}
			doc["livestream_rooms"] = append(rooms, room)
		case "stage":
			if err != nil {
				return err
			}
		case "public":
			if err != nil {
				return err
			}
			room["public_model"] = change.Model
			// Omitted headers keep the saved set only for the exact same URL.
			// An explicit empty set clears it. Backups retain their original references.
			if change.ModelHeaders != nil || room["public_model_url"] != change.ModelURL {
				delete(room, "public_model_headers")
			}
			if change.ModelURL == "" {
				delete(room, "public_model_url")
				room["public_model_port"] = change.ModelPort
			} else {
				room["public_model_url"] = change.ModelURL
				delete(room, "public_model_port")
			}
			if len(change.ModelHeaders) > 0 {
				refs := map[string]string{}
				for key, value := range change.ModelHeaders {
					name := "livestream-" + rand.Text()
					rollback, err := core.PutSecret(core.SecretStorePath(dataDir), name, core.SecretEntry{
						Value: value, Desc: "Livestream model header for " + change.Name, SavedAt: time.Now(),
					})
					if err != nil {
						return fmt.Errorf("save model header: %w", err)
					}
					undo = append(undo, rollback)
					refs[key] = core.SecretRef(name)
				}
				room["public_model_headers"] = refs
			}
			room["public_topic"] = change.Topic
		default:
			return errors.New("unknown room change")
		}
		// Model-only saves leave the pet connection alone. Old combined saves still work.
		if (change.Action == "stage" || change.Action == "public") && change.Pet != "" {
			room["public_pet"], room["public_pet_port"] = change.Pet, change.PetPort
			if room["public_pet_url"] != change.PetURL || change.PetToken != nil {
				delete(room, "public_pet_token")
			}
			if change.PetURL == "" {
				delete(room, "public_pet_url")
			} else {
				room["public_pet_url"] = change.PetURL
				if change.PetToken != nil && *change.PetToken != "" {
					name := "live-pet-" + rand.Text()
					rollback, err := core.PutSecret(core.SecretStorePath(dataDir), name, core.SecretEntry{Value: *change.PetToken, Desc: "Livestream pet for " + change.Name, SavedAt: time.Now()})
					if err != nil {
						return fmt.Errorf("save pet token: %w", err)
					}
					undo = append(undo, rollback)
					room["public_pet_token"] = core.SecretRef(name)
				}
			}
		}
		return nil
	})
	if err != nil {
		for _, rollback := range undo {
			err = errors.Join(err, rollback())
		}
	}
	return err
}

// Move the exact input, including disabled state, secret references, queue
// settings and unknown fields. A stale or ambiguous selection changes nothing.
func moveInput(doc, room map[string]any, change core.RoomEdit) error {
	projects, err := tableList(doc, "projects")
	if err != nil {
		return err
	}
	found := false
	for _, project := range projects {
		if project["name"] != change.Project {
			continue
		}
		inputs, err := tableList(project, "platforms")
		if err != nil {
			return err
		}
		var keep []map[string]any
		for _, input := range inputs {
			t, _ := input["type"].(string)
			opts, _ := input["options"].(map[string]any)
			kind, id := LivestreamRoomID(PlatformConfig{Type: t, Options: opts})
			if kind == "" || id == "" || kind != change.Kind || id != change.ID {
				keep = append(keep, input)
				continue
			}
			if found {
				return errors.New("ambiguous input")
			}
			found = true
			for _, k := range []string{"public_model", "public_model_port", "public_model_url", "public_model_headers", "public_pet", "public_pet_port", "public_topic"} {
				if v, ok := opts[k]; ok {
					room[k] = v
					delete(opts, k)
				}
			}
			room["platforms"] = []map[string]any{input}
		}
		if len(keep) == 0 {
			delete(project, "platforms")
			project["livestream_detached"] = true
		} else {
			project["platforms"] = keep
		}
	}
	if !found {
		return errors.New("input changed before migration")
	}
	return nil
}

// RoomStore limits the existing credential check/save wizard to one room.
// Its snapshot contains no project, agent or private conversation settings.
type RoomStore struct{ Name string }

func (s RoomStore) snapshot(room map[string]any) (core.WizardSnapshot, error) {
	inputs, err := tableList(room, "platforms")
	if err != nil {
		return core.WizardSnapshot{}, err
	}
	entry := core.WizardExistingProject{Name: core.RoomScope(s.Name), Platforms: map[string]map[string]any{}}
	for _, p := range inputs {
		options, _ := p["options"].(map[string]any)
		entry.Platforms[stringOption(p["type"])] = options
	}
	return core.WizardSnapshot{Projects: []core.WizardExistingProject{entry}}, nil
}

func (s RoomStore) Snapshot() (core.WizardSnapshot, error) {
	configMu.Lock()
	defer configMu.Unlock()
	var doc map[string]any
	if _, err := toml.DecodeFile(ConfigPath, &doc); err != nil {
		return core.WizardSnapshot{}, err
	}
	rooms, err := tableList(doc, "livestream_rooms")
	if err != nil {
		return core.WizardSnapshot{}, err
	}
	room, err := roomByName(rooms, s.Name)
	if err != nil {
		return core.WizardSnapshot{}, err
	}
	return s.snapshot(room)
}

func (s RoomStore) ApplyProjects(plan func(core.WizardSnapshot) ([]core.WizardProjectWrite, error)) (string, error) {
	return editRooms(func(_ map[string]any, rooms []map[string]any) error {
		room, err := roomByName(rooms, s.Name)
		if err != nil {
			return err
		}
		snap, err := s.snapshot(room)
		if err != nil {
			return err
		}
		writes, err := plan(snap)
		if err != nil {
			return err
		}
		if len(writes) != 1 || writes[0].Name != core.RoomScope(s.Name) || !IsLivestream(writes[0].PlatformType) {
			return errors.New("invalid livestream input")
		}
		w := writes[0]
		inputs, err := tableList(room, "platforms")
		if err != nil {
			return err
		}
		for _, p := range inputs {
			if p["type"] == w.PlatformType {
				opts, err := subMap(p, "options")
				if err != nil {
					return err
				}
				maps.Copy(opts, w.Options)
				delete(p, "disabled")
				return nil
			}
		}
		room["platforms"] = append(inputs, map[string]any{"type": w.PlatformType, "options": w.Options})
		return nil
	})
}
