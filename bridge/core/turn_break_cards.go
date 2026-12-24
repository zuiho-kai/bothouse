package core

import "sync"

// Progress cards of broken turns (#2897). A turn that broke closes its card as failed (red
// 「失败」 with a retry button). When the break supervisor resumes it and the resumed work ends
// with its result, that card is wrong: the work is done. The cards of the chain (the turn that
// broke, and any resume that broke again) are kept here under the journal entry that carries
// the work, move to the resume's entry when it begins, and are closed as completed when that
// entry ends done. Any other end (a stop, a hand-off, a person writing) drops them unchanged.
// In memory only: a restart in between leaves the old card as it was.

var brokenCards sync.Map // *Engine -> *brokenCardSet

type brokenCardSet struct {
	mu    sync.Mutex
	cards map[string][]*compactProgressWriter // journal turn id -> cards
}

func brokenCardsOf(e *Engine) *brokenCardSet {
	v, _ := brokenCards.LoadOrStore(e, &brokenCardSet{})
	return v.(*brokenCardSet)
}

// failCard closes the turn's progress card with state and, for a failure, remembers it
// on the state so the turn's journal end can hand it to the supervisor.
func (turn *interactiveTurn) failCard(state ProgressCardState) {
	turn.cp.Finalize(state)
	if state != ProgressCardStateFailed || turn.cp == nil || turn.state == nil {
		return
	}
	turn.state.mu.Lock()
	turn.state.failedCard = turn.cp
	turn.state.mu.Unlock()
}

// keepBrokenCard files card under the broken entry turnID.
func keepBrokenCard(e *Engine, turnID string, card *compactProgressWriter) {
	if turnID == "" || card == nil {
		return
	}
	s := brokenCardsOf(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cards == nil {
		s.cards = map[string][]*compactProgressWriter{}
	}
	for _, c := range s.cards[turnID] {
		if c == card {
			return
		}
	}
	s.cards[turnID] = append(s.cards[turnID], card)
}

// moveBrokenCards: the entry to took over the work of from (a resume began).
func moveBrokenCards(e *Engine, from, to string) {
	if from == "" || to == "" || from == to {
		return
	}
	s := brokenCardsOf(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if cards := s.cards[from]; len(cards) > 0 {
		s.cards[to] = append(s.cards[to], cards...)
		delete(s.cards, from)
	}
}

func takeBrokenCards(e *Engine, turnID string) []*compactProgressWriter {
	v, ok := brokenCards.Load(e)
	if !ok || turnID == "" {
		return nil
	}
	s := v.(*brokenCardSet)
	s.mu.Lock()
	defer s.mu.Unlock()
	cards := s.cards[turnID]
	delete(s.cards, turnID)
	return cards
}

// settleBrokenCards: the entry turnID ended. Done: its chain's failed cards read completed.
func settleBrokenCards(e *Engine, turnID string, out turnOutcome) {
	cards := takeBrokenCards(e, turnID)
	if out.Kind != turnOutcomeDone || out.resultFailed {
		return
	}
	for _, c := range cards {
		c.Finalize(ProgressCardStateCompleted)
	}
}

func stopBrokenCards(e *Engine) { brokenCards.Delete(e) }
