package auth

import (
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIPLimiterWindows(t *testing.T) {
	l := NewIPLimiter()
	start := time.Unix(1000, 0)
	now := start
	l.now = func() time.Time { return now }
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	for range 20 {
		if !l.allow(a) {
			t.Fatal("rejected early")
		}
	}
	now = start.Add(-time.Hour)
	if l.allow(a) {
		t.Fatal("backwards clock reset window")
	}
	now = start.Add(30 * time.Second)
	for range 20 {
		if !l.allow(b) {
			t.Fatal("independent IP rejected")
		}
	}
	now = start.Add(time.Minute - time.Nanosecond)
	if l.allow(a) {
		t.Fatal("premature reset")
	}
	now = start.Add(time.Minute)
	if !l.allow(a) || l.allow(b) {
		t.Fatal("incorrect window boundary")
	}
	now = start.Add(90 * time.Second)
	if !l.allow(b) {
		t.Fatal("second window did not reset")
	}
}

func TestIPLimiterCapacity(t *testing.T) {
	l := NewIPLimiter()
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	first := netip.MustParseAddr("2001:db8::")
	if !l.allow(first) {
		t.Fatal("first peer denied")
	}
	now = now.Add(time.Second)
	next := first.Next()
	for range 1023 {
		if !l.allow(next) {
			t.Fatal("tracker filled prematurely")
		}
		next = next.Next()
	}
	if l.allow(next) || !l.allow(first) || len(l.peers) != 1024 {
		t.Fatal("incorrect full tracker handling")
	}
	for ip := first; ip != next; ip = ip.Next() {
		if _, ok := l.peers[ip]; !ok {
			t.Fatal("active IP evicted")
		}
	}
	now = now.Add(59 * time.Second)
	if !l.allow(next) || len(l.peers) != 1024 || l.allow(first) {
		t.Fatal("expired peer cleanup failed")
	}
}

func TestIPLimiterConcurrent(t *testing.T) {
	l := NewIPLimiter()
	l.now = func() time.Time { return time.Unix(1000, 0) }
	start := make(chan struct{})
	var wg sync.WaitGroup
	var admitted atomic.Int32
	for range 100 {
		wg.Go(func() {
			<-start
			if l.allow(netip.MustParseAddr("192.0.2.1")) {
				admitted.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if admitted.Load() != 20 {
		t.Fatalf("admitted %d of 100", admitted.Load())
	}
	t.Log("20 of 100 concurrent requests admitted")
}

func TestIPLimiterTransport(t *testing.T) {
	h, f := testHandler(t)
	for _, remote := range []string{"", "192.0.2.1", "bad:123", "[::1]:65536", "1.2.3.4:x"} {
		r := authRequest("login", validBody)
		r.RemoteAddr = remote
		checkFailure(t, serveAuth(h, r), 400, "invalid request")
	}
	if f.calls != 0 || len(h.limiter.peers) != 0 {
		t.Fatal("invalid peer reached limiter or service")
	}
	for i := range 20 {
		r := authRequest("login", validBody)
		r.RemoteAddr = fmt.Sprintf("192.0.2.1:%d", 1000+i)
		f.err = nil
		switch i {
		case 0:
			r.Header.Del("Content-Type")
			checkFailure(t, serveAuth(h, r), 415, "unsupported media type")
		case 1:
			r.Body = authRequest("login", "{").Body
			checkFailure(t, serveAuth(h, r), 400, "invalid request")
		case 2:
			r.Body = authRequest("login", strings.Repeat("x", 8193)).Body
			if serveAuth(h, r).Code != 413 {
				t.Fatal("expected 413")
			}
		case 3:
			f.err = ErrInvalidCredentials
			checkFailure(t, serveAuth(h, r), 401, "invalid credentials")
		default:
			if serveAuth(h, r).Code != 200 {
				t.Fatal("admitted login failed")
			}
		}
	}
	other, err := NewHandler(f, ProductionHTTPS, testOrigin, h.limiter)
	if err != nil {
		t.Fatal("shared limiter rejected")
	}
	r := authRequest("login", "")
	r.RemoteAddr = "[::ffff:192.0.2.1]:443"
	r.Header.Set("Forwarded", "for=192.0.2.2")
	r.Header.Set("X-Forwarded-For", "192.0.2.3")
	r.Header.Set("X-Real-IP", "192.0.2.4")
	r.Header.Del("Content-Type")
	checkFailure(t, serveAuth(other, r), 429, "too many requests")
	if f.calls != 17 || len(h.limiter.peers) != 1 {
		t.Fatal("unexpected admissions or service calls")
	}
	logout := authRequest("logout", "")
	logout.RemoteAddr = r.RemoteAddr
	logout.Header.Set("Cookie", productionName+"="+tokenVector)
	if serveAuth(other, logout).Code != 204 || f.calls != 18 {
		t.Fatal("logout blocked by login quota")
	}
	for _, remote := range []string{"[2001:db8::1]:80", "[2001:0db8:0:0:0:0:0:1]:81"} {
		r := authRequest("login", validBody)
		r.RemoteAddr = remote
		if serveAuth(h, r).Code != 200 {
			t.Fatal("valid IPv6 peer rejected")
		}
	}
	if len(h.limiter.peers) != 2 || h.limiter.peers[netip.MustParseAddr("2001:db8::1")].count != 2 {
		t.Fatal("IPv6 normalization failed")
	}
}
