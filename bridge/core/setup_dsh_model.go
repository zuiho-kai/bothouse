package core

// Which model a new DSH role talks to, and the key it uses. A DSH role needs both, or every turn fails with
// "llm-deepseek: no API key for provider route ..."; the wizard checks before it writes anything.
//
//   - a third-party API picked in the wizard: a vendor's own Anthropic endpoint (DeepSeek official: only the key),
//     or "custom" = a relay (base_url + key + model). The key goes into the role's env (DSHKeyEnv);
//   - none picked: the user's own DSH setup. Its llm-deepseek / agent-default-model / acp entries (dshHome's
//     profiles/acp/cordis.patch.yml, then cordis.patch.yml) are carried into the role's overlay, and the key its
//     apiKeyEnv names must be somewhere DSH looks (dsh-credentials-local: the credentials file's refs, the
//     launch env, $DSH_HOME/.env) — or a DeepSeek account login.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// dshDefaultKeyEnv is llm-deepseek's apiKeyEnv default (dsh-llm-deepseek-api-key).
const dshDefaultKeyEnv = "DEEPSEEK_API_KEY"

// dshModelEntryIDs are the entries that set DSH's model: endpoints/providers, keys, default model, and acp model.
var dshModelEntryIDs = []string{"llm-deepseek", "llm-pi-ai", "agent-default-model", "acp"}

// dshProviderBase is the Anthropic endpoint DSH uses for p: the vendor's own, or a custom relay's base_url.
func dshProviderBase(p WizardProvider) (string, error) {
	if p.Vendor == "custom" {
		if b := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/"); b != "" {
			return b, nil
		}
		return "", fmt.Errorf("custom provider for DSH: base_url (the relay's Anthropic endpoint) is required")
	}
	v, _ := wizardVendor(p.Vendor)
	if base := v.Endpoints[ProtocolAnthropic]; base != "" {
		return base, nil
	}
	return "", fmt.Errorf("%s has no Anthropic endpoint, which DSH needs", p.Vendor)
}

// dshHomeLayers are dshHome's own patch layers in DSH's order (a later one wins).
func dshHomeLayers(dshHome string) []string {
	home := DSHHome(dshHome)
	// The web and desktop profiles first (#1662): a user with only DSH and its channels plugin set the model up
	// there, and the members of those channels are this bridge's roles. The acp profile and the home layer win.
	return []string{filepath.Join(home, "profiles", "web", "cordis.patch.yml"), filepath.Join(home, "profiles", DSHDesktopProfile, "cordis.patch.yml"),
		filepath.Join(home, "profiles", "acp", "cordis.patch.yml"), filepath.Join(home, "cordis.patch.yml")}
}

// dshOwnModelPatch is the user's own model entries from dshHome (dshModelEntryIDs, each the config of the last
// layer that sets it), as overlay text; "" when the selected route has no matching definition. keyEnv is the
// selected provider's apiKeyEnv.
func dshOwnModelPatch(dshHome string) (patch, keyEnv string, err error) {
	patch, _, keyEnv, err = dshOwnModelPatchWithProvider(dshHome)
	return patch, keyEnv, err
}

