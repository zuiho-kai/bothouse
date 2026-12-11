package cursor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWindowsCmdLineUTF16Len_OversizeChinese(t *testing.T) {
	exe := `C:\Users\20106\AppData\Local\Temp\cursor-agent-direct.exe`
	extra := strings.Repeat("验", 33000)
	args := []string{extra, "--print", "--output-format", "stream-json", "--force", "--workspace", `C:\work`, "--", "hi"}
	n := windowsCmdLineUTF16Len(exe, args)
	if n <= windowsCreateProcessLimit {
		t.Fatalf("estimated UTF-16 units = %d, want > %d", n, windowsCreateProcessLimit)
	}
}

func TestWindowsCmdLineUTF16Len_ShortFits(t *testing.T) {
	exe := "agent"
	args := []string{"--print", "--output-format", "stream-json", "--force", "--workspace", "/tmp/w", "--", "短中文\n第二行"}
	n := windowsCmdLineUTF16Len(exe, args)
	if n > windowsCreateProcessLimit {
		t.Fatalf("short cmdline estimated %d units, want <= %d", n, windowsCreateProcessLimit)
	}
	if n < 20 {
		t.Fatalf("estimate too small: %d", n)
	}
}

func TestCmdLineTooLongMessage_AcceptanceShape(t *testing.T) {
	msg := cmdLineTooLongMessage(40000)
	if !strings.Contains(msg, "命令行") {
		t.Fatalf("missing 命令行: %q", msg)
	}
	if !strings.Contains(msg, "过长") && !strings.Contains(msg, "超") {
		t.Fatalf("missing 过长/超: %q", msg)
	}
	if strings.Contains(strings.ToLower(msg), "filename or extension") {
		t.Fatalf("must not surface Win32 English filename error: %q", msg)
	}
}

func TestIsWindowsCmdLineTooLong(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errCmdLineTooLong, true},
		{errors.New(`fork/exec C:\x.exe: The filename or extension is too long.`), true},
		{fmt.Errorf("cursorSession: start: %w", errors.New("The command line is too long.")), true},
		{errors.New("cursorSession: start: executable file not found"), false},
		{errors.New("cursorSession: stdout pipe: broken pipe"), false},
	}
	for _, tc := range cases {
		if got := isWindowsCmdLineTooLong(tc.err); got != tc.want {
			t.Errorf("isWindowsCmdLineTooLong(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func setEnforceWindowsCmdLineLimit(t *testing.T, on bool) {
	t.Helper()
	old := enforceWindowsCmdLineLimit
	enforceWindowsCmdLineLimit = on
	t.Cleanup(func() { enforceWindowsCmdLineLimit = old })
}

func TestCmdLineLimit_BoundaryAndPlatform(t *testing.T) {
	tooLong := errors.New("The filename or extension is too long.")
	setEnforceWindowsCmdLineLimit(t, true)
	if exceedsWindowsCmdLineLimit(windowsCreateProcessLimit-1) || !exceedsWindowsCmdLineLimit(windowsCreateProcessLimit) {
		t.Fatal("limit must count the trailing NUL")
	}
	if startFailedFromCmdLineLength(tooLong, 200) {
		t.Fatal("a short command line must keep the original start error")
	}
	if !startFailedFromCmdLineLength(tooLong, 30000) {
		t.Fatal("a long command line must be reported as too long")
	}
	setEnforceWindowsCmdLineLimit(t, false)
	if exceedsWindowsCmdLineLimit(40000) || startFailedFromCmdLineLength(tooLong, 40000) {
		t.Fatal("the Windows limit must not apply on other platforms")
	}
}

func TestSend_RejectsOversizeBeforeStart(t *testing.T) {
	setEnforceWindowsCmdLineLimit(t, true)
	cs, err := newCursorSession(context.Background(), `C:\fake\cursor-agent-direct.exe`, []string{strings.Repeat("验", 33000)}, t.TempDir(), "", "force", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	err = cs.Send("验证启动错误", "m1", nil, nil)
	if err == nil {
		t.Fatal("expected oversize error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "命令行") || !(strings.Contains(msg, "过长") || strings.Contains(msg, "超")) {
		t.Fatalf("want Chinese oversize error, got %q", msg)
	}
	if strings.Contains(msg, "cursorSession: start:") {
		t.Fatalf("pre-check should not wrap as start: %q", msg)
	}
	if strings.Contains(strings.ToLower(msg), "filename or extension") {
		t.Fatalf("must not leak Win32 English: %q", msg)
	}
}

func TestSend_PreservesOtherStartErrors(t *testing.T) {
	cs, err := newCursorSession(context.Background(), `C:\this\path\definitely-does-not-exist-cursor-agent.exe`, nil, t.TempDir(), "", "force", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	err = cs.Send("短中文", "m1", nil, nil)
	if err == nil {
		t.Fatal("expected start failure for missing binary")
	}
	msg := err.Error()
	if !strings.Contains(msg, "cursorSession: start:") {
		t.Fatalf("other start errors must keep start wrapper, got %q", msg)
	}
	if strings.Contains(msg, "命令行过长") {
		t.Fatalf("short prompt must not be classified as oversize: %q", msg)
	}
}
