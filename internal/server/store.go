package server

import (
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

type store struct {
	mu        sync.RWMutex
	items     map[string]entry
	limit     int
	nextSweep time.Time
}

func newStore(limit int) *store {
	return &store{items: make(map[string]entry), limit: limit}
}

func (s *store) set(key, value string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.items[key]; !exists && len(s.items) >= s.limit {
		s.sweepLocked()
		if len(s.items) >= s.limit {
			return false
		}
	}
	s.items[key] = entry{value: value}
	return true
}

func (s *store) get(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	e, exists := s.items[key]
	if !exists || e.expired() {
		return "", false
	}
	return e.value, true
}

func (s *store) del(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, exists := s.items[key]
	delete(s.items, key)
	return exists && !e.expired()
}

func (s *store) expire(key string, seconds int32) bool {
	if seconds <= 0 {
		return s.del(key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	e, exists := s.items[key]
	now := time.Now()
	if !exists || (!e.expiresAt.IsZero() && !now.Before(e.expiresAt)) {
		return false
	}
	e.expiresAt = now.Add(time.Duration(seconds) * time.Second)
	s.items[key] = e
	s.scheduleSweep(e.expiresAt)
	return true
}

func (s *store) ttl(key string) int64 {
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
func (s *store) scheduleSweep(deadline time.Time) {
	if s.nextSweep.IsZero() || deadline.Before(s.nextSweep) {
		s.nextSweep = deadline
	}
}

func (s *store) sweepLocked() {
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

func (s *store) cleanExpired(stop <-chan struct{}) {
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
