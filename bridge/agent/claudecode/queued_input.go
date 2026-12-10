package claudecode

import "sync"

// queuedInputs counts user messages written to the CLI's stdin that it has not
// started answering yet (#2687). A message written while a turn runs is queued by
// the CLI: it is either folded into the running turn or, when the model already
// gave its final answer, answered by a turn of its own right after the result.
// The engine must not close the process at that result, or the queued message's
// answer is lost (12-10 12:18: 「↪ 已插入」, then no reply).
//
// The CLI (--replay-user-messages) echoes a message with isReplay when it takes it.
// Local slash commands (/cost, /context) are answered with a result and no echo, so
// a result with no echo since the previous result takes one message too.
type queuedInputs struct {
	mu        sync.Mutex
	written   int
	taken     int
	answered  int  // taken messages whose turn has ended (result read)
	turnTaken bool // an echo was seen since the last result
}

func (q *queuedInputs) wrote() {
	q.mu.Lock()
	q.written++
	q.mu.Unlock()
}

func (q *queuedInputs) unwrote() {
	q.mu.Lock()
	q.written--
	q.clampLocked()
	q.mu.Unlock()
}

func (q *queuedInputs) clampLocked() {
	if q.taken > q.written { // a turn the CLI started on its own (task notification)
		q.taken = q.written
	}
	if q.answered > q.taken {
		q.answered = q.taken
	}
}

// echoed records a replayed user message: the CLI took it.
func (q *queuedInputs) echoed() {
	q.mu.Lock()
	q.taken++
	q.clampLocked()
	q.turnTaken = true
	q.mu.Unlock()
}

// resulted records the end of a CLI turn: every message it took is answered.
func (q *queuedInputs) resulted() {
	q.mu.Lock()
	if !q.turnTaken {
		q.taken++
		q.clampLocked()
	}
	q.answered = q.taken
	q.turnTaken = false
	q.mu.Unlock()
}

// pending is the number of written messages whose answering turn has not ended:
// still queued, or taken by a turn that is running. A message taken right after a
// result (12-10 12:49 test: echo 1.8s before the engine got to close) stays pending
// until that turn's result.
func (q *queuedInputs) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.written - q.answered
}

// QueuedInputs implements core.QueuedInputReporter.
func (cs *claudeSession) QueuedInputs() int { return cs.inputs.pending() }
