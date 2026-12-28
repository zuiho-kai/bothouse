package main

import (
	"context"
	"log/slog"
	"maps"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

// Legacy entries are still read until moved. Both paths run outside the role engine.
type roomInput struct {
	room     string
	legacy   bool
	platform config.PlatformConfig
}

func livestreamInputs(cfg *config.Config) []roomInput {
	var inputs []roomInput
	for _, room := range cfg.LivestreamRooms {
		for _, p := range room.Platforms {
			if p.Disabled || !config.IsLivestream(p.Type) {
				continue
			}
			opts := map[string]any{}
			maps.Copy(opts, p.Options)
			opts["public_model"], opts["public_model_port"] = room.Model, room.ModelPort
			opts["public_model_url"], opts["public_model_headers"] = room.ModelURL, room.ModelHeaders
			opts["public_pet"], opts["public_pet_port"] = room.Pet, room.PetPort
			opts["public_topic"] = room.Topic
			p.Options = opts
			inputs = append(inputs, roomInput{room.Name, false, p})
		}
	}
	for _, project := range cfg.Projects {
		for _, p := range project.Platforms {
			if config.IsLivestream(p.Type) && !p.Disabled {
				inputs = append(inputs, roomInput{project.Name, true, p})
			}
		}
	}
	return inputs
}

type roomLifecycle struct{ name string }

func (l roomLifecycle) OnPlatformReady(p core.Platform) {
	slog.Info("platform ready", "room", l.name, "platform", p.Name())
}

func (l roomLifecycle) OnPlatformUnavailable(p core.Platform, _ error) {
	slog.Warn("livestream input unavailable", "room", l.name, "platform", p.Name())
}

func (s *roomStages) startLivestreamInputs(inputs []roomInput, create func(string, map[string]any) (core.Platform, error)) (map[core.LivestreamTarget]core.LivestreamListener, func()) {
	listeners := make(map[core.LivestreamTarget]core.LivestreamListener)
	var running []core.Platform
	for _, input := range inputs {
		pc := input.platform
		opts := map[string]any{}
		maps.Copy(opts, pc.Options)
		if input.legacy {
			opts["cc_livestream_broadcast"] = configuredLivestreamBroadcast(opts)
		} else {
			opts["cc_livestream_broadcast"] = s.broadcast(input.room)
		}
		if pc.Type == "twitch" {
			opts["cc_save_twitch_refresh_token"] = func(previous, next string) error {
				if input.legacy {
					return config.SaveTwitchRefreshToken(input.room, previous, next)
				}
				return config.SaveRoomRefreshToken(input.room, previous, next)
			}
		}
		source, err := create(pc.Type, opts)
		if err == nil {
			if live, ok := source.(core.AsyncRecoverablePlatform); ok {
				live.SetLifecycleHandler(roomLifecycle{input.room})
			}
			// Start records setup failures (model or stage) for the dashboard.
			if listener, ok := source.(core.LivestreamListener); ok {
				kind, id := listener.LivestreamProfile()
				target := core.LivestreamTarget{Kind: kind, ID: id}
				if input.legacy {
					target.Project = input.room
				} else {
					target.Room = input.room
				}
				listeners[target] = listener
			}
			err = source.Start(nil)
		}
		if err != nil {
			slog.Warn("livestream input unavailable, check public settings and credentials", "room", input.room, "platform", pc.Type)
			continue
		}
		running = append(running, source)
	}
	return listeners, func() {
		for _, p := range running {
			if err := p.Stop(); err != nil {
				slog.Warn("stop livestream input", "platform", p.Name(), "error", err)
			}
		}
	}
}

func listRooms(path string) ([]core.RoomView, error) {
	var cfg config.Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return nil, err
	}
	rows := make([]core.RoomView, 0, len(cfg.LivestreamRooms))
	for _, room := range cfg.LivestreamRooms {
		row := core.RoomView{Name: room.Name, Model: room.Model, ModelPort: room.ModelPort,
			ModelURL: room.ModelURL, HasModelHeaders: len(room.ModelHeaders) > 0,
			Pet: room.Pet, PetPort: room.PetPort, Topic: room.Topic, Inputs: []core.RoomInput{}}
		for _, input := range room.Platforms {
			kind, id := config.LivestreamRoomID(input)
			row.Inputs = append(row.Inputs, core.RoomInput{Type: input.Type, ID: id, Kind: kind, Disabled: input.Disabled})
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *roomStages) wireLivestreamRooms(srv *core.ManagementServer, path, dataDir string, listeners map[core.LivestreamTarget]core.LivestreamListener) {
	srv.SetLivestreamModels(core.LivestreamModelActions{
		Catalog: livestream.InstalledModels, Test: livestream.TestPublicModel, Save: config.SaveLivestreamModel,
	})
	srv.SetLivestreamRooms(core.RoomActions{
		Listeners: listeners,
		List: func() ([]core.RoomView, error) {
			rows, err := listRooms(path)
			for i, room := range rows {
				if room.PetPort == 0 {
					status := s.status(room.Name)
					rows[i].Stage = &status
				}
			}
			return rows, err
		},
		Stage: func(ctx context.Context, name, action string) error {
			var cfg config.Config
			if _, err := toml.DecodeFile(path, &cfg); err != nil {
				return err
			}
			for _, room := range cfg.LivestreamRooms {
				if room.Name == name && room.PetPort == 0 {
					return s.control(ctx, room, action)
				}
			}
			return errStageUnavailable
		},
		Store: func(name string) core.WizardStore { return config.RoomStore{Name: name} },
		Update: func(change core.RoomEdit) error {
			if err := config.UpdateLivestreamRoom(change, dataDir); err != nil {
				return err
			}
			if change.Action == "public" {
				s.configure(change.Name, change.Pet, change.PetPort)
			}
			return nil
		},
		Test: func(ctx context.Context, change core.RoomEdit) (string, error) {
			return testRoomModel(ctx, path, change)
		},
	})
}

func testRoomModel(ctx context.Context, path string, change core.RoomEdit) (string, error) {
	model := livestream.LocalModel{Name: change.Model, URL: change.ModelURL, Port: change.ModelPort, Headers: change.ModelHeaders}
	if change.ModelHeaders == nil && change.ModelURL != "" {
		cfg, err := config.LoadPermissive(path)
		if err != nil {
			return "", err
		}
		for _, room := range cfg.LivestreamRooms {
			if room.Name == change.Name && room.ModelURL == change.ModelURL {
				model.Headers = room.ModelHeaders
				break
			}
		}
	}
	return model.Test(ctx)
}
