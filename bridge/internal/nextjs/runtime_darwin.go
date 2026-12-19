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
	"strings"
	"sync"
	"unsafe"
)

// Runtime serializes the shared queue, including its SQLite transactions.
type Runtime struct {
	mu sync.Mutex
	q  *C.QueueJS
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
	var problem *C.char
	q := C.queue_open(path, source, &problem)
	if q == nil {
		defer C.free(unsafe.Pointer(problem))
		return nil, fmt.Errorf("nextjs: initialize: %s", C.GoString(problem))
	}
	return &Runtime{q: q}, nil
}

// Call sends one JSON value to the same dispatcher as the standalone queue.
func (r *Runtime) Call(request []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.q == nil {
		return nil, errors.New("nextjs: closed")
	}
	if bytes.IndexByte(request, 0) >= 0 {
		return nil, errors.New("nextjs: invalid request")
	}
	input := C.CString(string(request))
	defer C.free(unsafe.Pointer(input))
	reply := C.queue_call(r.q, input)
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
	if r.q != nil {
		C.queue_close(r.q)
		r.q = nil
	}
}
