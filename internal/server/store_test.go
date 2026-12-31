package server

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func TestStoreAtCapacity(t *testing.T) {
	s := newStore(1)
	if s.set("k", "old") != nil || s.set("other", "x") != errFull || s.set("k", "new") != nil {
		t.Fatal("expected only replacement to succeed at capacity")
	}
	if value, ok := s.get("k"); !ok || value != "new" {
		t.Fatalf("got %q, %v after replacement", value, ok)
	}
	if s.del("k") != nil || s.del("k") != errAbsent || s.set("other", "x") != nil {
		t.Fatal("deletion must free one slot exactly once")
	}
}

func TestConcurrentAccess(t *testing.T) {
	const workers = 100
	s := newStore(workers + 1)
	s.set("shared", "initial")
	var deleted atomic.Int32
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		group.Go(func() {
			<-start
			if s.del("shared") == nil {
				deleted.Add(1)
			}
			key := strconv.Itoa(i)
			for range 50 {
				if s.set(key, key) != nil {
					t.Errorf("failed to write %s", key)
					return
				}
				if value, ok := s.get(key); !ok || value != key || s.del(key) != nil {
					t.Errorf("inconsistent state for %s", key)
					return
				}
			}
		})
	}
	close(start)
	group.Wait()
	if deleted.Load() != 1 {
		t.Fatalf("got %d successful deletions, want 1", deleted.Load())
	}
}
