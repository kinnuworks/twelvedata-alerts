package daily

import (
	"context"
	"sync"
	"time"
	"tripwire/platform/twelvedata"
)

// cache keeps fetched data for a while and lets concurrent callers share one fetch, so a hundred
// traders with rules on AAPL cost one credit, not a hundred.
type cache[T any] struct {
	mu   sync.Mutex
	ttl  time.Duration
	max  int
	data map[string]*entry[T]
	now  func() time.Time
}

type entry[T any] struct {
	done chan struct{}
	val  T
	err  error
	at   time.Time
}

func newCache[T any](ttl time.Duration, max int) *cache[T] {
	return &cache[T]{ttl: ttl, max: max, data: map[string]*entry[T]{}, now: time.Now}
}

func (c *cache[T]) get(ctx context.Context, key string, fetch func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	e, ok := c.data[key]
	if ok {
		select {
		case <-e.done:
			if !e.keep(c.now(), c.ttl) {
				ok = false
			}
		default:
		}
	}
	if !ok {
		if len(c.data) >= c.max {
			c.evict()
		}
		e = &entry[T]{done: make(chan struct{})}
		c.data[key] = e
		c.mu.Unlock()
		e.val, e.err = fetch(context.WithoutCancel(ctx))
		e.at = c.now()
		close(e.done)
		return e.val, e.err
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		return e.val, e.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// fresh reports whether key holds a good value that is still in date, or a fetch in flight.
func (c *cache[T]) fresh(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.data[key]
	if !ok {
		return false
	}
	select {
	case <-e.done:
		return e.keep(c.now(), c.ttl)
	default:
		return true
	}
}

// put stores a value fetched elsewhere (a batch call).
func (c *cache[T]) put(key string, val T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.data) >= c.max {
		c.evict()
	}
	e := &entry[T]{done: make(chan struct{}), val: val, at: c.now()}
	close(e.done)
	c.data[key] = e
}

// evict drops finished entries that are past their time, or everything finished if none are.
func (c *cache[T]) evict() {
	now := c.now()
	for k, e := range c.data {
		select {
		case <-e.done:
			if now.Sub(e.at) > c.ttl {
				delete(c.data, k)
			}
		default:
		}
	}
	if len(c.data) >= c.max {
		for k, e := range c.data {
			select {
			case <-e.done:
				delete(c.data, k)
			default:
			}
		}
	}
}

// keep reports whether a finished entry can be served: a value, or a rejection by the API (an
// unknown symbol stays unknown), while it is in date. Other errors are fetched again.
func (e *entry[T]) keep(now time.Time, ttl time.Duration) bool {
	return (e.err == nil || twelvedata.Rejected(e.err)) && now.Sub(e.at) <= ttl
}
