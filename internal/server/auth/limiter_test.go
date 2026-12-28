package auth

import (
	"strconv"
	"testing"
	"time"
)

// Перебор множества логинов не должен занимать память навсегда.
func TestLimiterForgetsOldLogins(t *testing.T) {
	now := time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })

	for i := range sweepSize {
		l.allow(strconv.Itoa(i))
	}

	if len(l.full) != sweepSize {
		t.Fatalf("the limiter remembers %d logins, want %d", len(l.full), sweepSize)
	}

	now = now.Add(loginInterval)
	l.allow("one more")

	if len(l.full) != 1 {
		t.Errorf("the limiter remembers %d logins after a pause, want 1", len(l.full))
	}
}

func TestLimiterRefillsGradually(t *testing.T) {
	now := time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)
	l := newLimiter(func() time.Time { return now })

	for range loginBurst {
		if !l.allow("alice") {
			t.Fatal("an attempt within the burst was rejected")
		}
	}

	// Отклонённые попытки не отодвигают момент, когда можно будет войти.
	for range 100 {
		if l.allow("alice") {
			t.Fatal("an attempt over the burst was accepted")
		}
	}

	now = now.Add(2 * loginInterval)

	allowed := 0
	for range loginBurst {
		if l.allow("alice") {
			allowed++
		}
	}

	if allowed != 2 {
		t.Errorf("%d attempts are allowed after two intervals, want 2", allowed)
	}
}
