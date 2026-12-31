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
	err     error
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
	value, _ := c.getErr(gen)
	return value
}

// getErr is get plus the load error of this generation, for callers that
// report a failed reload instead of serving the last valid value.
func (c *snapshot[T]) getErr(gen uint64) (T, error) {
	c.mu.RLock()
	fresh, value, err := c.loaded && c.gen == gen, c.value, c.err
	c.mu.RUnlock()
	if fresh {
		return value, err
	}
	c.loading.Lock()
	defer c.loading.Unlock()

	c.mu.RLock()
	fresh, value, err = c.loaded && c.gen == gen, c.value, c.err
	c.mu.RUnlock()
	if fresh {
		return value, err // someone reloaded while we waited
	}

	timeout := defaultReloadTimeout
	if c.timeout != nil {
		timeout = c.timeout()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	next, loadErr := c.load(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	if loadErr != nil {
		if c.failLog != "" {
			slog.Warn(c.failLog, "err", loadErr)
		}
		// Remember the failed generation so the next request does not retry
		// until Invalidate bumps it; the last valid value is kept.
		c.gen, c.loaded, c.err = gen, true, loadErr
		if c.nilOnFail {
			return zeroValue[T](), loadErr
		}
		return c.value, loadErr
	}
	c.value, c.gen, c.loaded, c.err = next, gen, true, nil
	return next, nil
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
