package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const cuaSessionHashHexLen = 8 // Source: 8 hex chars (4 bytes) match short snapshot IDs for log readability

var (
	cuaCallToolFn = defaultCuaCallTool

	cuaAppCacheMu      sync.RWMutex
	cuaAppNamesByPID   = map[int]string{}
	cuaAppNamesByWin   = map[int]string{}
	cuaAppNamesBySnap  = map[string]string{}
	cuaSnapshotHeader  = regexp.MustCompile(`snapshot_id["=: ]+(s[0-9a-f]{8})`)
	cuaPIDPrefixQuoted = regexp.MustCompile(`"pid"\s*:\s*(\d+)`)
)

func defaultCuaCallTool(ctx context.Context, tool string, args any) (CuaMCPResult, error) {
	h := GlobalCuaDriverHost()
	if h == nil {
		return CuaMCPResult{}, errors.New("cua-driver host is not running")
	}
	return h.CallTool(ctx, tool, args)
}

type cuaToolSpec struct {
	tapName        string
	cuaName        string
	description    string
	schema         map[string]any
	needsApproval  bool
	opLabel        string
	foregroundOnly bool
	// previewArg names the argument shown on the approval card after opLabel (type_text: the text to
	// type), so the user can see what is about to happen before allowing it (#3061).
	previewArg string
}

