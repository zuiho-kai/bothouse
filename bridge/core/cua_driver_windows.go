//go:build windows

package core

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procWaitNamedPipeW = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")

const cuaNamedPipeProbeTimeoutMs = 100 // Source: short poll bounded under cuaDriverStartTimeout (15s)

func dialCuaEndpointReady(pipePath string) bool {
	p, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return false
	}
	r, _, _ := procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(p)), cuaNamedPipeProbeTimeoutMs)
	return r != 0
}

// cuaDriverStopSignal returns 0 on Windows because os.Process.Signal(SIGTERM) is unsupported;
// stop() closes stdin first (CUA_DRIVER_PARENT_LIVENESS_STDIN=1) and falls back to Kill().
func cuaDriverStopSignal() syscall.Signal {
	return 0
}
