package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const cuaPermsNoneText = "❌ Accessibility: NOT granted.\n❌ Screen Recording: NOT granted.\nℹ️  Embedded mode: status reflects the HOST app's TCC grant. If a permission is missing, the host must request it — the driver will not prompt."

func stubCuaPermissions(t *testing.T, permText string) *[]string {
	t.Helper()
	enableComputerUseForTest(t)
	oldCall, oldGate := cuaCallToolFn, cuaPermissionGate
	cuaPermissionGate = true
	cuaPermMu.Lock()
	cuaPermGrantedAt = time.Time{}
	cuaPermMu.Unlock()
	var calls []string
	cuaCallToolFn = func(_ context.Context, tool string, _ any) (CuaMCPResult, error) {
		calls = append(calls, tool)
		if tool == "check_permissions" {
			return CuaMCPResult{Text: permText}, nil
		}
		return CuaMCPResult{Text: "window_id=1 pid=2 elements=0"}, nil
	}
	t.Cleanup(func() {
		cuaCallToolFn, cuaPermissionGate = oldCall, oldGate
		cuaPermMu.Lock()
		cuaPermGrantedAt = time.Time{}
		cuaPermMu.Unlock()
	})
	return &calls
}

func runCuaForTest(t *testing.T, name, args string) ([]TapContent, error) {
	t.Helper()
	for _, s := range cuaToolSpecs {
		if s.cuaName == name {
			return runCuaTapTool(context.Background(), s, TapCall{Args: json.RawMessage(args)})
		}
	}
	t.Fatalf("no spec %s", name)
	return nil, nil
}

// #3061: no grants → get_window_state is refused with where to grant them, and the driver is not called.
func TestCuaMissingPermissionsRefuseWithGuidance(t *testing.T) {
	calls := stubCuaPermissions(t, cuaPermsNoneText)
	_, err := runCuaForTest(t, "get_window_state", `{"pid":2,"window_id":1}`)
	if err == nil {
		t.Fatal("get_window_state without grants must fail, not return 0 elements")
	}
	for _, want := range []string{"辅助功能", "屏幕录制", "系统设置 › 隐私与安全性 › 辅助功能", "系统设置 › 隐私与安全性 › 屏幕录制", "Bothouse"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
	if strings.Join(*calls, ",") != "check_permissions" {
		t.Fatalf("driver calls = %v, want only the check", *calls)
	}
	if _, err := runCuaForTest(t, "type_text", `{"pid":2,"text":"x"}`); err == nil || strings.Contains(err.Error(), "屏幕录制") {
		t.Fatalf("type_text needs only Accessibility: %v", err)
	}
	if _, err := runCuaForTest(t, "list_apps", `{}`); err != nil {
		t.Fatalf("list_apps needs no grant: %v", err)
	}
}

// Only Screen Recording missing: AX tools run; a screenshot is refused; include_screenshot:false runs.
func TestCuaScreenRecordingOnlyMissing(t *testing.T) {
	stubCuaPermissions(t, "✅ Accessibility: granted.\n❌ Screen Recording: NOT granted.")
	if _, err := runCuaForTest(t, "click", `{"pid":2,"x":1,"y":1}`); err != nil {
		t.Fatalf("click with Accessibility: %v", err)
	}
	if _, err := runCuaForTest(t, "zoom", `{"pid":2}`); err == nil || !strings.Contains(err.Error(), "屏幕录制") || strings.Contains(err.Error(), "辅助功能」") {
		t.Fatalf("zoom without Screen Recording: %v", err)
	}
	_, err := runCuaForTest(t, "get_window_state", `{"pid":2,"window_id":1}`)
	if err == nil || !strings.Contains(err.Error(), "include_screenshot:false") {
		t.Fatalf("get_window_state with a screenshot: %v", err)
	}
	if _, err := runCuaForTest(t, "get_window_state", `{"pid":2,"window_id":1,"include_screenshot":false}`); err != nil {
		t.Fatalf("AX-only snapshot: %v", err)
	}
}

// Granted, or an answer the bridge cannot read: calls go ahead; a granted answer is reused for a while.
func TestCuaPermissionsGrantedOrUnknownGoAhead(t *testing.T) {
	calls := stubCuaPermissions(t, "✅ Accessibility: granted.\n✅ Screen Recording: granted.")
	for i := 0; i < 2; i++ {
		if _, err := runCuaForTest(t, "get_window_state", `{"pid":2,"window_id":1}`); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(*calls, ",") != "check_permissions,get_window_state,get_window_state" {
		t.Fatalf("granted answer not reused: %v", *calls)
	}
	stubCuaPermissions(t, "some other driver output")
	if _, err := runCuaForTest(t, "click", `{"pid":2}`); err != nil {
		t.Fatalf("unknown answer must not block: %v", err)
	}
}

// check_permissions itself says where to grant a missing permission, in Chinese, above the driver's text.
func TestCuaCheckPermissionsAddsGuidance(t *testing.T) {
	stubCuaPermissions(t, cuaPermsNoneText)
	out, err := runCuaForTest(t, "check_permissions", `{}`)
	if err != nil || len(out) != 1 {
		t.Fatalf("check_permissions = %v, %v", out, err)
	}
	if !strings.HasPrefix(out[0].Text, "电脑工具没有执行") && !strings.Contains(out[0].Text, "系统设置 › 隐私与安全性") {
		t.Fatalf("no guidance: %q", out[0].Text)
	}
	if !strings.Contains(out[0].Text, "NOT granted") {
		t.Fatalf("the driver's own answer is kept: %q", out[0].Text)
	}
}
