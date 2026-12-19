package core

// Native orders run outside interactiveStates. Match the original delivery
// channel, not the relay session or the thread's parent workspace.
func (e *Engine) stopNativeOrders(target, onlyBy string) int {
	orders := &e.relaySessions.orders
	orders.mu.Lock()
	defer orders.mu.Unlock()

	stopped := 0
	for id, o := range orders.running {
		if o.msg.Platform+":"+o.msg.ChannelID != target || (onlyBy != "" && o.msg.UserID != onlyBy) {
			continue
		}
		// Serialize with /改口 and /取消. Cancel the exact revision before
		// waking the relay so its late finish cannot replace the cancellation.
		o.cancel()
		close(o.stop)
		delete(orders.running, id)
		stopped++
	}
	return stopped
}
