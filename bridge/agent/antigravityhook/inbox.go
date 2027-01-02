package antigravityhook

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Mid-turn input for Antigravity (agy). agy's own stdin cannot join a running turn: a second
// stream-json "user" event is answered as a turn of its own after the running one (agy 1.5.3,
// tested 2026-11-10). Its hooks can: PreInvocation runs before every model call of a turn and may
// inject a userMessage step, and Stop may answer "continue" so the turn goes on. So the bridge
// drops a message sent while the turn runs into the session's inbox directory (EnvInbox in the agy
// process environment), and the role's hook (InboxHookName in <work_dir>/.agents/hooks.json, which
// runs "bothouse _agy-inbox-hook <event>") hands it to the turn at its next model call, or keeps
// the turn going when it was about to end.
//
// Once the Stop hook let the turn end with an empty inbox it marks the inbox closed, under the same
// lock as Put: a message that arrives after that point fails with ErrTurnEnding and the bridge
// queues it for the next turn, instead of leaving it in an inbox nobody reads. Open (turn start)
// clears the mark; anything still in the inbox then goes into that turn at its first model call.
const (
	EnvInbox      = "BOTHOUSE_AGY_INBOX"
	InboxHookName = "bothouse-inbox"
	InboxHookArg  = "_agy-inbox-hook"

	inboxLock   = ".lock"
	inboxClosed = "closed"
	inboxExt    = ".msg"
)

// ErrTurnEnding: the running turn already decided to end; the message must be queued.
var ErrTurnEnding = errors.New("agy inbox: the turn is ending")

// errLockUnsupported: no cross-process lock on this platform; mid-turn input is off.
var errLockUnsupported = errors.New("agy inbox: file lock not supported on this platform")

// InboxSupported reports whether mid-turn input works on this platform.
func InboxSupported() bool { return lockSupported }

// Inbox is one session's inbox directory. The directory lock orders the bridge against the hook
// process; mu orders the bridge's own Put against CloseAndDrain, whose directory removal runs
// after the file lock is released (Windows cannot delete the lock file while it is open).
type Inbox struct {
	Dir string

	mu      sync.Mutex
	drained bool // CloseAndDrain ran: the directory is being, or has been, removed
}

var inboxSeq atomic.Int64

// NewInbox creates a fresh inbox directory under parent.
func NewInbox(parent string) (*Inbox, error) {
	if !lockSupported {
		return nil, errLockUnsupported
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "s-")
	if err != nil {
		return nil, err
	}
	return &Inbox{Dir: dir}, nil
}

