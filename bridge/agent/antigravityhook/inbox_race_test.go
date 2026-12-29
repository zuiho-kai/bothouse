package antigravityhook

import (
	"fmt"
	"sync"
	"testing"
)

// Close removes the directory after draining it. A Put that was waiting for the lock must then
// fail (core queues the message), never report success for a file the removal deletes.
func TestInboxConcurrentPutAndCloseLosesNothing(t *testing.T) {
	const rounds, puts = 500, 16
	for r := 0; r < rounds; r++ {
		b, err := NewInbox(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		accepted := make([]bool, puts)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range accepted {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				accepted[i] = b.PutWithID(fmt.Sprint(i), "text") == nil
			}()
		}
		var ids []string
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ids, _, _ = b.CloseAndDrain()
		}()
		close(start)
		wg.Wait()
		got := map[string]int{}
		for _, id := range ids {
			got[id]++
		}
		for i, ok := range accepted {
			want := 0
			if ok {
				want = 1
			}
			if n := got[fmt.Sprint(i)]; n != want {
				t.Fatalf("round %d message %d: accepted=%v, reported undelivered %d times", r, i, ok, n)
			}
		}
	}
}
