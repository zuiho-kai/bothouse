package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// runSecretAsk: "bothouse secret ask" asks the user for one sensitive value in the small key page of
// the desktop window (also the panel and a paired phone; core/management_secret_request.go). The value
// never reaches this process: it prints only "已保存" with the name and how to use it.
func runSecretAsk(args []string) {
	fs := flag.NewFlagSet("secret ask", flag.ExitOnError)
	configFile := fs.String("config", "", "path to the bridge's config.toml")
	dataDir := fs.String("data-dir", "", "bridge data dir (default $CC_DATA_DIR); its config.toml is used")
	name := fs.String("name", "", "name to store the value under (required)")
	desc := fs.String("desc", "", "what the value is and what it is for, shown to the user (required)")
	env := fs.String("env", "", "also point this env variable of the role at it")
	project := fs.String("project", os.Getenv("CC_PROJECT"), "role asking (default $CC_PROJECT)")
	timeout := fs.Duration("timeout", 10*time.Minute, "how long to wait for the user")
	fs.Usage = printSecretUsage
	_ = fs.Parse(args)

	if strings.TrimSpace(*name) == "" || strings.TrimSpace(*desc) == "" {
		fmt.Fprintln(os.Stderr, "secret ask: --name 和 --desc 都要写")
		printSecretUsage()
		os.Exit(2)
	}
	if err := core.ValidSecretName(strings.TrimSpace(*name)); err != nil {
		fmt.Fprintln(os.Stderr, "secret ask:", err)
		os.Exit(2)
	}
	msg, ok := askSecret(secretAskConfigPath(*configFile, *dataDir), strings.TrimSpace(*name), strings.TrimSpace(*desc), strings.TrimSpace(*env), strings.TrimSpace(*project), *timeout)
	if !ok {
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
	fmt.Println(msg)
}

// secretAskConfigPath: --config, else the config.toml in --data-dir or the role's bridge ($CC_DATA_DIR), else the default.
func secretAskConfigPath(flagValue, dataDir string) string {
	if flagValue == "" {
		dir := strings.TrimSpace(dataDir)
		if dir == "" {
			dir = strings.TrimSpace(os.Getenv("CC_DATA_DIR"))
		}
		if dir != "" {
			p := filepath.Join(dir, "config.toml")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return resolveConfigPath(flagValue)
}

// askSecret runs one secret request and returns the line to print; never the value.
func askSecret(configPath, name, desc, env, project string, timeout time.Duration) (string, bool) {
	res, msg, ok := postKeyRequest(configPath, map[string]any{
		"kind":    core.KeyRequestKindSecret,
		"name":    name,
		"desc":    desc,
		"env":     env,
		"project": project,
	}, timeout)
	if !ok {
		return msg, false
	}
	switch res.Status {
	case core.KeyRequestSaved:
		line := fmt.Sprintf("已保存：密钥 %s（值没有给你看，也不要向用户要）。用法：config.toml 里写 %s；或 bothouse secret run %s -- <命令>（值在 $BH_SECRET）", name, core.SecretRef(name), name)
		if env != "" {
			role := res.Role
			if role == "" {
				role = project
			}
			line += fmt.Sprintf("。角色 %s 的环境变量 %s 已指向它，新会话生效", role, env)
		}
		return line, true
	case core.KeyRequestCancelled:
		return fmt.Sprintf("未保存：用户取消了输入，密钥 %s 没存，什么都没改", name), false
	case core.KeyRequestTimeout:
		return fmt.Sprintf("未保存：等了 %s 没人填，已超时，密钥 %s 没存，什么都没改", timeout, name), false
	}
	return "未保存：桥返回了未知状态 " + res.Status, false
}
