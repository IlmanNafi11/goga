package registry

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// snapshot is one copy-on-write cache slot: a value tagged with the store
// generation it was loaded at, reloaded single-flight when the generation
// moves (plan v14 G3). It owns its own lock, so callers never hold the store's
// generation lock across a DB reload.
type snapshot[T any] struct {
	mu      sync.RWMutex
	value   T
	gen     uint64
	loaded  bool
	loading sync.Mutex // single-flight: one reload at a time

	// load fetches a fresh value; timeout bounds the load context.
	load func(ctx context.Context) (T, error)
	// timeout returns the bound for the load context; nil means the default.
	timeout func() time.Duration
	// failLog is the message logged when load fails, empty to stay silent.
	failLog string
	// nilOnFail makes a failed load return the zero value instead of the last
	// valid one (ProviderModelRefs returns nil when the DB read fails).
	nilOnFail bool
}

// get returns the value for generation gen, reloading first when the cached
// value is from an older generation. The value is shared read-only: a reload
// builds a new one and swaps it, so callers must not mutate it (O3).
func (c *snapshot[T]) get(gen uint64) T {
	c.mu.RLock()
	fresh, value := c.loaded && c.gen == gen, c.value
	c.mu.RUnlock()
	if fresh {
		return value
	}
	c.loading.Lock()
	defer c.loading.Unlock()

	c.mu.RLock()
	fresh, value = c.loaded && c.gen == gen, c.value
	c.mu.RUnlock()
	if fresh {
		return value // someone reloaded while we waited
	}

	timeout := defaultReloadTimeout
	if c.timeout != nil {
		timeout = c.timeout()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	next, err := c.load(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if c.failLog != "" {
			slog.Warn(c.failLog, "err", err)
		}
		if c.nilOnFail {
			return zeroValue[T]()
		}
		// Keep the last valid value; remember the failed generation so the
		// next request does not retry until Invalidate bumps it.
		c.gen, c.loaded = gen, true
		return c.value
	}
	c.value, c.gen, c.loaded = next, gen, true
	return next
}

func zeroValue[T any]() T {
	var v T
	return v
}

// reloadTimeoutValue returns the store's configured bound for a snapshot reload.
func (s *Store) reloadTimeoutValue() time.Duration {
	if s.reloadTimeout > 0 {
		return s.reloadTimeout
	}
	return defaultReloadTimeout
}

// generation returns the store's current cache generation.
func (s *Store) generationNow() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.generation
}
