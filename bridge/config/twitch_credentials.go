package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

// SaveTwitchRefreshToken replaces only the configured refresh token. Matching
// the previous value prevents an in-flight refresh from undoing a user edit.
func SaveTwitchRefreshToken(projectName, previous, next string) error {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	raw, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("config is not valid TOML")
	}
	projectIndex, platformIndex := -1, -1
	alreadySaved := false
	for i, project := range cfg.Projects {
		if project.Name != projectName {
			continue
		}
		for j, platform := range project.Platforms {
			token := strings.TrimSpace(stringOption(platform.Options["refresh_token"]))
			if platform.Type != "twitch" || platform.Disabled || (token != previous && token != next) {
				continue
			}
			if platformIndex >= 0 {
				return fmt.Errorf("multiple Twitch entries match the refresh token in project %q", projectName)
			}
			projectIndex, platformIndex, alreadySaved = i, j, token == next
		}
	}
	if platformIndex < 0 {
		return fmt.Errorf("Twitch refresh_token in project %q changed on disk; restart bothouse to load the new setting", projectName)
	}
	if alreadySaved {
		return nil
	}

	lines, _ := splitConfigLines(string(raw))
	spans := buildRawProjectSpans(lines)
	if projectIndex < len(spans) && platformIndex < len(spans[projectIndex].platforms) {
		span := spans[projectIndex].platforms[platformIndex]
		for i := span.optionsStart + 1; span.optionsStart >= 0 && i <= span.optionsEnd; i++ {
			if !matchTomlStringKey(lines[i], "refresh_token") {
				continue
			}
			original := lines[i]
			lines[i] = replaceTomlStringKeyLine(strings.TrimSuffix(original, "\r"), "refresh_token", next)
			if strings.HasSuffix(original, "\r") {
				lines[i] += "\r"
			}
			content := strings.Join(lines, "\n")
			if strings.HasSuffix(string(raw), "\n") {
				content += "\n"
			}
			var check Config
			if err := toml.Unmarshal([]byte(content), &check); err != nil ||
				check.Projects[projectIndex].Platforms[platformIndex].Options["refresh_token"] != next {
				return fmt.Errorf("could not safely replace the Twitch refresh_token field")
			}
			return core.AtomicWriteFile(ConfigPath, []byte(content), 0o600)
		}
	}
	return fmt.Errorf("write refresh_token as a single line under [projects.platforms.options]")
}
