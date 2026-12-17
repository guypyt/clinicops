package auth

import (
	"sync"
	"time"
)

const (
	maxAccountAttempts = 5
	maxGlobalAttempts  = 30
	maxTrackedAccounts = 1024
)

type loginWindow struct {
	start    time.Time
	attempts int
}

// LoginRateLimiter uses process-local fixed windows. Counts reset on restart
// and are independent across instances. Boundary bursts are possible, and a
// caller can deliberately exhaust either an account's or the global allowance.
type LoginRateLimiter struct {
	mu       sync.Mutex
	now      func() time.Time
	global   loginWindow
	accounts map[string]loginWindow
}

func NewLoginRateLimiter() *LoginRateLimiter {
	return &LoginRateLimiter{now: time.Now, accounts: make(map[string]loginWindow)}
}

func (l *LoginRateLimiter) allow(email string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Preserve the monotonic reading. A negative elapsed duration cannot
	// expire a window, even with a backwards-moving test clock.
	now := l.now()
	if now.Sub(l.global.start) >= time.Minute {
		l.global = loginWindow{}
	}
	if l.global.attempts >= maxGlobalAttempts {
		return false
	}

	for key, window := range l.accounts {
		if now.Sub(window.start) >= time.Minute {
			delete(l.accounts, key)
		}
	}
	account, exists := l.accounts[email]
	if account.attempts >= maxAccountAttempts || (!exists && len(l.accounts) >= maxTrackedAccounts) {
		return false
	}

	if account.attempts == 0 {
		account.start = now
	}
	if l.global.attempts == 0 {
		l.global.start = now
	}
	account.attempts++
	l.global.attempts++
	l.accounts[email] = account
	return true
}
