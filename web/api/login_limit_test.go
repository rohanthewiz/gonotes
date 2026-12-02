package api

import (
	"testing"
	"time"
)

// N-070: failed logins are throttled per client and per client+name; a
// success clears the name's count; failures age out of the window.
func TestLoginLimiter(t *testing.T) {
	l := newLoginLimiter()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	for i := 0; i < loginFailuresPerUser; i++ {
		if b, _ := l.blocked("1.2.3.4", "alice"); b {
			t.Fatalf("blocked after %d failures", i)
		}
		l.fail("1.2.3.4", "alice")
	}
	b, wait := l.blocked("1.2.3.4", "alice")
	if !b || wait <= 0 || wait > loginWindow {
		t.Fatalf("after %d failures: blocked=%v wait=%v", loginFailuresPerUser, b, wait)
	}
	// Another client is not locked out of alice's account by this one.
	if b, _ := l.blocked("5.6.7.8", "ALICE"); b {
		t.Error("another address was blocked for the same name")
	}
	// Names are compared without case.
	if b, _ := l.blocked("1.2.3.4", "Alice"); !b {
		t.Error("a change of case escaped the limit")
	}

	// The window slides: once the oldest failure ages out, one more try.
	now = now.Add(loginWindow + time.Second)
	if b, _ := l.blocked("1.2.3.4", "alice"); b {
		t.Error("still blocked after the window passed")
	}

	// A success clears the name's failures for that client.
	l.fail("1.2.3.4", "bob")
	l.succeed("1.2.3.4", "bob")
	if n := len(l.failures[userKey("1.2.3.4", "bob")]); n != 0 {
		t.Errorf("%d failures left for bob after a success", n)
	}

	// The per-address budget caps guessing across names.
	l2 := newLoginLimiter()
	l2.now = l.now
	for i := 0; i < loginFailuresPerAddr; i++ {
		l2.fail("9.9.9.9", "user"+string(rune('a'+i)))
	}
	if b, _ := l2.blocked("9.9.9.9", "fresh-name"); !b {
		t.Error("per-address budget not enforced")
	}
}