func dshOwnModelPatchWithProvider(dshHome string) (patch, provider, keyEnv string, err error) {
	cfgs := make(map[string]*yaml.Node, len(dshModelEntryIDs))
	layers := dshHomeLayers(dshHome)
	for _, id := range dshModelEntryIDs {
		var cfg *yaml.Node
		for _, l := range layers {
			if c := dshPatchEntryConfig(l, id); c != nil {
				cfg = c
			}
		}
		if cfg != nil {
			cfgs[id] = cfg
		}
	}

	provider = "deepseek-official"
	for _, id := range []string{"acp", "agent-default-model"} {
		if c := cfgs[id]; c != nil {
			if v := mapGet(c, "provider"); v != nil && strings.TrimSpace(v.Value) != "" {
				provider = strings.TrimSpace(v.Value)
				break
			}
		}
	}

	switch provider {
	case "deepseek-official":
		cfg := cfgs["llm-deepseek"]
		if cfg == nil {
			return "", provider, "", nil
		}
		keyEnv = dshDefaultKeyEnv
		if v := mapGet(cfg, "apiKeyEnv"); v != nil && strings.TrimSpace(v.Value) != "" {
			keyEnv = strings.TrimSpace(v.Value)
		}
	case "deepseek-account":
		// Account logins carry their credential in .credentials.yaml records rather than an apiKeyEnv.
	default:
		pi := cfgs["llm-pi-ai"]
		if pi == nil {
			return "", provider, "", nil
		}
		providers := mapGet(pi, "providers")
		if providers == nil || providers.Kind != yaml.MappingNode {
			return "", provider, "", nil
		}
		route := mapGet(providers, provider)
		if route == nil || route.Kind != yaml.MappingNode {
			return "", provider, "", nil
		}
		if v := mapGet(route, "apiKeyEnv"); v != nil && strings.TrimSpace(v.Value) != "" {
			keyEnv = strings.TrimSpace(v.Value)
		}
	}

	if cfgs["acp"] == nil && cfgs["agent-default-model"] != nil {
		defaultCfg := cfgs["agent-default-model"]
		acpCfg := &yaml.Node{Kind: yaml.MappingNode}
		if v := mapGet(defaultCfg, "provider"); v != nil && strings.TrimSpace(v.Value) != "" {
			mapSet(acpCfg, "provider", &yaml.Node{Kind: yaml.ScalarNode, Value: strings.TrimSpace(v.Value)})
		}
		if v := mapGet(defaultCfg, "model"); v != nil && strings.TrimSpace(v.Value) != "" {
			mapSet(acpCfg, "model", &yaml.Node{Kind: yaml.ScalarNode, Value: strings.TrimSpace(v.Value)})
		}
		if len(acpCfg.Content) > 0 {
			cfgs["acp"] = acpCfg
		}
	}

	var entries []*yaml.Node
	for _, id := range dshModelEntryIDs {
		cfg := cfgs[id]
		if cfg == nil {
			continue
		}
		e := &yaml.Node{Kind: yaml.MappingNode}
		mapSet(e, "id", &yaml.Node{Kind: yaml.ScalarNode, Value: id})
		mapSet(e, "config", cfg)
		entries = append(entries, e)
	}
	if len(entries) == 0 {
		return "", provider, keyEnv, nil
	}
	var buf strings.Builder
	buf.WriteString("# written by the bothouse setup wizard: the model setup from your DSH home (" + DSHHome(dshHome) + ").\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.SequenceNode, Content: entries}); err != nil {
		return "", "", "", err
	}
	if err := enc.Close(); err != nil {
		return "", "", "", err
	}
	return buf.String(), provider, keyEnv, nil
}

// dshCredentials reads what matters here from $DSH_HOME/.credentials.yaml: the stored refs (env name → key) and
// whether there is a DeepSeek account login (a deepseek-account* record; client-connection is the web UI's own).
func dshCredentials(dshHome string) (refs map[string]string, account bool) {
	refs = map[string]string{}
	b, err := os.ReadFile(filepath.Join(DSHHome(dshHome), ".credentials.yaml"))
	if err != nil {
		return refs, false
	}
	var doc struct {
		Refs    map[string]any `yaml:"refs"`
		Records map[string]any `yaml:"records"`
	}
	if yaml.Unmarshal(b, &doc) != nil {
		return refs, false
	}
	for k, v := range doc.Refs {
		if s, ok := v.(string); ok && s != "" {
			refs[k] = s
		}
	}
	for k := range doc.Records {
		if strings.HasPrefix(k, "deepseek-account") {
			account = true
		}
	}
	return refs, account
}

// Source: Harness uses Node util.parseEnv: quotes preserve # and multiline values,
// unquoted # starts a comment, dollar expressions stay literal, and the last assignment wins.
var dshDotenvEntry = regexp.MustCompile("(?m)^[\t ]*(?:export[\t ]+)?([A-Za-z_][A-Za-z0-9_]*)[\t ]*=[\t ]*(?:\"([^\"]*)\"|'([^']*)'|`([^`]*)`|([^\r\n#]*))")

// dshDotenvHas checks presence only, without loading values into the bridge environment.
func dshDotenvHas(dshHome, name string) bool {
	return dotenvValue(filepath.Join(DSHHome(dshHome), ".env"), name) != ""
}

