package core

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"time"
)

// macOS permissions the computer tools need (#3061). cua-driver runs embedded with --no-permissions-gate
// (cua_driver.go): it never prompts, and without a grant it did not fail either — get_window_state came back
// with 0 elements and no screenshot, and the user was never told where to turn the permission on. Before a
// tool that needs a grant runs, the bridge asks the driver (check_permissions, no prompt) and refuses with
// the place to grant it.
type cuaPerm uint8

const (
	cuaPermAX     cuaPerm = 1 << iota // Accessibility: read the AX tree, send input
	cuaPermScreen                     // Screen Recording: screenshots
)

// cuaPermissionGate: only the macOS driver has TCC grants (Windows has its own host, #3205).
var cuaPermissionGate = runtime.GOOS == "darwin"

// cuaPermGrantedFor: how long a "both granted" answer is trusted before asking the driver again. A missing
// grant is never cached, so a permission turned on in System Settings is seen by the next call.
const cuaPermGrantedFor = time.Minute

var (
	cuaPermMu        sync.Mutex
	cuaPermGrantedAt time.Time
)

// cuaAXTools read the accessibility tree or send input through it.
var cuaAXTools = map[string]bool{
	"get_window_state": true, "verify_state": true, "run_steps": true,
	"click": true, "double_click": true, "right_click": true, "type_text": true, "set_value": true,
	"press_key": true, "hotkey": true, "scroll": true, "drag": true, "invoke_menu": true, "set_window_frame": true,
}

// cuaPermsNeeded: the grants this call needs. get_window_state takes a screenshot unless asked not to.
func cuaPermsNeeded(tool string, args map[string]any) cuaPerm {
	var need cuaPerm
	if cuaAXTools[tool] {
		need |= cuaPermAX
	}
	switch tool {
	case "zoom", "get_desktop_state":
		need |= cuaPermScreen
	case "get_window_state":
		if shot, ok := args["include_screenshot"].(bool); !ok || shot {
			need |= cuaPermScreen
		}
	}
	return need
}

// parseCuaPermissions reads check_permissions' text ("❌ Accessibility: NOT granted." / "✅ … granted.").
// known is false when a line is missing (another driver version): the call then goes ahead as before.
func parseCuaPermissions(text string) (missing cuaPerm, known bool) {
	var seenAX, seenScreen bool
	for _, line := range strings.Split(text, "\n") {
		l := strings.ToLower(line)
		var p cuaPerm
		switch {
		case strings.Contains(l, "accessibility:"):
			p, seenAX = cuaPermAX, true
		case strings.Contains(l, "screen recording:"):
			p, seenScreen = cuaPermScreen, true
		default:
			continue
		}
		if strings.Contains(l, "not granted") || strings.Contains(l, "denied") {
			missing |= p
		}
	}
	return missing, seenAX && seenScreen
}

// cuaMissingPermissions asks the driver which grants are missing (no prompt). An error or an answer it cannot
// read lets the call go ahead: the gate only stops calls it knows would come back empty.
func cuaMissingPermissions(ctx context.Context) cuaPerm {
	cuaPermMu.Lock()
	fresh := !cuaPermGrantedAt.IsZero() && time.Since(cuaPermGrantedAt) < cuaPermGrantedFor
	cuaPermMu.Unlock()
	if fresh {
		return 0
	}
	res, err := cuaCallToolFn(ctx, "check_permissions", map[string]any{"prompt": false, "probe_direct_capture": false})
	if err != nil || res.IsError {
		slog.Debug("computer use: permission check failed, going ahead", "error", err, "text", res.Text)
		return 0
	}
	missing, known := parseCuaPermissions(res.Text)
	if !known {
		slog.Debug("computer use: permission check answer not understood, going ahead", "text", res.Text)
		return 0
	}
	if missing == 0 {
		cuaPermMu.Lock()
		cuaPermGrantedAt = time.Now()
		cuaPermMu.Unlock()
	}
	return missing
}

// cuaCheckPermissions refuses a call that needs a grant the host app does not have.
func cuaCheckPermissions(ctx context.Context, tool string, args map[string]any) error {
	if !cuaPermissionGate {
		return nil
	}
	need := cuaPermsNeeded(tool, args)
	if need == 0 {
		return nil
	}
	missing := cuaMissingPermissions(ctx) & need
	if missing == 0 {
		return nil
	}
	msg := cuaPermissionHelp(missing)
	if tool == "get_window_state" && missing == cuaPermScreen {
		msg += "\n只读控件、不要截图时，可以带 include_screenshot:false 再调一次（这只要辅助功能）。"
	}
	return fmt.Errorf("%s", msg)
}

// cuaPermissionHelp: what is missing and where the user turns it on (Chinese first: the user reads it).
func cuaPermissionHelp(missing cuaPerm) string {
	var names, places, en []string
	if missing&cuaPermAX != 0 {
		names = append(names, "辅助功能")
		places = append(places, "「系统设置 › 隐私与安全性 › 辅助功能」")
		en = append(en, "Accessibility")
	}
	if missing&cuaPermScreen != 0 {
		names = append(names, "屏幕录制")
		places = append(places, "「系统设置 › 隐私与安全性 › 屏幕录制」（新版 macOS 叫「录屏与系统录音」）")
		en = append(en, "Screen Recording")
	}
	return fmt.Sprintf("电脑工具没有执行：Bothouse 还没有 macOS 的%s权限。\n"+
		"请在 %s 里打开 Bothouse（列表里没有就点 + 添加 /Applications/Bothouse.app）。"+
		"打开后仍不生效，就从菜单栏托盘退出 Bothouse 再重新打开。\n"+
		"请把这段原样告诉用户，等用户打开后再试；不要换别的电脑工具重试。\n"+
		"(Computer use needs the macOS %s permission for Bothouse: System Settings › Privacy & Security.)",
		strings.Join(names, "和"), strings.Join(places, "和"), strings.Join(en, " and "))
}

// cuaPermissionNote: check_permissions' own answer gets the same guidance when a grant is missing (before it
// said only "NOT granted … the driver will not prompt", in English).
func cuaPermissionNote(text string) string {
	missing, known := parseCuaPermissions(text)
	if !known || missing == 0 {
		return ""
	}
	return cuaPermissionHelp(missing)
}
