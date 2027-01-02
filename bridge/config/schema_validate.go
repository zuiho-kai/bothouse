package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	ccconnect "github.com/chenhg5/cc-connect"
)

// SchemaIssue describes a single field-level configuration validation failure.
type SchemaIssue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// SchemaError aggregates all field-level schema validation errors found in a config.
type SchemaError struct {
	Issues []SchemaIssue `json:"issues"`
}

func (e *SchemaError) Error() string {
	if e == nil || len(e.Issues) == 0 {
		return "config schema validation failed"
	}
	parts := make([]string, len(e.Issues))
	for i, iss := range e.Issues {
		if iss.Field != "" {
			parts[i] = fmt.Sprintf("%s: %s", iss.Field, iss.Message)
		} else {
			parts[i] = iss.Message
		}
	}
	return "config schema validation failed: " + strings.Join(parts, "; ")
}

// ValidateSchema performs strict schema pre-validation on cfg, returning a
// *SchemaError with field-level issues when any check fails.
func ValidateSchema(cfg *Config) error {
	if cfg == nil {
		return &SchemaError{Issues: []SchemaIssue{{Field: "config", Message: "configuration is nil"}}}
	}
	return cfg.validateSchemaInternal(false)
}

// ValidateSchemaPermissive validates field formats, enums, ports, URLs, and
// duplicate identifiers while allowing partial configs without projects or platforms
// (for example, setup wizard drafts or global-only settings files).
func ValidateSchemaPermissive(cfg *Config) error {
	if cfg == nil {
		return &SchemaError{Issues: []SchemaIssue{{Field: "config", Message: "configuration is nil"}}}
	}
	return cfg.validateSchemaInternal(true)
}

// ValidateTOML parses raw TOML bytes, resolves env/secret placeholders on the
// temporary validation copy (matching Load), and validates the configuration schema.
func ValidateTOML(raw []byte, permissive bool) (*Config, error) {
	cfg := &Config{Log: LogConfig{Level: "info"}}
	if _, err := toml.Decode(string(raw), cfg); err != nil {
		return nil, &SchemaError{
			Issues: []SchemaIssue{{Field: "toml", Message: fmt.Sprintf("invalid TOML syntax: %v", err)}},
		}
	}
	resolveEnvInConfig(cfg)
	if cfg.DataDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.DataDir = ccconnect.DataDir(home)
		} else {
			cfg.DataDir = ".bothouse"
		}
	}
	resolveSecretsInConfig(cfg)
	if err := cfg.validateSchemaInternal(permissive); err != nil {
		return nil, err
	}
	if !permissive {
		if err := cfg.validateInternal(false); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// ValidateConfigFile reads path from disk and validates its TOML syntax and schema.
func ValidateConfigFile(path string, permissive bool) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	return ValidateTOML(raw, permissive)
}