// dotenvValue: name's value in the .env file at path ("" when the file or the name is missing), parsed
// with dshDotenvEntry; the last assignment wins. Nothing is loaded into the bridge environment.
func dotenvValue(path, name string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	value := ""
	for _, entry := range dshDotenvEntry.FindAllStringSubmatch(strings.ReplaceAll(string(b), "\r", ""), -1) {
		if entry[1] == name {
			value = entry[2] + entry[3] + entry[4] + strings.TrimSpace(entry[5]) // one group matched
		}
	}
	return value
}

// dshModelSetup checks that a new DSH role will have a model and a key, before anything is written. It returns
// the key env for the role (KEY → value; written to its config env and DSHEnvPath): the wizard's api_key for p,
// or — with no p — the user's own key when it is only in this process's env (the service may not have it).
func dshModelSetup(lang, project, dshHome string, p *WizardProvider) (map[string]string, error) {
	if p != nil {
		if _, err := dshProviderBase(*p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.APIKey) == "" {
			return nil, &wizardCodedError{code: "dsh_no_key", msg: dshNoKeyText(lang, project, "provider.api_key")}
		}
		return map[string]string{DSHKeyEnv: strings.TrimSpace(p.APIKey)}, nil
	}
	_, provider, keyEnv, err := dshOwnModelPatchWithProvider(dshHome)
	if err != nil {
		return nil, err
	}
	isCustom := provider != "" && provider != "deepseek-official" && provider != "deepseek-account"
	if isCustom {
		if keyEnv == "" {
			return nil, &wizardCodedError{code: "dsh_no_key", msg: dshNoKeyText(lang, project, provider)}
		}
	} else if keyEnv == "" {
		keyEnv = dshDefaultKeyEnv
	}
	refs, account := dshCredentials(dshHome)
	if refs[keyEnv] != "" || dshDotenvHas(dshHome, keyEnv) {
		return nil, nil
	}
	if v := os.Getenv(keyEnv); v != "" {
		return map[string]string{keyEnv: v}, nil
	}
	if !isCustom && account {
		return nil, nil
	}
	return nil, &wizardCodedError{code: "dsh_no_key", msg: dshNoKeyText(lang, project, keyEnv)}
}

// wizardCodedError is an error with a code the setup result carries (WizardResult.ErrorCode).
type wizardCodedError struct{ code, msg string }

func (e *wizardCodedError) Error() string { return e.msg }

// dshNoKeyText: a DSH role would have no key for its model (what = the missing field or env name).
func dshNoKeyText(lang, project, what string) string {
	return tr3(lang,
		fmt.Sprintf("DSH 角色 %q 没有可用的模型 key（缺 %s），这样配出来每轮都会报 no API key。请给这个角色填 provider："+
			`官方 DeepSeek 填 {"vendor":"deepseek","api_key":"sk-…"}；中转填 {"vendor":"custom","base_url":"https://<中转>","api_key":"…","model":"<模型名>"}。`+
			"或者先在 DSH 里配好 key（DSH 网页的 Models 页，或 export DEEPSEEK_API_KEY）再运行向导。", project, what),
		fmt.Sprintf("DSH ロール %q に使えるモデルの key がありません（%s がない）。このままでは毎ターン no API key エラーになります。provider を指定してください："+
			`公式 DeepSeek は {"vendor":"deepseek","api_key":"sk-…"}、中継は {"vendor":"custom","base_url":"https://<中継>","api_key":"…","model":"<モデル名>"}。`+
			"または先に DSH で key を設定してから（DSH Web の Models ページ、または export DEEPSEEK_API_KEY）ウィザードを実行してください。", project, what),
		fmt.Sprintf("DSH role %q has no usable model key (%s is missing); every turn would fail with \"no API key\". Give the role a provider: "+
			`DeepSeek official {"vendor":"deepseek","api_key":"sk-…"}; a relay {"vendor":"custom","base_url":"https://<relay>","api_key":"…","model":"<model>"}. `+
			"Or set the key in DSH first (DSH web Models page, or export DEEPSEEK_API_KEY) and run the wizard again.", project, what))
}
