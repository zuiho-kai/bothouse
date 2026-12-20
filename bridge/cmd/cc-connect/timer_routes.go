package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

const timerRoutesUsage = `bothouse timer routes get
bothouse timer routes put < routes.json

Read or replace all independent timer routes using local management access.
The get output can be passed back to put. Use {"routes":[]} to clear.
Each route has project, session_key, model ("" for default), target_project and target_model.`

func timerRoutesURL(cfg config.ManagementConfig) string {
	host := core.LocalListenHost(cfg.Host)
	if ip := net.ParseIP(host); ip.IsUnspecified() {
		if ip.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	if cfg.Port <= 0 {
		cfg.Port = 9820
	}
	return (&url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(cfg.Port)), Path: "/api/v1/timer/routes"}).String()
}

// Use the local management API, never the agent socket. The caller must
// already be able to read the instance's admin configuration.
func runTimerRoutes(args []string, in io.Reader, out io.Writer) error {
	var method string
	var body io.Reader
	if len(args) != 1 {
		return fmt.Errorf("usage: %s", timerRoutesUsage)
	}
	switch args[0] {
	case "get":
		method = http.MethodGet
	case "put":
		method, body = http.MethodPut, in
	case "-h", "--help", "help":
		_, err := fmt.Fprintln(out, timerRoutesUsage)
		return err
	default:
		return fmt.Errorf("usage: %s", timerRoutesUsage)
	}
	cfg, err := config.LoadForSetup(resolveConfigPath(""))
	if err != nil || cfg.Management.Enabled == nil || !*cfg.Management.Enabled || cfg.Management.Token == "" {
		return fmt.Errorf("timer routes require access to the local management configuration with authentication enabled")
	}
	req, err := http.NewRequest(method, timerRoutesURL(cfg.Management), body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Management.Token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{
		Timeout:       30 * time.Second,
		Transport:     &http.Transport{}, // Never forward management credentials through an environment proxy.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var reply struct {
		OK    bool            `json:"ok"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil || !reply.OK || res.StatusCode != http.StatusOK || len(reply.Data) == 0 {
		return fmt.Errorf("timer routes: HTTP %d %s", res.StatusCode, reply.Error)
	}
	return json.NewEncoder(out).Encode(reply.Data)
}
