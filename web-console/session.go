package main

import (
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"
)

const (
	sessionTTL  = 24 * time.Hour
	maxSessions = 128
)

// sessionStore keeps server-side web sessions. Unlike a stateless signed
// cookie, a session can be revoked immediately on logout or when the password
// settings change. Only a SHA-256 of each random token is held in memory, so a
// memory dump or log never exposes a usable cookie value. Sessions are not
// persisted: restarting the service signs everyone out.
type sessionStore struct {
	mu    sync.Mutex
	items map[[32]byte]time.Time
}

func sessionKey(token string) ([32]byte, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		return [32]byte{}, false
	}
	return sha256.Sum256(raw), true
}

// create registers a new session and returns the cookie token for it.
func (s *sessionStore) create(now time.Time) string {
	raw := randomBytes(32)
	key := sha256.Sum256(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = make(map[[32]byte]time.Time)
	}
	for k, expires := range s.items {
		if !now.Before(expires) {
			delete(s.items, k)
		}
	}
	for len(s.items) >= maxSessions {
		var oldest [32]byte
		var oldestExpiry time.Time
		first := true
		for k, expires := range s.items {
			if first || expires.Before(oldestExpiry) {
				oldest, oldestExpiry, first = k, expires, false
			}
		}
		delete(s.items, oldest)
	}
	s.items[key] = now.Add(sessionTTL)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (s *sessionStore) valid(token string, now time.Time) bool {
	key, ok := sessionKey(token)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	expires, found := s.items[key]
	if !found {
		return false
	}
	if !now.Before(expires) {
		delete(s.items, key)
		return false
	}
	return true
}

func (s *sessionStore) revoke(token string) {
	if key, ok := sessionKey(token); ok {
		s.mu.Lock()
		delete(s.items, key)
		s.mu.Unlock()
	}
}

// revokeAll signs every browser out; used after any password setting change.
func (s *sessionStore) revokeAll() {
	s.mu.Lock()
	s.items = nil
	s.mu.Unlock()
}
