package main

import (
	"sync"
	"time"
)

// A source gets loginFailuresBefore wrong guesses, then a lockout of
// loginWindow. Each further lockout from the same source doubles, up to
// maxLoginLock. Only the guessing source is slowed: other LAN clients,
// including the administrator, are never locked out by someone else's
// failures (v3.0.x had a shared budget that let one client block everyone).
const (
	loginWindow         = 30 * time.Second
	maxLoginLock        = 10 * time.Minute
	loginFailuresBefore = 5
	loginStrikeMemory   = time.Hour
	maxLoginSources     = 256
)

type loginSource struct {
	failures    int
	strikes     int
	lockedUntil time.Time
	lastSeen    time.Time
}

type loginBudget struct {
	mu      sync.Mutex
	entries map[string]*loginSource
}

func lockDuration(strikes int) time.Duration {
	d := loginWindow
	for i := 0; i < strikes && d < maxLoginLock; i++ {
		d *= 2
	}
	if d > maxLoginLock {
		d = maxLoginLock
	}
	return d
}

// attempt checks and debits under one lock, so parallel wrong guesses cannot
// bypass the limit. While a source is locked, check is not called at all.
func (b *loginBudget) attempt(source string, now time.Time, check func() bool) (ok, limited bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries == nil {
		b.entries = make(map[string]*loginSource)
	}
	for key, e := range b.entries {
		if now.Sub(e.lastSeen) > loginStrikeMemory && !now.Before(e.lockedUntil) {
			delete(b.entries, key)
		}
	}
	e := b.entries[source]
	if e == nil {
		for len(b.entries) >= maxLoginSources {
			var oldest string
			var oldestSeen time.Time
			first := true
			for key, other := range b.entries {
				if first || other.lastSeen.Before(oldestSeen) {
					oldest, oldestSeen, first = key, other.lastSeen, false
				}
			}
			delete(b.entries, oldest)
		}
		e = &loginSource{}
		b.entries[source] = e
	}
	e.lastSeen = now
	if now.Before(e.lockedUntil) {
		return false, true
	}
	if check() {
		delete(b.entries, source)
		return true, false
	}
	e.failures++
	if e.failures >= loginFailuresBefore {
		e.lockedUntil = now.Add(lockDuration(e.strikes))
		e.strikes++
		e.failures = 0
	}
	return false, false
}

// retryAfter reports how long a locked source still has to wait.
func (b *loginBudget) retryAfter(source string, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.entries[source]; e != nil && now.Before(e.lockedUntil) {
		return e.lockedUntil.Sub(now)
	}
	return 0
}
