//go:build darwin && cgo && nextmac

package core

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/chenhg5/cc-connect/internal/nextjs"
)

// OpenEmbeddedNext opens the signed application's Next code against the same
// private store used by earlier bundles. Startup recovers interrupted work.
func OpenEmbeddedNext(dataDir string, script []byte) (*EmbeddedNext, error) {
	dir := filepath.Join(dataDir, "next")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create Next storage: %w", err)
	}
	js, err := nextjs.Open(filepath.Join(dir, "native.sqlite"), script)
	if err != nil {
		return nil, fmt.Errorf("open Next: %w", err)
	}
	next := &EmbeddedNext{js: js}
	if _, err := next.Call(NextRequest{Op: "ping"}); err != nil {
		next.Close()
		return nil, fmt.Errorf("start Next: %w", err)
	}
	return next, nil
}
