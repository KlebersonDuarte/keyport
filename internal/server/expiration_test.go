package server

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestExpirationBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStore(1)
		if s.ttl("k") != -2 || s.expire("k", 1) != errAbsent || s.set("k", "v") != nil || s.ttl("k") != -1 {
			t.Fatal("unexpected missing or permanent key state")
		}
		if s.expire("k", 2) != nil || s.ttl("k") != 2 {
			t.Fatal("expected two seconds remaining")
		}
		time.Sleep(2*time.Second - time.Nanosecond)
		if v, ok := s.get("k"); !ok || v != "v" || s.ttl("k") != 1 {
			t.Fatal("key disappeared before its deadline")
		}
		time.Sleep(time.Nanosecond)
		if _, ok := s.get("k"); ok || s.ttl("k") != -2 || s.expire("k", 10) != errAbsent || s.del("k") != errAbsent {
			t.Fatal("expired key remained visible or was revived")
		}
	})
}

func TestCleanupAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStore(4)
		stop := make(chan struct{})
		defer close(stop)
		go s.cleanExpired(stop)
		synctest.Wait()

		for _, key := range []string{"renewed", "overwritten", "expired", "reused"} {
			s.set(key, "original")
			s.expire(key, 2)
		}
		time.Sleep(time.Second)
		s.expire("renewed", 3)
		s.set("overwritten", "new")
		s.del("reused")
		s.set("reused", "new")
		time.Sleep(time.Second)
		synctest.Wait()
		if len(s.items) != 3 || s.ttl("renewed") != 2 {
			t.Fatal("cleanup must remove only the expired key")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if len(s.items) != 2 || !s.nextSweep.IsZero() {
			t.Fatal("renewed key was not reclaimed at its new deadline")
		}
		for _, key := range []string{"overwritten", "reused"} {
			if v, ok := s.get(key); !ok || v != "new" || s.ttl(key) != -1 {
				t.Fatalf("old expiration affected %s", key)
			}
		}
	})
}

func TestExpirationFreesCapacityBeforeSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStore(2)
		s.set("late", "v")
		s.expire("late", 10)
		s.set("early", "v")
		s.expire("early", 1)
		if s.set("third", "v") != errFull {
			t.Fatal("live keys must count against capacity")
		}
		time.Sleep(time.Second)
		if s.set("third", "v") != nil || s.ttl("late") != 9 || s.ttl("early") != -2 {
			t.Fatal("expired slot was not reclaimed on insertion")
		}
		time.Sleep(9 * time.Second)
		if s.set("late", "new") != nil || s.ttl("late") != -1 {
			t.Fatal("expired key cannot be replaced")
		}
	})
}

func TestConcurrentExpiration(t *testing.T) {
	s := newStore(1)
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			for range 50 {
				s.set("k", "v")
				s.expire("k", 60)
				s.ttl("k")
				s.get("k")
				s.expire("k", 0)
			}
		})
	}
	group.Wait()
	if s.ttl("k") != -2 {
		t.Fatal("final immediate expiration did not delete the key")
	}
}
