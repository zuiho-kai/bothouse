package core

import (
	"log/slog"
	"time"
)

// Called under orders.mu, before the durable command. A held revision must
// leave the in-flight version untouched. Queries and cancellation still work.
func nextAdmissionHeld(e *Engine, cmd string) bool {
	return (cmd == "确认" || cmd == "后台" || cmd == "改口") && (e.relaySessions.orders.draining.Load() || restartHolding(e))
}

// DrainNextOrders keeps the scheduler, agent and original reply channel alive
// until the last order releases its slot. All projects share one deadline.
func DrainNextOrders(engines []*Engine, limit time.Duration) {
	for _, e := range engines {
		e.relaySessions.orders.draining.Store(true)
	}
	timeout := time.NewTimer(limit)
	defer timeout.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for _, e := range engines {
		orders := &e.relaySessions.orders
		for {
			// A queue commit may be waiting on IPC. Count it in the budget.
			if orders.mu.TryLock() {
				idle := len(orders.running) == 0
				orders.mu.Unlock()
				if idle {
					break
				}
			}
			select {
			case <-timeout.C:
				slog.Warn("next: timed out waiting for pending orders", "limit", limit)
				return
			case <-tick.C:
			}
		}
	}
}
