package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// 来源：沿用原 PR #2843 对 DSH ACP 单次握手探测的超时预算（12 秒，小于 bridge.mjs 的 15 秒调用上限）。
const dshModelProbeTimeout = 12 * time.Second

type dshCatalogModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type dshCatalogRoute struct {
	Provider string            `json:"provider"`
	Name     string            `json:"name"`
	Models   []dshCatalogModel `json:"models"`
}

func probeDSHModelRoutes(ctx context.Context) ([]dshCatalogRoute, error) {
	cmd, args, err := core.DSHACPCommand()
	if err != nil {
		return nil, err
	}
	agent, err := core.CreateAgent("acp", map[string]any{"cmd": cmd, "args": args})
	if err != nil {
		return nil, fmt.Errorf("create DSH ACP model probe: %w", err)
	}
	prober, ok := agent.(interface {
		ProbeModelValues(context.Context) ([]core.ModelOption, error)
	})
	if !ok {
		return nil, fmt.Errorf("acp agent does not support ProbeModelValues")
	}
	models, err := prober.ProbeModelValues(ctx)
	if err != nil {
		return nil, fmt.Errorf("list DSH ACP models: %w", err)
	}
	return dshModelRoutes(models), nil
}

func dshModelRoutes(models []core.ModelOption) []dshCatalogRoute {
	routes := []dshCatalogRoute{}
	positions := make(map[string]int)
	for _, model := range models {
		// DSH ACP represents each model ID as ["provider-route","model-id"].
		var id []string
		if err := json.Unmarshal([]byte(model.Name), &id); err != nil || len(id) != 2 || id[0] == "" || id[1] == "" {
			continue
		}
		idx, found := positions[id[0]]
		if !found {
			idx = len(routes)
			positions[id[0]] = idx
			routes = append(routes, dshCatalogRoute{Provider: id[0], Name: id[0]})
		}
		name := model.Alias
		if name == "" {
			name = id[1]
		}
		routes[idx].Models = append(routes[idx].Models, dshCatalogModel{ID: id[1], Name: name})
	}
	return routes
}
