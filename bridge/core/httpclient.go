package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// HTTPClient is a shared HTTP client with a reasonable timeout for platform use.
var HTTPClient = &http.Client{
	Timeout: 30 * time.Second,
}

// downloadIdleTimeout fails a download only when no new bytes arrive for this long; there is
// no cap on total duration. Source: on a ~100KB/s link the 43MB bothouse-mac.dmg needs ~7 minutes,
// so the old fixed 5-minute client timeout always cut it off (handoff updater-timeout-1024).
// At 100KB/s a read returns data every fraction of a second; 60s of silence is a real stall.
var downloadIdleTimeout = 60 * time.Second

// errDownloadStalled marks a download aborted by downloadIdleTimeout.
var errDownloadStalled = errors.New("download stalled")

// ErrDownloadTooLarge marks a body over Download's size limit.
var ErrDownloadTooLarge = errors.New("larger than the download limit")

// Download GETs url and returns the body. Unlike HTTPClient it has no total deadline: it fails
// only when no bytes arrive for downloadIdleTimeout, so a slow but steady transfer finishes.
// A body over limit bytes (limit > 0) fails with ErrDownloadTooLarge.
func Download(url string, limit int64) ([]byte, error) {
	idle := downloadIdleTimeout
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stalled atomic.Bool
	// The timer also covers connect and response headers; every received chunk re-arms it.
	timer := time.AfterFunc(idle, func() {
		stalled.Store(true)
		cancel()
	})
	defer timer.Stop()
	wrap := func(err error) error {
		if stalled.Load() {
			return fmt.Errorf("%w: no data for %s", errDownloadStalled, idle)
		}
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "bothouse")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, wrap(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		n, err := resp.Body.Read(chunk)
		if n > 0 {
			timer.Reset(idle)
			buf.Write(chunk[:n])
			if limit > 0 && int64(buf.Len()) > limit {
				return nil, ErrDownloadTooLarge
			}
		}
		if err == io.EOF {
			return buf.Bytes(), nil
		}
		if err != nil {
			return nil, wrap(err)
		}
	}
}
