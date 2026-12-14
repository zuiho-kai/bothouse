package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const deviceUsage = "bothouse iot <role> status | set_volume <0-100> | stop"

func init() {
	topLevelCommandHandlers["iot"] = func(args []string) {
		if len(args) == 0 || isHelpArg(args[0]) {
			fmt.Println(deviceUsage)
			return
		}
		if err := deviceCommand(args, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

type deviceRequest struct {
	Source  string `json:"source"`
	Owner   string `json:"owner_id"`
	Project string `json:"project"`
	Role    string `json:"role"`
	Action  string `json:"action"`
	ID      string `json:"request_id"`
	Expires int64  `json:"expires_at_ms"`
	Volume  *int   `json:"volume,omitempty"`
}

type deviceReceipt struct {
	OK       bool   `json:"ok"`
	Code     string `json:"code"`
	Role     string `json:"role"`
	Action   string `json:"action"`
	ID       string `json:"request_id"`
	Online   bool   `json:"online"`
	Verified bool   `json:"verified"`
	Volume   *int   `json:"volume,omitempty"`
	Previous *int   `json:"previous,omitempty"`
}

func newDeviceRequest(args []string, claims core.CallerClaims) (deviceRequest, error) {
	var command deviceRequest
	if claims.Kind != core.CallerHuman || claims.Platform == "" || claims.UserID == "" || claims.Project == "" {
		return command, errors.New("device control requires an active human turn")
	}
	if len(args) < 2 || args[0] == "" {
		return command, errors.New(deviceUsage)
	}
	switch {
	case len(args) == 2 && (args[1] == "status" || args[1] == "stop"):
	case len(args) == 3 && args[1] == "set_volume":
		volume, err := strconv.Atoi(args[2])
		if err != nil || volume < 0 || volume > 100 {
			return command, errors.New(deviceUsage)
		}
		command.Volume = &volume
	default:
		return command, errors.New(deviceUsage)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return command, err
	}
	command.Source, command.Owner, command.Project = "owner", claims.Platform+":"+claims.UserID, claims.Project
	command.Role, command.Action = args[0], args[1]
	command.ID, command.Expires = hex.EncodeToString(nonce[:]), time.Now().Add(20*time.Second).UnixMilli()
	return command, nil
}

func (command deviceRequest) confirm(receipt deviceReceipt) error {
	if receipt.ID != command.ID || receipt.Role != command.Role || receipt.Action != command.Action {
		return errors.New("device receipt does not match the request")
	}
	if !receipt.OK || !receipt.Online {
		return fmt.Errorf("device action unconfirmed (%s), not queued", receipt.Code)
	}
	if command.Action == "stop" && receipt.Code == "stopped_local" && !receipt.Verified {
		return nil
	}
	if command.Action == "stop" || receipt.Code != "ok" || !receipt.Verified || receipt.Volume == nil || *receipt.Volume < 0 || *receipt.Volume > 100 || (command.Volume != nil && (*command.Volume != *receipt.Volume || receipt.Previous == nil)) {
		return errors.New("device readback failed, do not retry automatically")
	}
	return nil
}

func deviceCommand(args []string, output io.Writer) error {
	project, session := os.Getenv("CC_PROJECT"), os.Getenv("CC_SESSION_KEY")
	_, claims, err := fetchCallerToken("", project, session)
	if err != nil || claims.Session != session || claims.Project != project || os.Getenv("CC_HANDOFF") != "" {
		return errors.New("device control requires an authenticated owner conversation")
	}
	command, err := newDeviceRequest(args, claims)
	if err != nil {
		return err
	}
	path := filepath.Join(identityDataDir(""), "run", "iot.sock")
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 21 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	data, err := json.Marshal(command)
	if err != nil {
		return err
	}
	response, err := client.Post("http://unix/v1/control", "application/json", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("device service unavailable or response lost, not queued: %w", err)
	}
	defer response.Body.Close()
	var receipt deviceReceipt
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&receipt); err != nil {
		return fmt.Errorf("device action unconfirmed: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("device action unconfirmed (%d %s), not queued", response.StatusCode, receipt.Code)
	}
	if err := command.confirm(receipt); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(receipt)
}
