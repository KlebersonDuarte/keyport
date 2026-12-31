package server

import "strings"

type commitRequest struct {
	mutation
	err error
}

type commitGroup struct {
	requests []*commitRequest
	done     chan struct{}
	err      error
}

// The first caller leads the group. While it waits for the previous sync,
// other clients join it. An idle writer never waits for more requests.
func (s *Store) submit(m mutation) error {
	l := s.log
	req := &commitRequest{mutation: m}
	l.queueMu.Lock()
	group := l.pending
	leader := group == nil
	if leader {
		group = &commitGroup{done: make(chan struct{})}
		l.pending = group
	}
	group.requests = append(group.requests, req)
	l.queueMu.Unlock()

	if leader {
		l.writer.Lock()
		l.queueMu.Lock()
		l.pending = nil
		l.queueMu.Unlock()

		group.err = s.commit(group.requests)
		close(group.done)
		l.writer.Unlock()
	} else {
		<-group.done
	}
	if group.err != nil {
		return group.err
	}
	return req.err
}

// The writer lock serializes all AOF mutations through publication.
// Stage only touched keys. An empty entry marks a deletion.
func (s *Store) commit(requests []*commitRequest) error {
	if s.log.err != nil {
		return s.log.err
	}
	s.mu.Lock()
	if len(s.items)+len(requests) > s.limit {
		s.sweepLocked()
	}
	size := len(s.items)
	staged := make(map[string]entry)
	var records strings.Builder
	setsOnly := true
	for _, req := range requests {
		old, ok := staged[req.key]
		if !ok {
			old = s.items[req.key]
		}
		next := entry{value: req.value}
		if req.value == "" {
			setsOnly = false
			next, req.err = req.changeExisting(old)
			if req.err != nil {
				continue
			}
			if next.value == "" {
				size--
			}
		} else if old.value == "" {
			if size >= s.limit {
				req.err = errFull
				continue
			}
			size++
		}
		staged[req.key] = next
		record, err := s.log.cipher.seal(encodeRecord(req.key, next))
		if err != nil {
			s.log.err = err
			s.mu.Unlock()
			return err
		}
		records.WriteString(record)
	}
	if records.Len() == 0 {
		s.mu.Unlock()
		return nil
	}

	// Readers may observe the previous state during blind writes. Keep
	// conditional changes locked so a renewal cannot appear to revive a key.
	if setsOnly {
		s.mu.Unlock()
	}
	err := s.log.append(records.String())
	if setsOnly {
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if err != nil {
		return err
	}
	for key, e := range staged {
		if e.value == "" {
			delete(s.items, key)
		} else {
			s.items[key] = e
			if !e.expiresAt.IsZero() {
				s.scheduleSweep(e.expiresAt)
			}
		}
	}
	return nil
}
