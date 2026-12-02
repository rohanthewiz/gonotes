package api

import (
	"strings"
	"sync"
	"time"
)

// login_limit.go throttles password guessing at POST /api/v1/auth/login.
//
// Only FAILED attempts count, so a person who types their password right is
// never slowed, and a spoke that logs in every cycle costs nothing. Two
// budgets apply, each over a sliding window:
//
//	per client address            loginFailuresPerAddr  (20 per 15 min)
//	per client address + username loginFailuresPerUser  (5 per 15 min)
//
// The second is the tight one: it stops guessing at one account. It is
// keyed by address as well as name so that a stranger cannot lock the owner
// out of their own account by failing on purpose; they only lock out
// themselves. The first caps one client spreading guesses across names.
// Once a budget is spent the answer is 429 with Retry-After until its oldest
// failure ages out of the window. A success clears that client's failures
// for that name.
//
// State is in memory: a restart forgets it, which is acceptable for a
// throttle (it bounds the rate, not the total), and it needs nothing stored.
const (
	loginWindow          = 15 * time.Minute
	loginFailuresPerAddr = 20
	loginFailuresPerUser = 5
)

type loginLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time // key → failure times, oldest first
	now      func() time.Time       // replaceable in tests
}

var loginLimits = newLoginLimiter()

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{failures: map[string][]time.Time{}, now: time.Now}
}

func addrKey(addr string) string       { return "addr:" + addr }
func userKey(addr, user string) string { return "user:" + addr + "|" + strings.ToLower(user) }

// prune drops failures older than the window and returns what is left.
// Caller holds mu.
func (l *loginLimiter) prune(key string, now time.Time) []time.Time {
	times := l.failures[key]
	i := 0
	for i < len(times) && now.Sub(times[i]) >= loginWindow {
		i++
	}
	times = times[i:]
	if len(times) == 0 {
		delete(l.failures, key)
		return nil
	}
	l.failures[key] = times
	return times
}

// blocked reports whether a login from addr for user must be refused now,
// and if so for how long.
func (l *loginLimiter) blocked(addr, user string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for _, c := range []struct {
		key   string
		limit int
	}{{addrKey(addr), loginFailuresPerAddr}, {userKey(addr, user), loginFailuresPerUser}} {
		times := l.prune(c.key, now)
		if len(times) >= c.limit {
			if w := loginWindow - now.Sub(times[len(times)-c.limit]); w > wait {
				wait = w
			}
		}
	}
	return wait > 0, wait
}

// fail records a failed attempt against both budgets.
func (l *loginLimiter) fail(addr, user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, key := range []string{addrKey(addr), userKey(addr, user)} {
		l.failures[key] = append(l.prune(key, now), now)
	}
	// Bound memory against a flood of distinct addresses: when the map is
	// large, drop every key whose failures have all aged out.
	if len(l.failures) > 10000 {
		for key := range l.failures {
			l.prune(key, now)
		}
	}
}

// succeed clears the per-name budget for this client after a good password.
// The per-address budget is left alone: one right answer should not refund
// a client's guesses at other names.
func (l *loginLimiter) succeed(addr, user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, userKey(addr, user))
}
