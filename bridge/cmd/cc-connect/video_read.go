package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func runVideoRead(args []string) {
	os.Exit(videoReadCommand(args, os.Stdout, os.Stderr))
}

func videoReadCommand(args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if isHelpArg(a) {
			printVideoReadUsage(stdout)
			return 0
		}
	}
	fs := flag.NewFlagSet("video-read", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to config.toml")
	execution := fs.String("execution", "", "execution mode: client or server")
	model := fs.String("model", "", "Responses API model (default gpt-6.3-astra)")
	baseURL := fs.String("base-url", "", "Responses API base URL")
	apiKey := fs.String("api-key", "", "Responses API bearer key")
	prompt := fs.String("prompt", "", "question or analysis prompt")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		printVideoReadUsage(stderr)
		return 2
	}
	videoPath := strings.TrimSpace(fs.Arg(0))

	vrCfg, err := resolveCLIVideoReadConfig(*configPath, *execution, *model, *baseURL, *apiKey)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	vr := core.NewVideoReader(vrCfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res, err := vr.Read(ctx, core.VideoReadRequest{
		Path:      videoPath,
		Prompt:    *prompt,
		Execution: *execution,
		Model:     *model,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	fmt.Fprintln(stdout, core.FormatVideoReadResult(res))
	return 0
}

func resolveCLIVideoReadConfig(configPath, execution, model, baseURL, apiKey string) (core.VideoReadConfig, error) {
	var vrCfg core.VideoReadConfig
	if strings.TrimSpace(configPath) != "" {
		cfg, err := config.LoadPermissive(configPath)
		if err != nil {
			return vrCfg, err
		}
		vrCfg = videoReadConfigFromTOML(cfg)
	} else if defPath := resolveConfigPath(""); defPath != "" {
		if _, err := os.Stat(defPath); err == nil {
			if cfg, err := config.LoadPermissive(defPath); err == nil {
				vrCfg = videoReadConfigFromTOML(cfg)
			}
		}
	}
	if strings.TrimSpace(apiKey) != "" {
		vrCfg.APIKey = strings.TrimSpace(apiKey)
		vrCfg.Enabled = true
	} else if vrCfg.APIKey == "" {
		if envKey := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); envKey != "" {
			vrCfg.APIKey = envKey
			vrCfg.Enabled = true
		}
	}
	if strings.TrimSpace(baseURL) != "" {
		vrCfg.BaseURL = strings.TrimSpace(baseURL)
	} else if vrCfg.BaseURL == "" {
		vrCfg.BaseURL = strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
	}
	if strings.TrimSpace(model) != "" {
		vrCfg.Model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(execution) != "" {
		vrCfg.Execution = strings.TrimSpace(execution)
	}
	return vrCfg, nil
}

func videoReadConfigFromTOML(cfg *config.Config) core.VideoReadConfig {
	if cfg == nil {
		return core.VideoReadConfig{}
	}
	vc := cfg.VideoRead
	apiKey := strings.TrimSpace(vc.OpenAI.APIKey)
	if apiKey == "" && vc.Enabled {
		apiKey = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	}
	baseURL := strings.TrimSpace(vc.OpenAI.BaseURL)
	if baseURL == "" && vc.Enabled {
		baseURL = strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
	}
	return core.VideoReadConfig{
		Enabled:     vc.Enabled,
		Execution:   vc.Execution,
		APIKey:      apiKey,
		BaseURL:     baseURL,
		Model:       vc.OpenAI.Model,
		FFmpegPath:  vc.FFmpegPath,
		FFprobePath: vc.FFprobePath,
	}
}

func printVideoReadUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: bothouse video-read [options] <video-path>

Inspect a local video file using Responses API video_read.

Options:
  --config <path>          Load [video_read] from config.toml
  --execution <mode>       "client" (default, local ffprobe/ffmpeg) or "server" (Files API)
  --model <model>          Model supporting video_read (default gpt-6.3-astra)
  --base-url <url>         OpenAI-compatible base URL (falls back to OPENAI_BASE_URL)
  --api-key <key>          API key (falls back to OPENAI_API_KEY)
  --prompt <text>          Question or instructions for reading the video
  --json                   Print JSON result`)
}
