package service

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"time"
)

// wecomStateStoreMaxEntries caps how many live states the store holds, so a
// caller that keeps asking for login URLs cannot grow it without bound.
const wecomStateStoreMaxEntries = 4096

// ErrWeComStateStoreFull is returned by Issue when the store already holds
// wecomStateStoreMaxEntries states that have not expired yet.
var ErrWeComStateStoreFull = errors.New("wecom state store is full")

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
// When the store still holds wecomStateStoreMaxEntries live states it adds
// nothing and returns ErrWeComStateStoreFull.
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
	if len(s.states) >= wecomStateStoreMaxEntries {
		return "", ErrWeComStateStoreFull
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