func (c *Config) validateSchemaInternal(permissive bool) error {
	var issues []SchemaIssue
	add := func(field, msg string) {
		issues = append(issues, SchemaIssue{Field: field, Message: msg})
	}

	switch strings.ToLower(strings.TrimSpace(c.Language)) {
	case "", "auto", "en", "english", "zh", "chinese", "zh-cn", "zh-tw", "zh_tw", "zhtw", "ja", "japanese", "es", "spanish":
	default:
		add("language", fmt.Sprintf("unsupported language %q (expected one of: en, zh, zh-TW, ja, es, auto)", c.Language))
	}

	switch strings.ToLower(strings.TrimSpace(c.AttachmentSend)) {
	case "", "on", "off":
	default:
		add("attachment_send", fmt.Sprintf("unsupported value %q (expected \"on\" or \"off\")", c.AttachmentSend))
	}

	switch strings.ToLower(strings.TrimSpace(c.Log.Level)) {
	case "", "debug", "info", "warn", "warning", "error":
	default:
		add("log.level", fmt.Sprintf("unsupported log level %q (expected debug, info, warn, or error)", c.Log.Level))
	}

	if c.Management.Port < 0 || c.Management.Port > 65535 {
		add("management.port", fmt.Sprintf("port %d out of range 0..65535", c.Management.Port))
	}
	if c.Webhook.Port < 0 || c.Webhook.Port > 65535 {
		add("webhook.port", fmt.Sprintf("port %d out of range 0..65535", c.Webhook.Port))
	}
	if c.Bridge.Port < 0 || c.Bridge.Port > 65535 {
		add("bridge.port", fmt.Sprintf("port %d out of range 0..65535", c.Bridge.Port))
	}

	if c.Gate.Port < 0 || c.Gate.Port > 65535 {
		add("gate.port", fmt.Sprintf("port %d out of range 0..65535", c.Gate.Port))
	}
	if u := strings.TrimSpace(c.Gate.VectorURL); u != "" {
		if err := validateHTTPURL(u); err != nil {
			add("gate.vector_url", err.Error())
		}
	}

	switch strings.ToLower(strings.TrimSpace(c.Cron.SessionMode)) {
	case "", "reuse", "new_per_run":
	default:
		add("cron.session_mode", fmt.Sprintf("unsupported value %q (expected \"reuse\" or \"new_per_run\")", c.Cron.SessionMode))
	}

	if c.Relay.TimeoutSecs != nil && *c.Relay.TimeoutSecs < 0 {
		add("relay.timeout_secs", "must be >= 0")
	}
	switch strings.ToLower(strings.TrimSpace(c.Relay.Visibility)) {
	case "", "full", "summary", "none":
	default:
		add("relay.visibility", fmt.Sprintf("unsupported value %q (expected \"full\", \"summary\", or \"none\")", c.Relay.Visibility))
	}
	if c.Relay.BotLoopProtection.MaxRounds < 0 {
		add("relay.bot_loop_protection.max_rounds", "must be >= 0")
	}
	if c.Relay.BotLoopProtection.WindowSecs < 0 {
		add("relay.bot_loop_protection.window_secs", "must be >= 0")
	}

	if strings.ContainsRune(c.DataDir, '\x00') {
		add("data_dir", "path contains invalid NUL byte")
	}
	if c.MaxAttachmentSizeMB < 0 {
		add("max_attachment_size_mb", "must be >= 0")
	}

	globalProviders := make(map[string]bool, len(c.Providers))
	for i, p := range c.Providers {
		prefix := fmt.Sprintf("providers[%d]", i)
		name := strings.TrimSpace(p.Name)
		if name == "" {
			add(prefix+".name", "provider name is required")
		} else if globalProviders[name] {
			add(prefix+".name", fmt.Sprintf("duplicate global provider name %q", name))
		} else {
			globalProviders[name] = true
		}
		if u := strings.TrimSpace(p.BaseURL); u != "" {
			if err := validateHTTPURL(u); err != nil {
				add(prefix+".base_url", err.Error())
			}
		}
		for epKey, epURL := range p.Endpoints {
			if u := strings.TrimSpace(epURL); u != "" {
				if err := validateHTTPURL(u); err != nil {
					add(fmt.Sprintf("%s.endpoints.%s", prefix, epKey), err.Error())
				}
			}
		}
	}

	if !permissive && len(c.Projects) == 0 && len(c.LivestreamRooms) == 0 {
		add("projects", "at least one [[projects]] entry is required")
	}

	seenProjects := make(map[string]bool, len(c.Projects))
	for i, proj := range c.Projects {
		prefix := fmt.Sprintf("projects[%d]", i)
		name := strings.TrimSpace(proj.Name)
		if name == "" {
			add(prefix+".name", "project name is required")
		} else if seenProjects[name] {
			add(prefix+".name", fmt.Sprintf("duplicate project name %q", name))
		} else {
			seenProjects[name] = true
		}

		switch strings.TrimSpace(proj.Mode) {
		case "", "multi-workspace":
		default:
			add(prefix+".mode", fmt.Sprintf("unsupported project mode %q (expected \"\" or \"multi-workspace\")", proj.Mode))
		}

		switch strings.TrimSpace(proj.DispatchMode) {
		case "", "solo", "team", "mixed":
		default:
			add(prefix+".dispatch_mode", fmt.Sprintf("unsupported dispatch_mode %q (expected \"solo\", \"team\", or \"mixed\")", proj.DispatchMode))
		}

		if u := strings.TrimSpace(proj.GateURL); u != "" {
			if err := validateHTTPURL(u); err != nil {
				add(prefix+".gate_url", err.Error())
			}
		}
		if strings.ContainsRune(proj.BaseDir, '\x00') {
			add(prefix+".base_dir", "path contains invalid NUL byte")
		}
		if proj.Mode == "multi-workspace" {
			if strings.TrimSpace(proj.BaseDir) == "" {
				add(prefix+".base_dir", "multi-workspace mode requires base_dir")
			}
			if _, ok := proj.Agent.Options["work_dir"]; ok {
				add(prefix+".agent.options.work_dir", "multi-workspace mode conflicts with agent work_dir (use base_dir instead)")
			}
		}

		if !permissive && strings.TrimSpace(proj.Agent.Type) == "" {
			add(prefix+".agent.type", "agent type is required")
		}

		if workDir, ok := proj.Agent.Options["work_dir"].(string); ok && strings.ContainsRune(workDir, '\x00') {
			add(prefix+".agent.options.work_dir", "path contains invalid NUL byte")
		}

		projProviders := make(map[string]bool, len(proj.Agent.Providers)+len(proj.Agent.ProviderRefs))
		for j, p := range proj.Agent.Providers {
			pPrefix := fmt.Sprintf("%s.agent.providers[%d]", prefix, j)
			pn := strings.TrimSpace(p.Name)
			if pn == "" {
				add(pPrefix+".name", "provider name is required")
			} else {
				projProviders[pn] = true
			}
			if u := strings.TrimSpace(p.BaseURL); u != "" {
				if err := validateHTTPURL(u); err != nil {
					add(pPrefix+".base_url", err.Error())
				}
			}
		}
		for j, ref := range proj.Agent.ProviderRefs {
			rn := strings.TrimSpace(ref)
			if rn == "" {
				add(fmt.Sprintf("%s.agent.provider_refs[%d]", prefix, j), "provider reference must not be empty")
				continue
			}
			// A ref may name an inline [[projects.agent.providers]] entry (inline
			// override takes precedence in ResolveProviderRefs) or a global one.
			if !permissive && !projProviders[rn] && !globalProviders[rn] {
				add(fmt.Sprintf("%s.agent.provider_refs[%d]", prefix, j), fmt.Sprintf("references unknown provider %q", rn))
			} else if globalProviders[rn] {
				projProviders[rn] = true
			}
		}

		if activeProv, ok := proj.Agent.Options["provider"].(string); ok {
			ap := strings.TrimSpace(activeProv)
			hasConfiguredProviders := len(proj.Agent.Providers) > 0 || len(proj.Agent.ProviderRefs) > 0 || len(c.Providers) > 0
			if ap != "" && hasConfiguredProviders && !permissive {
				if !projProviders[ap] && !globalProviders[ap] {
					add(prefix+".agent.options.provider", fmt.Sprintf("references unknown provider %q", ap))
				}
			}
		}

		if !permissive && len(proj.Platforms) == 0 && !proj.LivestreamDetached {
			add(prefix+".platforms", "at least one [[projects.platforms]] entry is required")
		}
		for j, pl := range proj.Platforms {
			if strings.TrimSpace(pl.Type) == "" {
				add(fmt.Sprintf("%s.platforms[%d].type", prefix, j), "platform type is required")
			}
		}
	}

	if len(issues) > 0 {
		return &SchemaError{Issues: issues}
	}
	return nil
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL syntax")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("invalid URL: scheme must be http or https")
	}
	if strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("invalid URL: host is required")
	}
	return nil
}
