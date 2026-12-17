package auth

import (
	"net/netip"
	"sync"
	"time"
)

type peerWindow struct {
	start time.Time
	count int
}

// IPLimiter is shared by login handlers in one process and resets on restart.
// Fixed windows allow boundary bursts. NAT and proxies share a quota, and
// exhausting the tracker denies new peers until an entry expires. Deployments
// behind proxies need trusted address resolution or rate limiting at the edge.
type IPLimiter struct {
	mu    sync.Mutex
	now   func() time.Time
	peers map[netip.Addr]peerWindow
}

func NewIPLimiter() *IPLimiter {
	return &IPLimiter{now: time.Now, peers: make(map[netip.Addr]peerWindow)}
}

// Only the direct network peer is trusted. Never consult forwarding headers.
func peerIP(remote string) (netip.Addr, error) {
	peer, err := netip.ParseAddrPort(remote)
	if err != nil {
		return netip.Addr{}, err
	}
	return peer.Addr().WithZone("").Unmap(), nil
}

func (l *IPLimiter) allow(ip netip.Addr) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	w, ok := l.peers[ip]
	if !ok || now.Sub(w.start) >= time.Minute {
		if !ok && len(l.peers) >= 1024 {
			for key, old := range l.peers {
				if now.Sub(old.start) >= time.Minute {
					delete(l.peers, key)
				}
			}
			if len(l.peers) >= 1024 {
				return false
			}
		}
		w = peerWindow{start: now}
	}
	if w.count >= 20 {
		return false
	}
	w.count++
	l.peers[ip] = w
	return true
}
