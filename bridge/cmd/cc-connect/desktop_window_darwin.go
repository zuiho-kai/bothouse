//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void bhShowWindow(const char *url);
void bhHookReopen(void);
*/
import "C"

import "unsafe"

// openDesktopWindow shows the macOS window (desktop_window_darwin.m); it loads url only when the
// page changed, so bringing the window forward keeps what is on it.
func openDesktopWindow(url string, changed bool) error {
	if !changed {
		url = ""
	}
	c := C.CString(url)
	defer C.free(unsafe.Pointer(c))
	C.bhShowWindow(c)
	return nil
}

// hookDesktopReopen: opening Bothouse.app again, or clicking its Dock icon, shows the window.
func hookDesktopReopen() { C.bhHookReopen() }

//export bhDesktopReopen
func bhDesktopReopen() { go showDesktopWindow("") }

//export bhDesktopQuit
func bhDesktopQuit() { go requestDesktopShutdown() }

//export bhDesktopClosed
func bhDesktopClosed() { go markDesktopWindowClosed() }
