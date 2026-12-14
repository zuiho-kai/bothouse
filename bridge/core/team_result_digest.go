package core

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type resultDestination struct {
	engine  *Engine
	chat    string
	mention string
}

type resultNotice struct {
	board    int
	text     string
	finished chan error
}

type resultWindow struct {
	mu       sync.Mutex
	pending  map[resultDestination][]resultNotice
	interval time.Duration
}

var acceptedResults = resultWindow{pending: make(map[resultDestination][]resultNotice), interval: 3 * time.Second}

func (window *resultWindow) post(ctx context.Context, platform Platform, reply any, dest resultDestination, board int, text string) error {
	notice := resultNotice{board: board, text: text, finished: make(chan error, 1)}
	window.mu.Lock()
	_, scheduled := window.pending[dest]
	window.pending[dest] = append(window.pending[dest], notice)
	window.mu.Unlock()
	if !scheduled {
		time.AfterFunc(window.interval, func() { window.flush(ctx, platform, reply, dest) })
	}
	return <-notice.finished
}

func (window *resultWindow) flush(ctx context.Context, platform Platform, reply any, dest resultDestination) {
	window.mu.Lock()
	queue := window.pending[dest]
	var lines []string
	size := 0
	for _, notice := range queue {
		size += len(utf16.Encode([]rune(notice.text))) + 2
		if len(lines) > 0 && size > 1850 {
			break
		}
		lines = append(lines, notice.text)
	}
	batch := queue[:len(lines)]
	window.pending[dest] = queue[len(lines):]
	window.mu.Unlock()
	if recorder, ok := platform.(SentMessageRecorder); ok {
		reply = recorder.RecordSentMessages(reply, func(id string) {
			for _, notice := range batch {
				dest.engine.noteReplyTask(id, notice.board)
			}
		})
	}
	text := strings.Join(lines, "\n\n")
	if dest.mention != "" {
		text = watchMention(platform.Name(), dest.mention) + " " + text
	}
	err := dest.engine.sendRenderedWithContext(ctx, platform, reply, text)
	for _, notice := range batch {
		notice.finished <- err
	}
	window.mu.Lock()
	defer window.mu.Unlock()
	if len(window.pending[dest]) == 0 {
		delete(window.pending, dest)
	} else {
		time.AfterFunc(window.interval, func() { window.flush(ctx, platform, reply, dest) })
	}
}
