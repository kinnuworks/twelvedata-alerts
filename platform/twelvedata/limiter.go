package twelvedata

import (
	"context"
	"sync"
	"time"
)

// Limiter spends a fixed number of API credits per wall-clock minute, the way Twelve Data counts
// them: the quota is restored at the start of each minute.
type Limiter struct {
	mu        sync.Mutex
	perMinute int
	minute    int64
	used      int
	now       func() time.Time
	total     int64
}

// NewLimiter allows perMinute credits in each minute.
func NewLimiter(perMinute int) *Limiter {
	return &Limiter{perMinute: perMinute, now: time.Now}
}

type priorityKey struct{}

// WithPriority marks calls made with ctx as interactive (a trader waiting on a backtest): they may
// use the whole minute, while background work leaves Reserve credits free for them.
func WithPriority(ctx context.Context) context.Context {
	return context.WithValue(ctx, priorityKey{}, true)
}

// Reserve is how many credits each minute background work leaves for interactive calls.
const Reserve = 60

// Take blocks until n credits are available in the current minute, or ctx ends.
func (l *Limiter) Take(ctx context.Context, n int) error {
	limit := l.perMinute - Reserve
	if p, _ := ctx.Value(priorityKey{}).(bool); p || limit < 1 {
		limit = l.perMinute
	}
	for {
		l.mu.Lock()
		now := l.now()
		m := now.Unix() / 60
		if m != l.minute {
			l.minute, l.used = m, 0
		}
		if l.used+n <= limit {
			l.used += n
			l.total += int64(n)
			l.mu.Unlock()
			return nil
		}
		wait := time.Unix((m+1)*60, 0).Sub(now)
		l.mu.Unlock()
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// Exhaust marks the current minute as spent (after a 429), so every caller waits for the next one.
func (l *Limiter) Exhaust() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.minute = l.now().Unix() / 60
	l.used = l.perMinute
}

// Observe takes the server's own count of the minute's credits (the api-credits-used header).
// Other processes may share the key, so the larger count wins.
func (l *Limiter) Observe(used int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if m := l.now().Unix() / 60; m != l.minute {
		l.minute, l.used = m, 0
	}
	l.used = max(l.used, used)
}

// Stats reports credits used this minute and since start.
func (l *Limiter) Stats() (thisMinute int, total int64, perMinute int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now().Unix()/60 != l.minute {
		return 0, l.total, l.perMinute
	}
	return l.used, l.total, l.perMinute
}

// UntilNextMinute is how long until the quota is restored.
func (l *Limiter) UntilNextMinute() time.Duration {
	now := l.now()
	return time.Unix((now.Unix()/60+1)*60, 0).Sub(now)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
