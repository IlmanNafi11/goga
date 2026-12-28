package proxy

import (
	"sync"
	"time"

	"goga/internal/registry"
)

// maxAttempts is the contract bound (O1): total upstream tries, pre-first-byte.
const maxAttempts = 3

// defaultCooldown keeps a connection that just failed out of rotation for a
// while; error-only failover (ADR-3) has no prober to bring it back early.
const defaultCooldown = 30 * time.Second

// failover owns the in-memory selection state: smooth weighted round-robin
// state per connection and a per-connection cooldown map. No DB, no locks held
// across a request.
type failover struct {
	mu        sync.Mutex
	weights   map[int64]int // current weight for smooth weighted round-robin (ADR-8)
	cooldown  map[int64]time.Time
	cooldownT time.Duration
	now       func() time.Time
}

func newFailover(cooldown time.Duration) *failover {
	if cooldown <= 0 {
		cooldown = defaultCooldown
	}
	return &failover{weights: make(map[int64]int), cooldown: make(map[int64]time.Time), cooldownT: cooldown, now: time.Now}
}

// order returns the candidate connections for one request: the first candidate
// is chosen by smooth weighted round-robin proportional to connection weight
// (ADR-8; weight <= 0 is treated as 1), the rest follow in input order, and
// cooled-down connections go last (kept as a last resort so traffic never stops
// entirely when every connection is cooling). Cooled-down connections are
// skipped before weight is accumulated, so a dead connection cannot earn a
// turn while it is out of rotation.
func (f *failover) order(conns []registry.Connection, live []registry.Connection) []registry.Connection {
	n := len(conns)
	if n == 0 {
		return nil
	}

	f.mu.Lock()
	if len(f.weights) > 0 {
		livemap := make(map[int64]struct{}, len(live))
		for _, c := range live {
			livemap[c.ID] = struct{}{}
		}
		for id := range f.weights {
			if _, ok := livemap[id]; !ok {
				delete(f.weights, id)
			}
		}
	}
	now := f.now()
	until := make(map[int64]time.Time, len(f.cooldown))
	for id, t := range f.cooldown {
		if now.Before(t) {
			until[id] = t
		} else {
			delete(f.cooldown, id)
		}
	}

	first := -1
	best := 0
	total := 0
	for i, c := range conns {
		w := c.Weight
		if w <= 0 {
			w = 1
		}
		f.weights[c.ID] += w
		total += w
		if _, cooling := until[c.ID]; cooling {
			continue // cooled-down connections go last, but keep their weight state
		}
		if first == -1 || f.weights[c.ID] > best {
			first = i
			best = f.weights[c.ID]
		}
	}
	if first >= 0 {
		f.weights[conns[first].ID] -= total
	} else {
		// Every connection is cooling: keep them all as a last resort in input
		// order and preserve rotation.
		first = 0
	}
	f.mu.Unlock()

	out := make([]registry.Connection, 0, n)
	hot := make([]registry.Connection, 0, n)
	for i := range n {
		c := conns[(first+i)%n]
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
