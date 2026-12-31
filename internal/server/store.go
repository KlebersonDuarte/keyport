package server

import (
	"errors"
	"sync"
	"time"
)

type entry struct {
	value     string
	expiresAt time.Time
}

func (e entry) expired() bool {
	return !e.expiresAt.IsZero() && !time.Now().Before(e.expiresAt)
}

var (
	errAbsent = errors.New("missing key")
	errFull   = errors.New("store at capacity")
)

type Store struct {
	mu        sync.RWMutex
	items     map[string]entry
	limit     int
	nextSweep time.Time
	log       *appendLog
}

func newStore(limit int) *Store {
	return &Store{items: make(map[string]entry), limit: limit}
}

func (s *Store) set(key, value string) error {
	return s.mutate(mutation{key: key, value: value})
}

func (s *Store) putLocked(key string, e entry) error {
	if _, exists := s.items[key]; !exists && len(s.items) >= s.limit {
		s.sweepLocked()
		if len(s.items) >= s.limit {
			return errFull
		}
	}
	s.items[key] = e
	if !e.expiresAt.IsZero() {
		s.scheduleSweep(e.expiresAt)
	}
	return nil
}

func (s *Store) get(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	e, exists := s.items[key]
	if !exists || e.expired() {
		return "", false
	}
	return e.value, true
}

func (s *Store) del(key string) error {
	return s.mutate(mutation{key: key})
}

func (s *Store) expire(key string, seconds int32) error {
	return s.mutate(mutation{key: key, seconds: seconds})
}

// A nonempty value sets a key. Otherwise a positive duration renews it
// and a nonpositive duration deletes it.
type mutation struct {
	key, value string
	seconds    int32
}

func (m mutation) changeExisting(e entry) (entry, error) {
	now := time.Now()
	if e.value == "" || (!e.expiresAt.IsZero() && !now.Before(e.expiresAt)) {
		return entry{}, errAbsent
	}
	if m.seconds <= 0 {
		return entry{}, nil
	}
	e.expiresAt = now.Add(time.Duration(m.seconds) * time.Second)
	return e, nil
}

func (s *Store) mutate(m mutation) error {
	if s.log != nil {
		return s.submit(m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if m.value != "" {
		return s.putLocked(m.key, entry{value: m.value})
	}
	e, err := m.changeExisting(s.items[m.key])
	if err != nil {
		return err
	}
	if e.value == "" {
		delete(s.items, m.key)
		return nil
	}
	return s.putLocked(m.key, e)
}

func (s *Store) ttl(key string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()

	e, exists := s.items[key]
	if !exists {
		return -2
	}
	if e.expiresAt.IsZero() {
		return -1
	}
	remaining := time.Until(e.expiresAt)
	if remaining <= 0 {
		return -2
	}
	return int64((remaining + time.Second - 1) / time.Second)
}

// Overwrites can leave an early sweep scheduled. Only current deadlines delete keys.
func (s *Store) scheduleSweep(deadline time.Time) {
	if s.nextSweep.IsZero() || deadline.Before(s.nextSweep) {
		s.nextSweep = deadline
	}
}

func (s *Store) sweepLocked() {
	now := time.Now()
	if s.nextSweep.IsZero() || now.Before(s.nextSweep) {
		return
	}
	s.nextSweep = time.Time{}
	for key, e := range s.items {
		if e.expiresAt.IsZero() {
			continue
		}
		if !now.Before(e.expiresAt) {
			delete(s.items, key)
		} else {
			s.scheduleSweep(e.expiresAt)
		}
	}
}

func (s *Store) cleanExpired(stop <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			s.mu.Lock()
			s.sweepLocked()
			s.mu.Unlock()
		}
	}
}
