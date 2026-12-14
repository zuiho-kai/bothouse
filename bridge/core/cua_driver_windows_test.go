//go:build windows

package core

import (
	"errors"
	"io"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

type fakeNamedPipeServer struct {
	name      *uint16
	stopEvent windows.Handle
	done      chan struct{}
	closeOnce sync.Once
}

func listenFakeCuaEndpoint(pipePath string) (io.Closer, error) {
	namePtr, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
	first, err := createOverlappedPipe(namePtr)
	if err != nil {
		return nil, err
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(first)
		return nil, err
	}
	s := &fakeNamedPipeServer{
		name:      namePtr,
		stopEvent: stopEvent,
		done:      make(chan struct{}),
	}
	go s.serve(first)
	return s, nil
}

func createOverlappedPipe(namePtr *uint16) (windows.Handle, error) {
	return windows.CreateNamedPipe(
		namePtr,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT,
		windows.PIPE_UNLIMITED_INSTANCES,
		4096,
		4096,
		0,
		nil,
	)
}

func (s *fakeNamedPipeServer) serve(cur windows.Handle) {
	defer close(s.done)
	for cur != 0 {
		ev, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			_ = windows.CloseHandle(cur)
			return
		}
		ov := windows.Overlapped{HEvent: ev}
		err = windows.ConnectNamedPipe(cur, &ov)
		connected := false
		if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			connected = true
		} else if errors.Is(err, windows.ERROR_IO_PENDING) {
			w, werr := windows.WaitForMultipleObjects([]windows.Handle{ev, s.stopEvent}, false, windows.INFINITE)
			if werr == nil && w == windows.WAIT_OBJECT_0 {
				var n uint32
				if windows.GetOverlappedResult(cur, &ov, &n, false) == nil {
					connected = true
				}
			} else {
				_ = windows.CancelIoEx(cur, &ov)
			}
		}
		_ = windows.CloseHandle(ev)
		if !connected {
			_ = windows.CloseHandle(cur)
			return
		}
		next, nerr := createOverlappedPipe(s.name)
		_ = windows.DisconnectNamedPipe(cur)
		_ = windows.CloseHandle(cur)
		if nerr != nil {
			return
		}
		cur = next
	}
}

func (s *fakeNamedPipeServer) Close() error {
	s.closeOnce.Do(func() {
		_ = windows.SetEvent(s.stopEvent)
		<-s.done
		_ = windows.CloseHandle(s.stopEvent)
	})
	return nil
}

func TestDialCuaEndpointReady_WindowsNamedPipe(t *testing.T) {
	pipePath := cuaDriverSocketPathFor("windows", t.TempDir())
	if dialCuaEndpointReady(pipePath) {
		t.Fatalf("expected false before pipe %s is created", pipePath)
	}
	srv, err := listenFakeCuaEndpoint(pipePath)
	if err != nil {
		t.Fatalf("listenFakeCuaEndpoint: %v", err)
	}
	if !dialCuaEndpointReady(pipePath) {
		_ = srv.Close()
		t.Fatalf("expected true while pipe %s is listening", pipePath)
	}
	if err := srv.Close(); err != nil {
		t.Fatalf("srv.Close: %v", err)
	}
	if dialCuaEndpointReady(pipePath) {
		t.Fatalf("expected false after pipe %s closed", pipePath)
	}
}
