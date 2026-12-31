package server

import "sync"

type store struct {
	mu    sync.RWMutex
	items map[string]string
	limit int
}

func newStore(limit int) *store {
	return &store{items: make(map[string]string), limit: limit}
}

func (s *store) set(key, value string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.items[key]; !exists && len(s.items) >= s.limit {
		return false
	}
	s.items[key] = value
	return true
}

func (s *store) get(key string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	value, exists := s.items[key]
	return value, exists
}

func (s *store) del(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.items[key]; !exists {
		return false
	}
	delete(s.items, key)
	return true
}
