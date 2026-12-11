package cursor

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Windows CreateProcessW rejects a command line longer than this many UTF-16
// code units (including the trailing NUL the API expects room for).
const windowsCreateProcessLimit = 32767

// errCmdLineTooLong is returned when the first process start would exceed the
// Windows CreateProcess command-line limit. The text is intentionally Chinese
// and does not wrap the cryptic Win32 "filename or extension is too long" error.
var errCmdLineTooLong = errors.New("命令行过长：超过 Windows CreateProcess 上限（32767 个 UTF-16 单元），无法启动 Cursor Agent。请缩短提示或配置中的额外参数后重试")

// utf16CodeUnitLen returns the number of UTF-16 code units in s.
func utf16CodeUnitLen(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// windowsCmdLineUTF16Len estimates the CreateProcessW command-line length Go's
// os/exec builds on Windows: EscapeArg(exe) + " " + EscapeArg(arg) for each arg.
func windowsCmdLineUTF16Len(exe string, args []string) int {
	n := utf16CodeUnitLen(escapeArg(exe))
	for _, a := range args {
		n++ // space
		n += utf16CodeUnitLen(escapeArg(a))
	}
	return n
}

func cmdLineTooLongMessage(units int) string {
	return fmt.Sprintf("命令行过长：超过 Windows CreateProcess 上限（%d 个 UTF-16 单元，当前约 %d），无法启动 Cursor Agent。请缩短提示或配置中的额外参数后重试",
		windowsCreateProcessLimit, units)
}

func isWindowsCmdLineTooLong(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errCmdLineTooLong) {
		return true
	}
	s := err.Error()
	lower := strings.ToLower(s)
	return strings.Contains(lower, "filename or extension is too long") ||
		strings.Contains(lower, "the command line is too long") ||
		strings.Contains(lower, "parameter is incorrect") && strings.Contains(lower, "createprocess")
}
