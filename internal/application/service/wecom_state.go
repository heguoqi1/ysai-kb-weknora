package service

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

// wecomStateStore holds the single-use state values handed out with a WeCom
// login URL. A state is accepted at most once and only before it expires.
type wecomStateStore struct {
	mu     sync.Mutex
	ttl    time.Duration
	states map[string]time.Time
}

// newWeComStateStore builds an in-memory store whose states live for ttl.
func newWeComStateStore(ttl time.Duration) *wecomStateStore {
	return &wecomStateStore{ttl: ttl, states: make(map[string]time.Time)}
}

// Issue returns a fresh random state and drops entries that already expired.
func (s *wecomStateStore) Issue() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("wecom state: %w", err)
	}
	state := base64.RawURLEncoding.EncodeToString(buf)

	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for issued, exp := range s.states {
		if !now.Before(exp) {
			delete(s.states, issued)
		}
	}
	s.states[state] = now.Add(s.ttl)
	return state, nil
}

// Consume reports whether state was issued and has not expired, and removes
// it so the same state cannot be used a second time.
func (s *wecomStateStore) Consume(state string) bool {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.states[state]
	if !ok || !now.Before(exp) {
		return false
	}
	delete(s.states, state)
	return true
}
