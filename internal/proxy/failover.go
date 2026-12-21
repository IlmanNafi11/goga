package proxy

import (
	"sync"
	"sync/atomic"
	"time"

	"goga/internal/registry"
)

// maxAttempts is the contract bound (O1): total upstream tries, pre-first-byte.
const maxAttempts = 3

// defaultCooldown keeps a connection that just failed out of rotation for a
// while; error-only failover (ADR-3) has no prober to bring it back early.
const defaultCooldown = 30 * time.Second

// failover owns the in-memory selection state: a round-robin cursor and a
// per-connection cooldown map. No DB, no locks held across a request.
type failover struct {
	mu        sync.Mutex
	rr        uint64
	cooldown  map[int64]time.Time
	cooldownT time.Duration
	now       func() time.Time
}

func newFailover(cooldown time.Duration) *failover {
	if cooldown <= 0 {
		cooldown = defaultCooldown
	}
	return &failover{cooldown: make(map[int64]time.Time), cooldownT: cooldown, now: time.Now}
}

// order returns the candidate connections for one request: round-robin start,
// cooled-down connections last (kept as a last resort so traffic never stops
// entirely when every connection is cooling).
func (f *failover) order(conns []registry.Connection) []registry.Connection {
	n := len(conns)
	if n == 0 {
		return nil
	}
	start := int(atomic.AddUint64(&f.rr, 1)-1) % n

	f.mu.Lock()
	now := f.now()
	until := make(map[int64]time.Time, len(f.cooldown))
	for id, t := range f.cooldown {
		if now.Before(t) {
			until[id] = t
		} else {
			delete(f.cooldown, id)
		}
	}
	f.mu.Unlock()

	out := make([]registry.Connection, 0, n)
	hot := make([]registry.Connection, 0, n)
	for i := range n {
		c := conns[(start+i)%n]
		if _, cooling := until[c.ID]; cooling {
			hot = append(hot, c)
		} else {
			out = append(out, c)
		}
	}
	return append(out, hot...)
}

// fail records a failed attempt; the connection leaves rotation for cooldown.
func (f *failover) fail(connID int64) {
	f.mu.Lock()
	f.cooldown[connID] = f.now().Add(f.cooldownT)
	f.mu.Unlock()
}

// succeed clears any cooldown: the connection just proved healthy.
func (f *failover) succeed(connID int64) {
	f.mu.Lock()
	delete(f.cooldown, connID)
	f.mu.Unlock()
}