var cuaToolSpecs = []cuaToolSpec{
	{
		tapName:       "bothouse_computer_list_apps",
		cuaName:       "list_apps",
		description:   "List running and installed applications (macOS bundle_id/pid/launch_path; Windows name/exe/pid/aumid).",
		needsApproval: false,
		schema: objSchema(map[string]any{
			"session": strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_list_windows",
		cuaName:       "list_windows",
		description:   "List application windows with pid, window_id, bounds, and titles. Filter by app or pid when possible.",
		needsApproval: false,
		schema: objSchema(map[string]any{
			"app":            strProp("App name substring, executable name, or bundle_id."),
			"pid":            intProp("Only windows owned by this process ID."),
			"on_screen_only": boolProp("Only windows visible on screen / current Space."),
			"session":        strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_check_permissions",
		cuaName:       "check_permissions",
		description:   "Check desktop automation and capture permission status for Bothouse without triggering system dialogs (macOS Accessibility/Screen Recording; Windows desktop session status).",
		needsApproval: false,
		schema: objSchema(map[string]any{
			"probe_direct_capture": boolProp("Run direct screen capture probe (macOS ScreenCaptureKit). Defaults to false."),
			"session":              strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_screen_size",
		cuaName:       "get_screen_size",
		description:   "Return logical main display dimensions in points and backing scale factor.",
		needsApproval: false,
		schema:        objSchema(nil),
	},
	{
		tapName:       "bothouse_computer_launch_app",
		cuaName:       "launch_app",
		description:   "Launch an application in the background without bringing it to the foreground. macOS: prefer bundle_id or name. Windows: prefer path (.exe), aumid (UWP/packaged app), name, or urls.",
		needsApproval: true,
		opLabel:       "启动应用",
		schema: objSchema(map[string]any{
			"bundle_id":                        strProp("macOS bundle identifier (e.g. com.apple.calculator) or Windows AppUserModelID."),
			"name":                             strProp("App display name, .app bundle path, or Windows executable name."),
			"path":                             strProp("Windows executable path (e.g. C:\\Windows\\System32\\notepad.exe)."),
			"launch_path":                      strProp("Executable or app launch path."),
			"aumid":                            strProp("Windows UWP/packaged AppUserModelID (e.g. Microsoft.WindowsCalculator_8wekyb3d8bbwe!App)."),
			"start_minimized":                  boolProp("Windows: launch window minimized when true."),
			"urls":                             strArrayProp("Optional file paths or URLs to open."),
			"creates_new_application_instance": boolProp("Launch a separate instance when true."),
			"additional_arguments":             strArrayProp("Extra argv strings."),
			"session":                          strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_get_window_state",
		cuaName:       "get_window_state",
		description:   "Snapshot one window: returns compact accessibility tree (with element_token handles) and screenshot.",
		needsApproval: true,
		opLabel:       "查看窗口",
		schema: objSchema(map[string]any{
			"pid":                        intProp("Target process ID."),
			"window_id":                  intProp("Target window_id (macOS CGWindowID or Windows HWND) from list_windows or launch_app."),
			"query":                      strProp("Case-insensitive substring filter; use a|b for OR."),
			"since":                      strProp("Diff against previous snapshot_id or 'latest'."),
			"max_elements":               intProp("Max accessibility elements to walk (default 250)."),
			"max_depth":                  intProp("Max accessibility tree depth."),
			"tree_format":                enumProp("markdown", "elements", "both"),
			"include_screenshot":         boolProp("Include screenshot (default true)."),
			"include_accessibility_tree": boolProp("Include accessibility tree (macOS AX / Windows UIA, default true)."),
			"screenshot_out_file":        strProp("Write screenshot to this file path instead of base64."),
			"session":                    strProp("Optional session identifier."),
		}, "pid", "window_id"),
	},
	{
		tapName:       "bothouse_computer_zoom",
		cuaName:       "zoom",
		description:   "Capture a cropped high-detail JPEG of a window region (x1,y1)-(x2,y2) in screenshot pixel coordinates.",
		needsApproval: true,
		opLabel:       "局部放大",
		schema: objSchema(map[string]any{
			"pid":       intProp("Optional target process ID."),
			"window_id": intProp("Target window_id."),
			"x1":        numProp("Left edge in screenshot pixels."),
			"y1":        numProp("Top edge in screenshot pixels."),
			"x2":        numProp("Right edge in screenshot pixels."),
			"y2":        numProp("Bottom edge in screenshot pixels."),
			"session":   strProp("Optional session identifier."),
		}, "window_id", "x1", "y1", "x2", "y2"),
	},
	{
		tapName:       "bothouse_computer_verify_state",
		cuaName:       "verify_state",
		description:   "Verify bounded accessibility predicates against a window without stealing focus.",
		needsApproval: true,
		opLabel:       "检查界面状态",
		schema: objSchema(map[string]any{
			"pid":        intProp("Target process ID."),
			"window_id":  intProp("Target window_id."),
			"expect":     arrayProp("Predicates to check against the window.", map[string]any{"type": "object"}),
			"timeout_ms": intProp("Wait budget in ms."),
			"session":    strProp("Optional session identifier."),
		}, "pid", "window_id", "expect"),
	},
	{
		tapName:       "bothouse_computer_run_steps",
		cuaName:       "run_steps",
		description:   "Execute a sequence of background actions (click, type_text, press_key, hotkey, scroll, drag, set_value) and optionally observe changes. foreground_fallback is disabled; if background fails, request explicit foreground approval separately.",
		needsApproval: true,
		opLabel:       "批量操作",
		schema: objSchema(map[string]any{
			"app":           strProp("Default app name or bundle_id."),
			"window":        strProp("Default window title substring."),
			"pid":           intProp("Default target process ID."),
			"window_id":     intProp("Default target window ID."),
			"steps":         arrayProp("Ordered action steps.", map[string]any{"type": "object"}),
			"observe":       map[string]any{"type": "object", "description": "Optional get_window_state observe options after last step."},
			"delay_ms":      intProp("Delay between steps in ms (0-2000)."),
			"delivery_mode": enumProp("background", "foreground"),
			"session":       strProp("Optional session identifier."),
		}, "steps"),
	},
	{
		tapName:       "bothouse_computer_click",
		cuaName:       "click",
		description:   "Click in background via element_token (preferred, no focus/pointer steal) or window-local pixel (x,y).",
		needsApproval: true,
		opLabel:       "点击",
		schema: objSchema(map[string]any{
			"element_token": strProp("Element token <snapshot_id>:<row> from get_window_state."),
			"pid":           intProp("Target pid (required with x,y)."),
			"window_id":     intProp("Target window_id (required with x,y)."),
			"x":             numProp("Window-local screenshot pixel X."),
			"y":             numProp("Window-local screenshot pixel Y."),
			"button":        enumProp("left", "right", "middle"),
			"count":         intProp("Click count (pixel path only)."),
			"action":        strProp("Accessibility action (macOS AX press/show_menu/pick/confirm/cancel/open; Windows UIA invoke)."),
			"modifier":      strArrayProp("Modifier keys (cmd, shift, option/alt, ctrl) for pixel clicks."),
			"from_zoom":     boolProp("Set true when coordinates come from a zoom crop."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_double_click",
		cuaName:       "double_click",
		description:   "Double-click an element_token or window-local (x,y) in background.",
		needsApproval: true,
		opLabel:       "双击",
		schema: objSchema(map[string]any{
			"element_token": strProp("Element token from get_window_state."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"delivery_mode": enumProp("background", "foreground"),
			"session":       strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_right_click",
		cuaName:       "right_click",
		description:   "Right-click an element_token or window-local (x,y) in background.",
		needsApproval: true,
		opLabel:       "右键点击",
		schema: objSchema(map[string]any{
			"element_token": strProp("Element token from get_window_state."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"modifier":      strArrayProp("Modifier keys."),
			"delivery_mode": enumProp("background", "foreground"),
			"session":       strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_type_text",
		cuaName:       "type_text",
		description:   "Insert text via accessibility value/selection (or background key events). Note: some native fields replace existing text instead of appending — re-read with get_window_state when appending.",
		needsApproval: true,
		opLabel:       "输入文字",
		previewArg:    "text",
		schema: objSchema(map[string]any{
			"text":          strProp("Text to insert."),
			"element_token": strProp("Target element_token."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"delay_ms":      intProp("Delay per char in ms for key-event fallback."),
			"literal":       boolProp("Send text literally."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}, "text"),
	},
	{
		tapName:       "bothouse_computer_set_value",
		cuaName:       "set_value",
		description:   "Set an element's accessibility value directly by element_token without moving pointer or focus.",
		needsApproval: true,
		opLabel:       "设置控件值",
		schema: objSchema(map[string]any{
			"element_token": strProp("Target element_token."),
			"value":         strProp("Value to assign."),
			"pid":           intProp("Optional pid."),
			"window_id":     intProp("Optional window_id."),
			"session":       strProp("Optional session identifier."),
		}, "value"),
	},
	{
		tapName:       "bothouse_computer_press_key",
		cuaName:       "press_key",
		description:   "Press one key (e.g. return, escape, tab, space, backspace, up, down) in background.",
		needsApproval: true,
		opLabel:       "按键",
		schema: objSchema(map[string]any{
			"key":           strProp("Key name."),
			"modifiers":     strArrayProp("Optional modifier keys."),
			"element_token": strProp("Target element_token."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}, "key"),
	},
	{
		tapName:       "bothouse_computer_hotkey",
		cuaName:       "hotkey",
		description:   "Send a key combination (e.g. [\"cmd\", \"s\"] on macOS, [\"ctrl\", \"s\"] on Windows) in background. Prefer invoke_menu or clicking UIA menu items when possible. Windows note: background hotkey on classic Win32 controls may type characters instead of triggering menu shortcuts; use UIA click or request explicit foreground approval if needed.",
		needsApproval: true,
		opLabel:       "快捷键",
		schema: objSchema(map[string]any{
			"keys":          strArrayProp("Modifier(s) plus one key, e.g. [\"cmd\", \"c\"] or [\"ctrl\", \"c\"]."),
			"element_token": strProp("Optional element_token."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}, "keys"),
	},
	{
		tapName:       "bothouse_computer_scroll",
		cuaName:       "scroll",
		description:   "Scroll an element or window-local coordinates in background.",
		needsApproval: true,
		opLabel:       "滚动",
		schema: objSchema(map[string]any{
			"direction":     enumProp("up", "down", "left", "right"),
			"amount":        intProp("Notches/lines (1-50, default 3)."),
			"by":            enumProp("line", "page"),
			"element_token": strProp("Target element_token."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"x":             numProp("Window-local X."),
			"y":             numProp("Window-local Y."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}, "direction"),
	},
	{
		tapName:       "bothouse_computer_drag",
		cuaName:       "drag",
		description:   "Drag from (from_x, from_y) to (to_x, to_y) in window-local screenshot pixels.",
		needsApproval: true,
		opLabel:       "拖拽",
		schema: objSchema(map[string]any{
			"from_x":        numProp("Start X."),
			"from_y":        numProp("Start Y."),
			"to_x":          numProp("End X."),
			"to_y":          numProp("End Y."),
			"pid":           intProp("Target pid."),
			"window_id":     intProp("Target window_id."),
			"button":        enumProp("left", "right", "middle"),
			"duration_ms":   intProp("Drag duration in ms."),
			"from_zoom":     boolProp("Translate from zoom coordinates."),
			"delivery_mode": enumProp("background", "foreground"),
			"scope":         enumProp("window", "desktop"),
			"session":       strProp("Optional session identifier."),
		}, "from_x", "from_y", "to_x", "to_y"),
	},
	{
		tapName:       "bothouse_computer_move_cursor",
		cuaName:       "move_cursor",
		description:   "Move the agent cursor (default scope: window) to (x, y) without moving the user's pointer.",
		needsApproval: true,
		opLabel:       "移动指针",
		schema: objSchema(map[string]any{
			"x":             numProp("Target X."),
			"y":             numProp("Target Y."),
			"scope":         enumProp("window", "desktop"),
			"delivery_mode": enumProp("background", "foreground"),
			"session":       strProp("Optional session identifier."),
		}, "x", "y"),
	},
	{
		tapName:       "bothouse_computer_invoke_menu",
		cuaName:       "invoke_menu",
		description:   "Invoke a native application menu item by path (e.g. [\"File\", \"New\"]) through accessibility APIs. Windows note: classic Win32 menus may refuse in background when the target window cannot be activated; click UIA menu items via element_token or request explicit foreground approval if needed.",
		needsApproval: true,
		opLabel:       "调用菜单",
		schema: objSchema(map[string]any{
			"pid":           intProp("Target process ID."),
			"window_id":     intProp("Target window_id."),
			"path":          strArrayProp("Menu item labels from top-level menu to item."),
			"delivery_mode": enumProp("background", "foreground"),
			"session":       strProp("Optional session identifier."),
		}, "pid", "window_id", "path"),
	},
	{
		tapName:       "bothouse_computer_set_window_frame",
		cuaName:       "set_window_frame",
		description:   "Move and resize an app window cleanly without dragging.",
		needsApproval: true,
		opLabel:       "调整窗口位置大小",
		schema: objSchema(map[string]any{
			"pid":       intProp("Target pid."),
			"window_id": intProp("Target window_id."),
			"x":         numProp("New left edge."),
			"y":         numProp("New top edge."),
			"width":     numProp("New width."),
			"height":    numProp("New height."),
			"session":   strProp("Optional session identifier."),
		}, "pid", "window_id", "x", "y", "width", "height"),
	},
	{
		tapName:        "bothouse_computer_bring_to_front",
		cuaName:        "bring_to_front",
		description:    "Explicitly bring an app or window to the foreground (steals active focus; requires explicit user approval).",
		needsApproval:  true,
		foregroundOnly: true,
		opLabel:        "切到前台",
		schema: objSchema(map[string]any{
			"pid":       intProp("Target process ID."),
			"window_id": intProp("Optional window_id (macOS CGWindowID or Windows HWND)."),
			"session":   strProp("Optional session identifier."),
		}, "pid"),
	},
	{
		tapName:        "bothouse_computer_get_desktop_state",
		cuaName:        "get_desktop_state",
		description:    "Capture the full display (all visible windows; requires explicit user approval).",
		needsApproval:  true,
		foregroundOnly: true,
		opLabel:        "全屏截图",
		schema: objSchema(map[string]any{
			"session": strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_clipboard_read",
		cuaName:       "clipboard_read",
		description:   "Read available clipboard types and optionally plain text.",
		needsApproval: true,
		opLabel:       "读取剪贴板",
		schema: objSchema(map[string]any{
			"include_text": boolProp("Include plain text content."),
			"session":      strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_clipboard_write",
		cuaName:       "clipboard_write",
		description:   "Write plain text, an image path, or a file URL to the system clipboard.",
		needsApproval: true,
		opLabel:       "写入剪贴板",
		schema: objSchema(map[string]any{
			"text":       strProp("Plain text."),
			"image_path": strProp("Absolute local image path."),
			"file_path":  strProp("Absolute local file path."),
			"session":    strProp("Optional session identifier."),
		}),
	},
	{
		tapName:       "bothouse_computer_kill_app",
		cuaName:       "kill_app",
		description:   "Force-terminate a process by pid when cooperative quit cannot close it.",
		needsApproval: true,
		opLabel:       "关闭应用",
		schema: objSchema(map[string]any{
			"pid":     intProp("Target process ID."),
			"session": strProp("Optional session identifier."),
		}, "pid"),
	},
}

func init() {
	for _, spec := range cuaToolSpecs {
		s := spec
		tool := TapTool{
			Name:        s.tapName,
			Description: s.description,
			InputSchema: s.schema,
			DesktopOnly: true,
			ExcludeCLIs: []string{"codex"},
			Enabled:     ComputerUseEnabled, // off until `bothouse computer install` (#2989)
			HandleContent: func(ctx context.Context, call TapCall) ([]TapContent, error) {
				return runCuaTapTool(ctx, s, call)
			},
		}
		if s.needsApproval {
			tool.Approval = func(args json.RawMessage) (string, bool) {
				return cuaApprovalText(s, args), true
			}
			tool.AlwaysAsk = func(args json.RawMessage) bool {
				return cuaRequiresForegroundApproval(s, args)
			}
		}
		RegisterTapTool(tool)
	}
}

func runCuaTapTool(ctx context.Context, spec cuaToolSpec, call TapCall) ([]TapContent, error) {
	parsed, err := prepareCuaArgs(spec, call.Args, call.Caller.SessionKey)
	if err != nil {
		return nil, err
	}
	if err := cuaCheckPermissions(ctx, spec.cuaName, parsed); err != nil {
		return nil, err // #3061: a missing grant is said with where to turn it on, not an empty result
	}
	res, err := cuaCallToolFn(ctx, spec.cuaName, parsed)
	if err != nil {
		return nil, err
	}
	updateCuaAppCache(parsed, res)
	if res.IsError {
		msg := strings.TrimSpace(res.Text)
		if msg == "" {
			msg = spec.cuaName + " failed"
		}
		if cuaIsBackgroundUnavailable(msg) {
			msg += "\nBackground input is unavailable for this target; do not auto-retry in foreground. Ask the user by calling explicitly with delivery_mode=\"foreground\"."
		}
		return nil, errors.New(msg)
	}
	if spec.cuaName == "check_permissions" && cuaPermissionGate {
		if note := cuaPermissionNote(res.Text); note != "" {
			return []TapContent{{Type: "text", Text: note + "\n\n" + strings.TrimSpace(res.Text)}}, nil
		}
	}
	if len(res.Content) == 0 {
		return []TapContent{{Type: "text", Text: res.Text}}, nil
	}
	return res.Content, nil
}

func prepareCuaArgs(spec cuaToolSpec, raw json.RawMessage, sessionKey string) (map[string]any, error) {
	args := map[string]any{}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if spec.cuaName == "run_steps" {
		if ff, _ := args["foreground_fallback"].(bool); ff {
			return nil, errors.New("foreground_fallback is disabled; if background execution is unavailable, retry explicitly with delivery_mode=\"foreground\" for user approval")
		}
		args["foreground_fallback"] = false
	}
	if spec.cuaName == "check_permissions" {
		args["prompt"] = false
		if _, ok := args["probe_direct_capture"]; !ok {
			args["probe_direct_capture"] = false
		}
	}
	if spec.cuaName == "move_cursor" {
		if _, ok := args["scope"]; !ok {
			args["scope"] = "window"
		}
	}
	if _, ok := args["session"]; !ok && strings.TrimSpace(sessionKey) != "" {
		sum := sha256.Sum256([]byte(sessionKey))
		args["session"] = "bh-" + hex.EncodeToString(sum[:])[:cuaSessionHashHexLen]
	}
	return args, nil
}

func cuaArgsRequestForeground(raw json.RawMessage) bool {
	var args map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &args) != nil {
		return false
	}
	return cuaMapRequestsForeground(args)
}

func cuaMapRequestsForeground(m map[string]any) bool {
	if m == nil {
		return false
	}
	if dm, _ := m["delivery_mode"].(string); strings.EqualFold(strings.TrimSpace(dm), "foreground") {
		return true
	}
	if sc, _ := m["scope"].(string); strings.EqualFold(strings.TrimSpace(sc), "desktop") {
		return true
	}
	if ff, _ := m["foreground_fallback"].(bool); ff {
		return true
	}
	if steps, ok := m["steps"].([]any); ok {
		for _, item := range steps {
			stepMap, _ := item.(map[string]any)
			if cuaMapRequestsForeground(stepMap) {
				return true
			}
			for _, v := range stepMap {
				if sub, ok := v.(map[string]any); ok && cuaMapRequestsForeground(sub) {
					return true
				}
			}
		}
	}
	return false
}

func cuaRequiresForegroundApproval(spec cuaToolSpec, raw json.RawMessage) bool {
	return spec.foregroundOnly || cuaArgsRequestForeground(raw) || (desktopOS == "windows" && spec.cuaName == "invoke_menu")
}

func cuaApprovalText(spec cuaToolSpec, raw json.RawMessage) string {
	app := cuaResolveAppName(raw)
	prefix := "操作电脑："
	if cuaRequiresForegroundApproval(spec, raw) {
		prefix = "操作电脑（前台控制）："
	}
	if spec.opLabel != "" {
		if preview := cuaApprovalPreview(spec, raw); preview != "" {
			return fmt.Sprintf("%s%s（%s：%s）", prefix, app, spec.opLabel, preview)
		}
		return fmt.Sprintf("%s%s（%s）", prefix, app, spec.opLabel)
	}
	return prefix + app
}

// cuaApprovalPreviewMax: the approval card shows at most this many characters of the previewed argument.
const cuaApprovalPreviewMax = 200

// cuaApprovalPreview quotes the spec's previewArg for the approval card (#3061: the type_text card said only
// 「输入文字」, so the user could not tell what was about to be typed). The card takes one line: line breaks
// show as ⏎, and a long text is cut at cuaApprovalPreviewMax characters with its full length said.
func cuaApprovalPreview(spec cuaToolSpec, raw json.RawMessage) string {
	if spec.previewArg == "" || len(raw) == 0 {
		return ""
	}
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	text, _ := args[spec.previewArg].(string)
	if text == "" {
		return ""
	}
	text = strings.NewReplacer("\r\n", "⏎", "\n", "⏎", "\r", "⏎").Replace(text)
	runes := []rune(text)
	if len(runes) <= cuaApprovalPreviewMax {
		return "「" + text + "」"
	}
	return fmt.Sprintf("「%s…」（共 %d 字）", string(runes[:cuaApprovalPreviewMax]), len(runes))
}

func cuaResolveAppName(raw json.RawMessage) string {
	var args map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &args)
	}
	if name := cuaFindAppInMap(args); name != "" {
		return name
	}
	return "当前桌面"
}

func cuaFindAppInMap(m map[string]any) string {
	cuaAppCacheMu.RLock()
	defer cuaAppCacheMu.RUnlock()
	if name := cuaFindAppInMapUnlocked(m); name != "" {
		return name
	}
	if pid, ok := intFromAny(m["pid"]); ok && pid > 0 {
		return fmt.Sprintf("PID %d", pid)
	}
	return ""
}

func cuaDisplayAppName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.LastIndexAny(s, `/\`); i >= 0 && i+1 < len(s) {
		return s[i+1:]
	}
	return s
}

func firstStringKey(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, _ := m[key].(string); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstCuaAppName(m map[string]any) string {
	return cuaDisplayAppName(firstStringKey(m, "app", "name", "bundle_id", "aumid", "launch_path", "path"))
}

func recordPIDWin(m map[string]any, appName string) {
	if appName == "" {
		return
	}
	if pid, ok := intFromAny(m["pid"]); ok && pid > 0 {
		cuaAppNamesByPID[pid] = appName
	}
	if wid, ok := intFromAny(m["window_id"]); ok && wid > 0 {
		cuaAppNamesByWin[wid] = appName
	}
}

func cuaFindAppInMapUnlocked(m map[string]any) string {
	if m == nil {
		return ""
	}
	if name := firstCuaAppName(m); name != "" {
		return name
	}
	if tok, _ := m["element_token"].(string); tok != "" {
		if snap, _, ok := strings.Cut(tok, ":"); ok {
			if name := cuaAppNamesBySnap[snap]; name != "" {
				return name
			}
		}
	}
	if pid, ok := intFromAny(m["pid"]); ok && pid > 0 {
		if name := cuaAppNamesByPID[pid]; name != "" {
			return name
		}
	}
	if wid, ok := intFromAny(m["window_id"]); ok && wid > 0 {
		if name := cuaAppNamesByWin[wid]; name != "" {
			return name
		}
	}
	if steps, ok := m["steps"].([]any); ok {
		for _, item := range steps {
			stepMap, _ := item.(map[string]any)
			if name := cuaFindAppInMapUnlocked(stepMap); name != "" {
				return name
			}
			for _, v := range stepMap {
				if sub, ok := v.(map[string]any); ok {
					if name := cuaFindAppInMapUnlocked(sub); name != "" {
						return name
					}
				}
			}
		}
	}
	return ""
}

func updateCuaAppCache(args map[string]any, res CuaMCPResult) {
	cuaAppCacheMu.Lock()
	defer cuaAppCacheMu.Unlock()

	if res.StructuredContent != nil {
		cacheAppsFromStructured(res.StructuredContent)
	}
	reqApp := firstCuaAppName(args)
	if reqApp == "" {
		if pid, ok := intFromAny(args["pid"]); ok && pid > 0 {
			reqApp = cuaAppNamesByPID[pid]
		}
	}
	if reqApp != "" {
		recordPIDWin(args, reqApp)
		if m := cuaSnapshotHeader.FindStringSubmatch(res.Text); len(m) == 2 {
			cuaAppNamesBySnap[m[1]] = reqApp
		}
		if m := cuaPIDPrefixQuoted.FindStringSubmatch(res.Text); len(m) == 2 {
			if pid, err := strconv.Atoi(m[1]); err == nil && pid > 0 {
				cuaAppNamesByPID[pid] = reqApp
			}
		}
	}
}

func cacheAppsFromStructured(sc map[string]any) {
	appName := firstStringKey(sc, "app_name", "name")
	pid, _ := intFromAny(sc["pid"])
	recordPIDWin(sc, appName)
	if snap, _ := sc["snapshot_id"].(string); snap != "" && (appName != "" || pid > 0) {
		if appName != "" {
			cuaAppNamesBySnap[snap] = appName
		} else if cached := cuaAppNamesByPID[pid]; cached != "" {
			cuaAppNamesBySnap[snap] = cached
		}
	}
	for _, listKey := range []string{"windows", "apps"} {
		items, ok := sc[listKey].([]any)
		if !ok {
			continue
		}
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				recordPIDWin(m, firstStringKey(m, "app_name", "app", "name"))
			}
		}
	}
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

func cuaIsBackgroundUnavailable(msg string) bool {
	lower := strings.ToLower(msg)
	for _, sub := range []string{
		"background_unavailable",
		"select_menu_would_raise_window",
		"requires foreground",
		"ignores background",
		"background input is disabled",
		"could not be activated",
	} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func objSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	m := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func strArrayProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"description": desc,
	}
}

func arrayProp(desc string, items map[string]any) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       items,
		"description": desc,
	}
}

func enumProp(vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals}
}
