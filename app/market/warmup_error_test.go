package market

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"tripwire/platform/twelvedata"
)

// failingHistory answers every warm-up with err and counts the calls.
type failingHistory struct {
	calls atomic.Int32
	err   error
}

func (f *failingHistory) Closes(context.Context, string, string) ([]Close, error) {
	f.calls.Add(1)
	return nil, f.err
}

// A symbol the API rejects (400/404) must not be asked for again every minute: a rule full of
// made-up symbols would otherwise spend the whole credit budget forever.
func TestWarmUpBacksOffOnRejectedSymbols(t *testing.T) {
	prevErr, prevBad := WarmUpRetryAfterError, WarmUpRetryRejected
	WarmUpRetryAfterError, WarmUpRetryRejected = 20*time.Millisecond, time.Hour
	defer func() { WarmUpRetryAfterError, WarmUpRetryRejected = prevErr, prevBad }()

	for _, c := range []struct {
		name    string
		err     error
		atMost  int32
		atLeast int32
	}{
		{"rejected symbol", &twelvedata.APIError{Code: 400, Message: "symbol not found"}, 1, 1},
		{"server trouble", &twelvedata.APIError{Code: 500, Message: "try later"}, 4, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			hist := &failingHistory{err: c.err}
			h := startWith(t, filepath.Join(t.TempDir(), "w.db"), hist)
			defer h.stop()
			h.rule("u", `{"left":{"indicator":{"name":"rsi","interval":"1min","time_period":14}},"op":"gt","right":{"value":50}}`, "NOPE/XYZ")
			// Backoff 20, 40, 80, 160 ms puts calls at 0, 20, 60, 140 and 300 ms: look at 220 ms,
			// well clear of the fifth.
			time.Sleep(220 * time.Millisecond)
			n := hist.calls.Load()
			if n > c.atMost || n < c.atLeast {
				t.Fatalf("%d warm-up calls in 220 ms, want %d to %d", n, c.atLeast, c.atMost)
			}
		})
	}
}
