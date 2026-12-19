package core

import (
	"errors"
	"testing"
	"testing/synctest"
)

func TestCronStoreWaitingRunsShareSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewCronStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"a", "b"} {
			if err := s.Add(&CronJob{ID: id, FailStreak: 1, LastError: "old"}); err != nil {
				t.Fatal(err)
			}
		}

		// A prior write keeps both calls waiting. Each must see the whole
		// new file upon return, even if the other caller hasn't resumed.
		held := s.lockWrite("", nil)
		returned := make(chan bool, 2)
		record := func(id string, failure error, want int) {
			streak, at := s.markRun(id, failure)
			disk, err := NewCronStore(dir)
			if err != nil {
				t.Error(err)
				return
			}
			a, b := disk.Get("a"), disk.Get("b")
			if a == nil || b == nil || a.FailStreak != 2 || a.LastError != "new" ||
				b.FailStreak != 0 || b.LastError != "" ||
				streak != want || at.IsZero() || !at.Equal(disk.Get(id).LastRun) {
				t.Errorf("bad result for %s: %d %v, on disk a=%+v b=%+v", id, streak, at, a, b)
			}
			returned <- true
		}
		go record("a", errors.New("new"), 2)
		go record("b", nil, 0)
		synctest.Wait()
		if len(returned) != 0 || s.tail == nil || len(s.tail.marks) != 2 {
			t.Error("expected two pending results in the same write")
		}
		s.unlockWrite(held)
		synctest.Wait()
		if len(returned) != 2 || s.tail != nil {
			t.Error("unfinished writes after release")
		}
	})
}

func TestCronStoreRepeatedRunsAndEditsStayOrdered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewCronStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"a", "b"} {
			if err := s.Add(&CronJob{ID: id, Enabled: true}); err != nil {
				t.Fatal(err)
			}
		}
		held := s.lockWrite("", nil)
		var first, second, removed, replaced int
		go func() { first = s.MarkRun("a", errors.New("first")) }()
		synctest.Wait()
		go func() { second = s.MarkRun("a", errors.New("second")) }()
		synctest.Wait()
		go s.SetEnabled("a", false)
		synctest.Wait()
		go s.Remove("b")
		synctest.Wait()
		go func() { removed = s.MarkRun("b", errors.New("missing")) }()
		synctest.Wait()
		go func() {
			if err := s.Add(&CronJob{ID: "b", Prompt: "replacement"}); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		go func() { replaced = s.MarkRun("b", errors.New("replacement")) }()
		synctest.Wait()
		s.unlockWrite(held)
		synctest.Wait()

		disk, err := NewCronStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		a, b := disk.Get("a"), disk.Get("b")
		if first != 1 || second != 2 || removed != 0 || replaced != 1 ||
			a == nil || a.Enabled || a.LastError != "second" || a.FailStreak != 2 ||
			b == nil || b.Prompt != "replacement" || b.LastError != "replacement" || b.FailStreak != 1 {
			t.Fatalf("out-of-order finishes %d %d %d %d: %+v %+v", first, second, removed, replaced, a, b)
		}
	})
}
