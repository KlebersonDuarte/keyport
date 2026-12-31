package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestGroupCommit(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("syncFailure=%t", fail), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "data.aof")
			s := openLog(t, path)
			defer s.Close()
			const writers = 16
			started := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			syncFailure := errors.New("simulated sync failure")
			calls := 0
			s.log.sync = func() error {
				calls++
				if calls == 1 {
					close(started)
					<-release
				}
				if fail {
					return syncFailure
				}
				return s.log.file.Sync()
			}

			// Hold the writer so all callers join one group before validation.
			s.log.writer.Lock()
			results := make(chan error, writers)
			for i := range writers {
				go func() { results <- s.set(fmt.Sprint(i), "live") }()
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				s.log.queueMu.Lock()
				ready := s.log.pending != nil && len(s.log.pending.requests) == writers
				s.log.queueMu.Unlock()
				if ready {
					break
				}
				if time.Now().After(deadline) {
					s.log.writer.Unlock()
					t.Fatal("writers did not join the pending group")
				}
				runtime.Gosched()
			}
			s.log.writer.Unlock()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("sync did not start")
			}
			select {
			case <-results:
				t.Fatal("reply before sync")
			default:
			}
			if !s.mu.TryRLock() {
				t.Fatal("blind writes blocked readers during sync")
			}
			count := len(s.items)
			s.mu.RUnlock()
			if count != 0 {
				t.Fatal("published unconfirmed changes")
			}
			release <- struct{}{}
			for range writers {
				err := <-results
				if (fail && err != syncFailure) || (!fail && err != nil) {
					t.Fatalf("unexpected result: %v", err)
				}
			}
			if calls != 1 {
				t.Fatalf("expected one sync, got %d", calls)
			}
			if fail {
				if len(s.items) != 0 || s.set("later", "v") != syncFailure || calls != 1 {
					t.Fatal("failed group changed state or allowed another write")
				}
				return
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			recovered := openLog(t, path)
			defer recovered.Close()
			for i := range writers {
				if v, ok := recovered.get(fmt.Sprint(i)); !ok || v != "live" {
					t.Fatal("acknowledged write missing after restart")
				}
			}
		})
	}
}

func TestGroupCommitOrderAndCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.aof")
	s := openLog(t, path)
	s.limit = 1
	requests := []*commitRequest{
		{mutation: mutation{key: "a", value: "old"}},
		{mutation: mutation{key: "a", seconds: 60}},
		{mutation: mutation{key: "b", value: "full"}},
		{mutation: mutation{key: "a"}},
		{mutation: mutation{key: "a", seconds: 60}},
		{mutation: mutation{key: "b", value: "new"}},
		{mutation: mutation{key: "b", seconds: 60}},
	}
	if err := s.commit(requests); err != nil {
		t.Fatal(err)
	}
	for i, want := range []error{nil, nil, errFull, nil, errAbsent, nil, nil} {
		if requests[i].err != want {
			t.Fatalf("request %d returned %v, want %v", i, requests[i].err, want)
		}
	}
	check := func(s *Store) {
		if s.ttl("a") != -2 || s.ttl("b") <= 0 || execute(s, "GET b") != "new" {
			t.Fatal("incorrect group state")
		}
	}
	check(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	recovered := openLog(t, path)
	defer recovered.Close()
	check(recovered)
}
