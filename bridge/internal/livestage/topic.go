package livestage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

type stageKey struct{}

type segment struct {
	topic  string
	ctx    context.Context
	cancel context.CancelFunc
}

func Follow(parent context.Context, port int, pet, initial string) (context.Context, context.CancelFunc, error) {
	var current atomic.Pointer[segment]
	ctx, cancel := context.WithCancelCause(context.WithValue(parent, stageKey{}, &current))
	stop := func() { cancel(nil) }
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/live/events?pet=%s", port, url.QueryEscape(pet))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		stop()
		return nil, nil, err
	}
	client := http.Client{
		Transport:     &http.Transport{ResponseHeaderTimeout: 5 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		stop()
		return nil, nil, fmt.Errorf("connect to preview stage: %w", err)
	}
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		response.Body.Close()
		stop()
		return nil, nil, errors.New("preview stage events unavailable")
	}
	ready := make(chan struct{})
	go func() {
		defer response.Body.Close()
		defer cancel(errors.New("preview stage event stream ended"))
		lines := bufio.NewScanner(response.Body)
		for lines.Scan() {
			data, ok := strings.CutPrefix(lines.Text(), "data:")
			if !ok {
				continue
			}
			var event struct{ Type, Text string }
			if json.Unmarshal([]byte(data), &event) != nil {
				cancel(errors.New("invalid preview stage event"))
				return
			}
			switch event.Type {
			case "stop":
				if current.Load() == nil {
					continue
				}
				stop()
				return
			case "start":
				event.Text = initial
			case "transition":
				event.Text = strings.TrimSpace(event.Text)
			default:
				continue
			}
			segmentCtx, end := context.WithCancel(ctx)
			previous := current.Swap(&segment{topic: event.Text, ctx: segmentCtx, cancel: end})
			if previous == nil {
				close(ready)
			} else {
				previous.cancel()
			}
		}
	}()
	select {
	case <-ready:
		return ctx, stop, nil
	case <-ctx.Done():
		return nil, nil, context.Cause(ctx)
	}
}

func Turn(ctx context.Context, fallback string) (context.Context, string, context.CancelFunc) {
	current, ok := ctx.Value(stageKey{}).(*atomic.Pointer[segment])
	if !ok {
		return ctx, fallback, func() {}
	}
	active := current.Load()
	turn, cancel := context.WithCancel(ctx)
	detach := context.AfterFunc(active.ctx, cancel)
	return turn, active.topic, func() { detach(); cancel() }
}