// Open starts a turn: messages may be put again.
func (b *Inbox) Open() error {
	unlock, err := lockDir(b.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(filepath.Join(b.Dir, inboxClosed)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// IsClosed reports whether the inbox has already been drained or marked closed
// by the Stop hook. Callers can check it before running side effects such as
// archiving attachments, while PutWithID still enforces the closed state under
// the directory lock.
func (b *Inbox) IsClosed() bool {
	b.mu.Lock()
	drained := b.drained
	b.mu.Unlock()
	if drained {
		return true
	}
	_, err := os.Stat(filepath.Join(b.Dir, inboxClosed))
	return err == nil
}

// Put adds one message for the running turn; ErrTurnEnding once its Stop hook let it end.
func (b *Inbox) Put(text string) error {
	return b.PutWithID("", text)
}

// PutWithID adds one message tagged with an optional caller-assigned ID for undelivered
// tracking on session close. The ID is hex-encoded in the filename so message contents stay
// plain UTF-8 text and remain backwards-compatible with existing hook readers.
func (b *Inbox) PutWithID(id, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.drained {
		return ErrTurnEnding
	}
	unlock, err := lockDir(b.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Stat(filepath.Join(b.Dir, inboxClosed)); err == nil {
		return ErrTurnEnding
	}
	name := fmt.Sprintf("%020d-%06d", time.Now().UnixNano(), inboxSeq.Add(1)%1000000)
	if id != "" {
		if encoded := hex.EncodeToString([]byte(id)); len(encoded) <= 180 {
			name += "-" + encoded
		}
	}
	tmp := filepath.Join(b.Dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(b.Dir, name+inboxExt)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// inboxFileID extracts the optional caller-assigned ID from a message filename.
func inboxFileID(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), inboxExt)
	parts := strings.SplitN(base, "-", 3)
	if len(parts) < 3 || parts[2] == "" {
		return ""
	}
	raw, err := hex.DecodeString(parts[2])
	if err != nil {
		return ""
	}
	return string(raw)
}

// readInboxDir allows tests to inject directory enumeration errors deterministically across OSes.
var readInboxDir = os.ReadDir

// inboxMsgFiles returns full paths of all .msg files in dir, sorted oldest-first by filename.
// Using os.ReadDir instead of filepath.Glob avoids interpreting glob metacharacters (such as
// '[' or ']') in dir as pattern syntax.
func inboxMsgFiles(dir string) ([]string, error) {
	entries, err := readInboxDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, inboxExt) {
			continue
		}
		names = append(names, filepath.Join(dir, name))
	}
	return names, nil
}

// Pending returns how many messages wait in the inbox.
func (b *Inbox) Pending() int {
	names, err := inboxMsgFiles(b.Dir)
	if err != nil {
		return 0
	}
	return len(names)
}

// CloseAndDrain atomically closes the inbox under the directory lock, collects all
// still-unread message IDs (in oldest-first order) and total unread count, removes the
// unread message files, and deletes the inbox directory. Because Put/PutWithID and take
// share the same lock, every accepted message is either consumed by take or returned here.
func (b *Inbox) CloseAndDrain() (ids []string, count int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.drained = true
	unlock, lockErr := lockDir(b.Dir)
	if lockErr != nil {
		if os.IsNotExist(lockErr) {
			return nil, 0, nil
		}
		_ = os.RemoveAll(b.Dir)
		return nil, 0, lockErr
	}
	_ = os.WriteFile(filepath.Join(b.Dir, inboxClosed), []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600)
	names, readErr := inboxMsgFiles(b.Dir)
	if readErr != nil {
		unlock()
		return nil, 0, readErr
	}
	for _, n := range names {
		count++
		if id := inboxFileID(n); id != "" {
			ids = append(ids, id)
		}
		_ = os.Remove(n)
	}
	unlock()
	if rmErr := os.RemoveAll(b.Dir); rmErr != nil && !os.IsNotExist(rmErr) {
		return ids, count, rmErr
	}
	return ids, count, nil
}

// Remove deletes the inbox directory (session closed).
func (b *Inbox) Remove() error { return os.RemoveAll(b.Dir) }

// take removes and returns the waiting messages, oldest first. closeIfEmpty marks the inbox closed
// when there are none (the Stop hook lets the turn end).
func (b *Inbox) take(closeIfEmpty bool) ([]string, error) {
	unlock, err := lockDir(b.Dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	names, err := inboxMsgFiles(b.Dir)
	if err != nil {
		return nil, err
	}
	var msgs []string
	for _, n := range names {
		data, err := os.ReadFile(n)
		if err != nil {
			continue
		}
		_ = os.Remove(n)
		if s := strings.TrimSpace(string(data)); s != "" {
			msgs = append(msgs, s)
		}
	}
	if len(msgs) == 0 && closeIfEmpty {
		if err := os.WriteFile(filepath.Join(b.Dir, inboxClosed), []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600); err != nil {
			return nil, err
		}
	}
	return msgs, nil
}

// stopReasonHead introduces messages the Stop hook hands over: agy injects the reason as a
// system message, so say plainly that these are the people in the chat, not the system.
//
// At Stop the model has usually written its whole answer already, and everything it writes in a
// turn goes out as one chat message. It must know that, or it answers again what it just answered
// and the reply carries the answer twice. A NO_REPLY after real text only drops
// the marker (core stripTrailingSilent), so it is the way to end without adding anything.
const stopReasonHead = "（你这一轮写完、正要结束时，聊天里又发来了新消息，由 bothouse 原样转来，等同用户亲自发的消息。" +
	"你这一轮前面写的回复还没发出去，会和你接下来写的拼成同一条消息发出。" +
	"所以先对照前面已经写的：新消息问的已经答到了，就不要再写一遍，换个说法重写也算重复；只补前面没答到、或要按新消息改的部分。" +
	"前面已经全部答到，就只回 NO_REPLY 结束这一轮，前面写的照常发出。" +
	"注意：如果前面只回了 NO_REPLY、并没有写出可发送的正文，此时再回 NO_REPLY 就什么都不会发；新消息需要答复的，必须在这里写出答复。" +
	"转来的消息里「必须回复」的要求，由这一条消息满足。）"

// RunInboxHook is the "_agy-inbox-hook <event>" command: it answers agy's PreInvocation or Stop
// hook from the inbox named by EnvInbox. Any failure answers "go on as usual", never an error:
// a broken inbox must not stop the turn.
func RunInboxHook(event string, in io.Reader, out io.Writer, dir string) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(in, maxHookInput))
	stop := event == "Stop"
	pass := func() error {
		if stop {
			_, err := io.WriteString(out, `{"decision":"allow"}`+"\n")
			return err
		}
		_, err := io.WriteString(out, "{}\n")
		return err
	}
	if dir == "" {
		return pass()
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return pass()
	}
	msgs, err := (&Inbox{Dir: dir}).take(stop)
	if err != nil || len(msgs) == 0 {
		_ = pass()
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	if stop {
		return enc.Encode(map[string]string{"decision": "continue", "reason": stopReasonHead + "\n\n" + strings.Join(msgs, "\n\n")})
	}
	steps := make([]map[string]string, 0, len(msgs))
	for _, m := range msgs {
		steps = append(steps, map[string]string{"userMessage": m})
	}
	return enc.Encode(map[string]any{"injectSteps": steps})
}
