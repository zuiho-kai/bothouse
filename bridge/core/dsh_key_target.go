package core

import (
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// DSHKeyTarget is where a DSH role reads its model key, and what that key is for: the env variable named by
// llm-deepseek's apiKeyEnv (DSH's default when unset) and the endpoint and model shown to the user next to
// the key field. "bothouse provider ask-key" writes the typed key into this variable of the role's env.
type DSHKeyTarget struct {
	Env     string
	BaseURL string
	Model   string
}

// DSHKeyAgent is a DSH role's agent (agent/dsh): it tells where its model key goes and takes a new value
// for the sessions it starts from now on.
type DSHKeyAgent interface {
	DSHKeyTarget() DSHKeyTarget
	SetEnvVar(key, value string)
}

// ResolveDSHKeyTarget reads the layers a DSH started with args reads, in DSH's order (a later layer replaces
// an entry's whole config, cordis-plugin-include applyEntryPatches): the profile's cordis.patch.yml, the home
// cordis.patch.yml, then every --patch in args. llm-deepseek gives the key variable and the endpoint; the
// model is the acp entry's, else agent-default-model's, else llm-deepseek's first listed model.
func ResolveDSHKeyTarget(args []string, dshHome string) DSHKeyTarget {
	home := DSHHome(dshHome)
	profile := "acp"
	var patches []string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--profile":
			profile = args[i+1]
		case "--patch":
			patches = append(patches, args[i+1])
		}
	}
	layers := append([]string{filepath.Join(home, "profiles", profile, "cordis.patch.yml"), filepath.Join(home, "cordis.patch.yml")}, patches...)
	last := func(id string) *yaml.Node {
		var cfg *yaml.Node
		for _, l := range layers {
			if c := dshPatchEntryConfig(l, id); c != nil {
				cfg = c
			}
		}
		return cfg
	}
	scalar := func(n *yaml.Node, key string) string {
		if n == nil {
			return ""
		}
		if v := mapGet(n, key); v != nil && v.Kind == yaml.ScalarNode {
			return strings.TrimSpace(v.Value)
		}
		return ""
	}
	t := DSHKeyTarget{Env: dshDefaultKeyEnv}
	llm := last("llm-deepseek")
	if env := scalar(llm, "apiKeyEnv"); env != "" {
		t.Env = env
	}
	t.BaseURL = scalar(llm, "baseURL")
	t.Model = scalar(last("acp"), "model")
	if t.Model == "" {
		t.Model = scalar(last("agent-default-model"), "model")
	}
	if t.Model == "" && llm != nil {
		if ms := mapGet(llm, "models"); ms != nil && ms.Kind == yaml.SequenceNode && len(ms.Content) > 0 {
			t.Model = scalar(ms.Content[0], "id")
		}
	}
	return t
}
