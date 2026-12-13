package core

// bothouse_computer (#3205 C): the bridge's computer-use tool for CLIs without their own. It
// forwards each call to the resident cua-driver (computer_driver.go).
//
//   - Listed only on the macOS desktop app with the driver installed (computerAvailable), and
//     not to Codex, which has computer use built in (NativeIn).
//   - Approval: the first action on an app in a session shows the permission card naming the
//     app, also in an approve-all permission mode (TapInsistOverMode); "allow all for this
//     session" answers it. Bringing a window to the front always asks again
//     (TapInsistAlways): the driver works in the background and never fronts a window by itself.
//   - Every call is logged by /tap with the project and channel. The driver runs one action at a
//     time; the bridge keeps no queue.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ComputerTool is the computer-use tool's name.
const ComputerTool = "bothouse_computer"

type computerActionKind int

const (
	computerRead    computerActionKind = iota // lists, no app content: no card
	computerApp                               // reads or acts on one app: card per app
	computerFronted                           // brings an app to the front: card every time
)

// computerActions are the driver tools the bridge passes on. Browser tools are the built-in
// browser's (#3206); clipboard, scripts, kill, virtual displays, config and updates are left out.
var computerActions = map[string]computerActionKind{
	"check_permissions":   computerRead,
	"list_apps":           computerRead,
	"list_windows":        computerRead,
	"get_screen_size":     computerRead,
	"get_cursor_position": computerRead,
	"get_window_state":    computerApp,
	"zoom":                computerApp,
	"verify_state":        computerApp,
	"launch_app":          computerApp,
	"click":               computerApp,
	"double_click":        computerApp,
	"right_click":         computerApp,
	"drag":                computerApp,
	"scroll":              computerApp,
	"type_text":           computerApp,
	"set_value":           computerApp,
	"press_key":           computerApp,
	"hotkey":              computerApp,
	"invoke_menu":         computerApp,
	"bring_to_front":      computerFronted,
}

type computerCall struct {
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args"`
}

type computerTarget struct {
	Pid          int    `json:"pid"`
	Name         string `json:"name"`
	BundleID     string `json:"bundle_id"`
	DeliveryMode string `json:"delivery_mode"`
	Scope        string `json:"scope"`
}

// computerAllowed remembers, per session, the apps the user allowed (session key + "\x00" + app).
var computerAllowed sync.Map

func init() {
	actions := make([]string, 0, len(computerActions))
	for a := range computerActions {
		actions = append(actions, a)
	}
	sort.Strings(actions)
	RegisterTapTool(TapTool{
		Name: ComputerTool,
		Description: "Operate apps on the user's Mac in the background through cua-driver, without taking the user's mouse or keyboard. " +
			"`action` is a cua-driver tool, `args` its arguments (same schema as cua-driver). Start with list_apps / list_windows, " +
			"then get_window_state {pid, window_id} for element tokens, then act with element_token. Always pass `pid` when acting on an app. " +
			"The user approves each app the first time. Work in the background: delivery_mode \"foreground\", scope \"desktop\" " +
			"and bring_to_front take the user's screen and ask the user again every time; use them only when the background route was refused. " +
			"Screenshots are saved as PNG files and their paths returned.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": actions, "description": "cua-driver tool to run."},
				"args":   map[string]any{"type": "object", "description": "Arguments for that tool, e.g. {\"pid\": 123, \"element_token\": \"s0000002a:4\"}."},
			},
			"required": []string{"action"},
		},
		Enabled:  computerAvailable,
		NativeIn: []string{"codex"},
		Ask:      computerAsk,
		Handle:   computerHandle,
	})
}

func parseComputerCall(raw json.RawMessage) (computerCall, computerActionKind, computerTarget, error) {
	var c computerCall
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, 0, computerTarget{}, fmt.Errorf("invalid arguments: %w", err)
	}
	kind, ok := computerActions[c.Action]
	if !ok {
		return c, 0, computerTarget{}, fmt.Errorf("unknown action %q", c.Action)
	}
	var t computerTarget
	if len(c.Args) > 0 && string(c.Args) != "null" {
		if err := json.Unmarshal(c.Args, &t); err != nil {
			return c, 0, t, fmt.Errorf("args must be an object: %w", err)
		}
	}
	if kind == computerApp && (strings.EqualFold(t.DeliveryMode, "foreground") || strings.EqualFold(t.Scope, "desktop")) {
		kind = computerFronted
	}
	if kind != computerRead && c.Action != "launch_app" && t.Pid <= 0 {
		return c, kind, t, errors.New("pass the target app's pid in args (from list_apps or list_windows)")
	}
	if c.Action == "launch_app" && t.Name == "" && t.BundleID == "" {
		return c, kind, t, errors.New("launch_app needs name or bundle_id")
	}
	return c, kind, t, nil
}

