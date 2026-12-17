package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoginRateLimiterWindows(t *testing.T) {
	now := time.Unix(1000, 0)
	start := now
	l := NewLoginRateLimiter()
	l.now = func() time.Time { return now }
	for range 5 {
		if !l.allow("a") {
			t.Fatal("account rejected too early")
		}
	}
	now = start.Add(-time.Hour)
	if l.allow("a") {
		t.Fatal("backwards clock reset active window")
	}
	now = start.Add(30 * time.Second)
	for range 5 {
		if !l.allow("b") {
			t.Fatal("another account should have its own allowance")
		}
	}
	now = start.Add(time.Minute - time.Nanosecond)
	if l.allow("a") || l.global.attempts != 10 {
		t.Fatal("rejected account attempt changed counters")
	}
	now = start.Add(time.Minute)
	if l.allow("b") || !l.allow("a") || l.global.attempts != 1 {
		t.Fatal("windows did not reset independently on admission")
	}
	now = start.Add(90 * time.Second)
	if !l.allow("b") || l.global.attempts != 2 {
		t.Fatal("second account failed to reset at its own boundary")
	}
}

func TestLoginRateLimiterGlobal(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLoginRateLimiter()
	l.now = func() time.Time { return now }
	for i := range 30 {
		if !l.allow(fmt.Sprint(i)) {
			t.Fatal("global allowance exhausted too early")
		}
	}
	now = now.Add(time.Minute - time.Nanosecond)
	if l.allow("new") || l.allow("0") || len(l.accounts) != 30 || l.accounts["0"].attempts != 1 {
		t.Fatal("global rejection consumed account capacity")
	}
	now = now.Add(time.Nanosecond)
	if !l.allow("new") || len(l.accounts) != 1 || l.global.attempts != 1 {
		t.Fatal("global boundary or expired entry cleanup failed")
	}
}

func TestLoginRateLimiterCapacity(t *testing.T) {
	now := time.Unix(1000, 0)
	l := NewLoginRateLimiter()
	l.now = func() time.Time { return now }
	// The global rate normally bounds the live map well below this hard cap.
	for i := range 1024 {
		l.accounts[fmt.Sprint(i)] = loginWindow{start: now, attempts: 1}
	}
	if l.allow("new") || l.global.attempts != 0 || !l.allow("0") || l.accounts["0"].attempts != 2 {
		t.Fatal("full tracker should deny only new accounts")
	}
	for i := range 1024 {
		if _, ok := l.accounts[fmt.Sprint(i)]; !ok {
			t.Fatal("active account was evicted")
		}
	}
	l.accounts["1"] = loginWindow{start: now.Add(-time.Minute), attempts: 1}
	if !l.allow("new") || len(l.accounts) != 1024 {
		t.Fatal("expired entry did not free its slot")
	}
}

func TestLoginRateLimiterConcurrent(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys int
		want int32
	}{
		{"same account", 1, 5},
		{"distinct accounts", 100, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := NewLoginRateLimiter()
			l.now = func() time.Time { return time.Unix(1000, 0) }
			var wg sync.WaitGroup
			var admitted atomic.Int32
			start := make(chan struct{})
			for i := range 100 {
				wg.Go(func() {
					<-start
					if l.allow(fmt.Sprint(i % tc.keys)) {
						admitted.Add(1)
					}
				})
			}
			close(start)
			wg.Wait()
			if admitted.Load() != tc.want || int32(l.global.attempts) != tc.want {
				t.Fatal("unexpected concurrent admission count")
			}
		})
	}
}
