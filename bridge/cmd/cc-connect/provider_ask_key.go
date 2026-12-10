package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// runProviderAskKey: "bothouse provider ask-key" asks the user for a role's API key in a small page
// of the desktop window (also the panel and a paired phone), and the running bridge saves it into
// that role's provider. The key never reaches this process: the command only prints whether it was
// saved, so an AI can call it without the key passing through its chat (core/management_key_request.go).
func runProviderAskKey(args []string) {
	fs := flag.NewFlagSet("provider ask-key", flag.ExitOnError)
	configFile := fs.String("config", "", "path to config file")
	project := fs.String("project", "", "role (project) that needs the key (required)")
	name := fs.String("name", "", "provider of that role to put the key in (default: the role's active provider)")
	timeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for the user")
	_ = fs.Parse(args)

	if *project == "" {
		fmt.Fprintln(os.Stderr, "Error: --project is required")
		fs.Usage()
		os.Exit(1)
	}
	initConfigPath(*configFile)
	msg, ok := askKey(config.ConfigPath, *project, *name, *timeout)
	if !ok {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
	fmt.Println(msg)
}

// askKey runs one key request against the bridge of configPath and returns the line to print.
func askKey(configPath, project, provider string, timeout time.Duration) (string, bool) {
	cfg, err := config.LoadForSetup(configPath)
	if err != nil {
		return fmt.Sprintf("未保存：读不了配置 %s：%v", configPath, err), false
	}
	if cfg.Management.Enabled == nil || !*cfg.Management.Enabled {
		return "未保存：桥的管理接口没开（[management] enabled = true），没法弹出输入框", false
	}
	port := cfg.Management.Port
	if port <= 0 {
		port = 9820
	}
	host := cfg.Management.Host
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	base := fmt.Sprintf("http://%s:%d", host, port)

	body, _ := json.Marshal(map[string]any{
		"project":     project,
		"provider":    provider,
		"timeout_sec": int(timeout.Seconds()),
	})
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/key-requests", bytes.NewReader(body))
	if err != nil {
		return "未保存：" + err.Error(), false
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Management.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Management.Token)
	}
	resp, err := (&http.Client{Timeout: timeout + 30*time.Second}).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Timeout() {
			return fmt.Sprintf("未保存：等了 %s 没有回应，已超时，配置没改", timeout), false
		}
		return fmt.Sprintf("未保存：连不上桥（%s），要先运行 bothouse：%v", base, err), false
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Data  struct {
			Status   string `json:"status"`
			Role     string `json:"role"`
			Provider string `json:"provider"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Sprintf("未保存：桥返回了看不懂的回复（HTTP %d）", resp.StatusCode), false
	}
	if !out.OK {
		return "未保存：" + out.Error, false
	}
	role := out.Data.Role
	if role == "" {
		role = project
	}
	switch out.Data.Status {
	case core.KeyRequestSaved:
		if out.Data.Provider == "" { // a DSH role: the key went into its env, there is no provider to name
			return fmt.Sprintf("已保存：角色 %s", role), true
		}
		return fmt.Sprintf("已保存：角色 %s（provider %s）", role, out.Data.Provider), true
	case core.KeyRequestCancelled:
		return fmt.Sprintf("未保存：用户取消了输入，角色 %s 的配置没改", role), false
	case core.KeyRequestTimeout:
		return fmt.Sprintf("未保存：等了 %s 没人填，已超时，角色 %s 的配置没改", timeout, role), false
	}
	return "未保存：桥返回了未知状态 " + out.Data.Status, false
}