// computerAppName names the target app for the card: launch_app's name or bundle id, or the
// running app with that pid (list_apps). Falls back to the pid.
var computerAppName = func(ctx context.Context, t computerTarget) string {
	if t.Name != "" {
		return t.Name
	}
	if t.BundleID != "" {
		return t.BundleID
	}
	out, err := callComputerDriver(ctx, "list_apps", nil)
	if err == nil {
		var res struct {
			Apps []struct {
				Name     string `json:"name"`
				BundleID string `json:"bundle_id"`
				Pid      int    `json:"pid"`
			} `json:"apps"`
		}
		if json.Unmarshal([]byte(out), &res) == nil {
			for _, a := range res.Apps {
				if a.Pid == t.Pid && a.Pid > 0 {
					if a.Name != "" {
						return a.Name
					}
					return a.BundleID
				}
			}
		}
	}
	return fmt.Sprintf("pid %d", t.Pid)
}

func computerAllowKey(sessionKey, app string) string { return sessionKey + "\x00" + app }

func computerAsk(call TapCall) (string, bool, TapInsist) {
	c, kind, t, err := parseComputerCall(call.Args)
	if err != nil || kind == computerRead {
		return "", false, TapInsistNone // a bad call fails in Handle without a card
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app := computerAppName(ctx, t)
	if kind == computerFronted {
		return fmt.Sprintf("Computer use: bring %q to the front and take over the screen (%s). The background route was not enough.", app, c.Action),
			true, TapInsistAlways
	}
	if _, ok := computerAllowed.Load(computerAllowKey(call.Caller.SessionKey, app)); ok {
		return "", false, TapInsistNone
	}
	return fmt.Sprintf("Computer use: operate %q in the background (%s), without taking your mouse or keyboard.", app, c.Action),
		true, TapInsistOverMode
}

func computerHandle(ctx context.Context, call TapCall) (string, error) {
	if !computerAvailable() {
		return "", errComputerNeedsDesktop
	}
	c, kind, t, err := parseComputerCall(call.Args)
	if err != nil {
		return "", err
	}
	if kind != computerRead {
		// Handle runs only after the user allowed it (or it was allowed before in this session).
		computerAllowed.Store(computerAllowKey(call.Caller.SessionKey, computerAppName(ctx, t)), true)
	}
	out, err := callComputerDriver(ctx, c.Action, c.Args)
	if err != nil {
		msg := computerSaveImages(err.Error())
		if strings.Contains(msg, "foreground") && kind != computerFronted {
			msg += "\n\n(bridge) The driver did not do this in the background. The bridge does not retry in the foreground on its own: " +
				"if it is needed, call again with delivery_mode \"foreground\" and the user is asked first."
		}
		return "", errors.New(msg)
	}
	return computerSaveImages(out), nil
}

// computerSaveImages replaces base64 image fields in the driver's JSON answer with the path of a
// PNG/JPEG file, so the CLI gets text it can read and opens the image as a file.
func computerSaveImages(out string) string {
	var doc map[string]any
	if json.Unmarshal([]byte(out), &doc) != nil {
		return out
	}
	computerHost.mu.Lock()
	dataDir := computerHost.dataDir
	computerHost.mu.Unlock()
	changed := false
	for k, v := range doc {
		s, ok := v.(string)
		if !ok || !strings.HasSuffix(k, "_b64") || len(s) < 64 {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			continue
		}
		ext := ".png"
		if mt, _ := doc["screenshot_mime_type"].(string); strings.Contains(mt, "jpeg") {
			ext = ".jpg"
		}
		dir := filepath.Join(ComputerDriverRoot(dataDir), "shots")
		if os.MkdirAll(dir, 0o700) != nil {
			continue
		}
		p := filepath.Join(dir, fmt.Sprintf("%d%s", time.Now().UnixNano(), ext))
		if os.WriteFile(p, data, 0o600) != nil {
			continue
		}
		delete(doc, k)
		doc[strings.TrimSuffix(k, "_b64")+"_file"] = p
		changed = true
	}
	if !changed {
		return out
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return out
	}
	return string(b)
}
