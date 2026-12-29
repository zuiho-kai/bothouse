//go:build darwin && cgo

// Package nextjs hosts the bundled Next queue in the Mac process.
package nextjs

/*
#cgo LDFLAGS: -framework JavaScriptCore -lsqlite3
#include <stdlib.h>
#include "runtime.h"
*/
import "C"

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"
)

// Runtime serializes the shared queue, including its SQLite transactions.
type Runtime struct {
	mu       sync.Mutex
	requests chan *C.char
	replies  chan *C.char
}

// Open accepts the trusted bundle, never user-supplied JavaScript.
func Open(databasePath string, script []byte) (*Runtime, error) {
	if databasePath == "" || strings.IndexByte(databasePath, 0) >= 0 || bytes.IndexByte(script, 0) >= 0 {
		return nil, errors.New("nextjs: invalid database path or script")
	}
	if databasePath != ":memory:" {
		// Do not change the process umask to make a private database.
		file, err := os.OpenFile(databasePath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, fmt.Errorf("nextjs: open database: %w", err)
		}
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("nextjs: close database file: %w", err)
		}
	}
	path, source := C.CString(databasePath), C.CString(string(script))
	defer C.free(unsafe.Pointer(path))
	defer C.free(unsafe.Pointer(source))
	r := &Runtime{requests: make(chan *C.char), replies: make(chan *C.char)}
	go r.serve(path, source)
	if problem := <-r.replies; problem != nil {
		defer C.free(unsafe.Pointer(problem))
		return nil, fmt.Errorf("nextjs: initialize: %s", C.GoString(problem))
	}
	return r, nil
}

// Keep JavaScriptCore on one native stack from creation through teardown.
// A mutex alone lets different Go workers enter the same VM on different
// pthreads, including when a rejected command must construct a JS exception.
func (r *Runtime) serve(path, source *C.char) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(r.replies)
	var problem *C.char
	q := C.queue_open(path, source, &problem)
	// A thrown JS value can fail string conversion. Never signal readiness
	// when there is no queue to receive the first call.
	if q == nil && problem == nil {
		problem = C.CString("queue initialization failed without an error message")
	}
	r.replies <- problem
	if q == nil {
		return
	}
	defer C.queue_close(q)
	for input := range r.requests {
		r.replies <- C.queue_call(q, input)
	}
}

// Call sends one JSON value to the same dispatcher as the standalone queue.
func (r *Runtime) Call(request []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests == nil {
		return nil, errors.New("nextjs: closed")
	}
	if bytes.IndexByte(request, 0) >= 0 {
		return nil, errors.New("nextjs: invalid request")
	}
	input := C.CString(string(request))
	defer C.free(unsafe.Pointer(input))
	r.requests <- input
	reply := <-r.replies
	if reply == nil {
		return nil, errors.New("nextjs: dispatch failed")
	}
	defer C.free(unsafe.Pointer(reply))
	return []byte(C.GoString(reply)), nil
}

// Close waits for any in-flight call and releases the database.
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests != nil {
		close(r.requests)
		<-r.replies
		r.requests = nil
	}
}
