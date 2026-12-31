package proxy

import (
	"sync"
	"time"

	"goga/internal/registry"
	"goga/pkg/weighted"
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
	// Reused scratch buffers, guarded by mu: the live-connection membership set
	// and the id/weight slices handed to weighted.PickIndex. Nothing here is
	// allocated per request (#30).
	liveScratch   map[int64]bool
	idsScratch    []int64
	weightScratch []int
	keptScratch   []registry.Connection
	outScratch    []registry.Connection
}

func newFailover(cooldown time.Duration) *failover {
	if cooldown <= 0 {
		cooldown = defaultCooldown
	}
	return &failover{weights: make(map[int64]int), cooldown: make(map[int64]time.Time), cooldownT: cooldown, now: time.Now,
		liveScratch: make(map[int64]bool, 64), idsScratch: make([]int64, 0, 64), weightScratch: make([]int, 0, 64),
		outScratch: make([]registry.Connection, 0, 64)}
}

// orderEach yields the candidate connections for one request: the first
// candidate is chosen by smooth weighted round-robin proportional to
// connection weight (ADR-8; weight <= 0 is treated as 1), the rest follow in
// input order, and cooled-down connections go last (kept as a last resort so
// traffic never stops entirely when every connection is cooling). Cooled-down
// connections are skipped before weight is accumulated, so a dead connection
// cannot earn a turn while it is out of rotation.
//
// keep filters conns to the connections this request may use (nil keeps all);
// the filter runs inside the loop, so no subset slice is built per request
// (plan v14 G13). fn runs while the lock is held and must not call back into f.
func (f *failover) orderEach(conns []registry.Connection, live []registry.Connection, keep func(registry.Connection) bool, fn func(registry.Connection)) {
	if len(conns) == 0 {
		return
	}

	f.mu.Lock()
	clear(f.liveScratch)
	for _, c := range live {
		f.liveScratch[c.ID] = true
	}
	now := f.now()
	for id, t := range f.cooldown {
		if !now.Before(t) {
			delete(f.cooldown, id)
		}
	}
	kept := f.keptScratch[:0]
	for _, c := range conns {
		if keep == nil || keep(c) {
			kept = append(kept, c)
		}
	}
	f.keptScratch = kept
	n := len(kept)
	if n == 0 {
		f.mu.Unlock()
		return
	}
	ids := f.idsScratch[:0]
	weights := f.weightScratch[:0]
	for _, c := range kept {
		ids = append(ids, c.ID)
		weights = append(weights, c.Weight)
	}
	f.idsScratch, f.weightScratch = ids, weights
	first := weighted.PickIndex(ids, weights, f.liveScratch, f.weights, func(id int64) bool {
		_, cooling := f.cooldown[id]
		return cooling
	})
	if first < 0 {
		// Every connection is cooling: keep them all as a last resort in input
		// order and preserve rotation.
		first = 0
	}
	// Cooled connections go to the tail in input order, hot ones to the head,
	// filling a reused buffer so a request allocates nothing (plan v13 E8).
	out := f.outScratch[:0]
	if cap(out) < n {
		out = make([]registry.Connection, n)
	} else {
		out = out[:n]
	}
	head, tail := 0, n
	for i := range n {
		c := kept[(first+i)%n]
		if _, cooling := f.cooldown[c.ID]; cooling {
			tail--
			out[tail] = c
		} else {
			out[head] = c
			head++
		}
	}
	f.outScratch = out
	for _, c := range out {
		fn(c)
	}
	f.mu.Unlock()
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
