package market

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// gatedHistory serves warm-up history only once its gate is opened.
type gatedHistory struct {
	gate   chan struct{}
	closes []Close
}

func (g *gatedHistory) Closes(ctx context.Context, _, _ string) ([]Close, error) {
	select {
	case <-g.gate:
		return g.closes, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// waitTicks blocks until the engine has applied n ticks in total.
func (h *harness) waitTicks(n int64) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.engine.Snapshot(context.Background()).Ticks < n {
		if time.Now().After(deadline) {
			h.t.Fatalf("engine applied fewer than %d ticks", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *harness) waitAlerts(user string, n int) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.fired(user)) < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}

func history(n int, price float64) []Close {
	out := make([]Close, n)
	start := time.Now().UTC().Truncate(time.Minute).Add(-time.Duration(n) * time.Minute)
	for i := range out {
		out[i] = Close{Start: start.Add(time.Duration(i) * time.Minute), Value: price}
	}
	return out
}

// A true rule with an indicator must not fire again after a restart just because the
// indicator is still warming up when the first live tick arrives.
func TestRestartWhileWarmingDoesNotRepeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "w.db")
	open := make(chan struct{})
	close(open)
	h := startWith(t, path, &gatedHistory{gate: open, closes: history(10, 100)})
	h.rule("u", `{"all":[{"left":{"price":{}},"op":"gt","right":{"value":0}},{"left":{"indicator":{"name":"sma","interval":"1min","time_period":3}},"op":"gt","right":{"value":0}}]}`, "BTC/USD")
	// Let the warm-up land, then a tick fires the rule.
	deadline := time.Now().Add(5 * time.Second)
	for len(h.fired("u")) == 0 && time.Now().Before(deadline) {
		h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: 101, Time: time.Now()})
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(h.fired("u")); n != 1 {
		t.Fatalf("before restart: %d alerts, want 1", n)
	}
	h.stop()

	gate := make(chan struct{})
	hist := &gatedHistory{gate: gate, closes: history(10, 100)}
	h = startWith(t, path, hist)
	defer h.stop()
	h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: 102, Time: time.Now()})
	h.waitTicks(1)
	close(gate) // the warm-up lands after the first tick
	time.Sleep(50 * time.Millisecond)
	h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: 103, Time: time.Now()})
	h.waitTicks(2)
	h.waitAlerts("u", 2)
	if n := len(h.fired("u")); n != 1 {
		t.Fatalf("after restart: %d alerts, want still 1", n)
	}
}

// Deleting a rule while ticks flow must never cost another user's alert.
func TestDeleteDuringTicksKeepsOtherAlerts(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "d.db"))
	defer h.stop()
	gone := h.rule("a", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "ETH/USD")
	// The engine still watches the rule when its row is removed.
	if _, err := h.db.Exec(`DELETE FROM rules WHERE id = ?`, gone.ID); err != nil {
		t.Fatal(err)
	}
	h.rule("b", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "ETH/USD")
	h.engine.OnStreamTick(Tick{Symbol: "ETH/USD", Price: 1, Time: time.Now()})
	h.waitTicks(1)
	h.waitAlerts("b", 1)
	if n := len(h.fired("b")); n != 1 {
		t.Fatalf("user b got %d alerts, want 1", n)
	}
}

// The WebSocket stamps prices with the quote's minute. The alert's triggered_at is the moment the
// price arrived, so detection latency is what the engine adds, not the feed's rounding.
func TestLiveAlertIsStampedWhenThePriceArrives(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "l.db"))
	defer h.stop()
	h.rule("u", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "BTC/USD")
	stamp := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: 1, Time: stamp})
	h.waitAlerts("u", 1)
	got := h.fired("u")
	if len(got) != 1 {
		t.Fatalf("got %d alerts", len(got))
	}
	if lag := got[0].DetectedAt.Sub(got[0].TriggeredAt); lag < 0 || lag > time.Second {
		t.Fatalf("triggered %v, detected %v: lag %v", got[0].TriggeredAt, got[0].DetectedAt, lag)
	}
}

// laggingHistory first answers without the newest closed candle, as the API does in the first
// ~30 s after a minute closes, then with it.
type laggingHistory struct {
	calls  atomic.Int32
	closes []Close
}

func (l *laggingHistory) Closes(context.Context, string, string) ([]Close, error) {
	if l.calls.Add(1) == 1 {
		return l.closes[:len(l.closes)-1], nil
	}
	return l.closes, nil
}

// A warm-up that misses the candle just before the stream's first one waits for the API to
// publish it, instead of leaving a gap in the indicator.
func TestWarmUpWaitsForTheLatestClosedCandle(t *testing.T) {
	prev := WarmUpRetry
	WarmUpRetry = 20 * time.Millisecond
	defer func() { WarmUpRetry = prev }()
	now := time.Now().UTC()
	open := now.Truncate(time.Minute)
	// History: candles up to the one before the open candle, closes 1, 2, 3 ... 10.
	closes := make([]Close, 10)
	for i := range closes {
		closes[i] = Close{Start: open.Add(time.Duration(i-10) * time.Minute), Value: float64(i + 1)}
	}
	hist := &laggingHistory{closes: closes}
	h := startWith(t, filepath.Join(t.TempDir(), "g.db"), hist)
	defer h.stop()
	r := h.rule("u", `{"left":{"indicator":{"name":"sma","interval":"1min","time_period":3}},"op":"gt","right":{"value":0}}`, "BTC/USD")
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: 100, Time: time.Now()})
		st, err := h.engine.Status(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if c := st[0].Checks[0]; c.L != nil {
			// SMA(3) of the last three closed candles 8, 9, 10 is 9; with the gap it would be 8.
			if *c.L != 9 {
				t.Fatalf("sma %v, want 9", *c.L)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("indicator never warmed up")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// settlingHistory answers as the API does in the first ~40 s after a 5-minute candle closes: the
// candle is already listed, but its close is the minute before's. Later answers carry the real close.
type settlingHistory struct {
	calls  atomic.Int32
	closes []Close
	stale  float64
}

func (s *settlingHistory) Closes(context.Context, string, string) ([]Close, error) {
	out := append([]Close(nil), s.closes...)
	if s.calls.Add(1) == 1 {
		out[len(out)-1].Value = s.stale
	}
	return out, nil
}

// Measured on 12 Dec at 14:25 UTC: at +3 s and +18 s the API listed ETH/USD's 14:20 candle with
// close 1475.06 (the 14:23 minute's), at +40 s with 1473.72. A warm-up in that window must wait.
func TestWarmUpWaitsForTheLastMinuteOfALongerCandle(t *testing.T) {
	prevRetry, prevSettle := WarmUpRetry, WarmUpSettle
	WarmUpRetry, WarmUpSettle = 20*time.Millisecond, 300*time.Millisecond
	defer func() { WarmUpRetry, WarmUpSettle = prevRetry, prevSettle }()
	boundary := time.Now().UTC().Truncate(5 * time.Minute)
	started := time.Now()
	clock := func() time.Time { return boundary.Add(50 * time.Millisecond).Add(time.Since(started)) }
	// Candles up to the one that just closed, closes 1 ... 10; the first answer says 40 for the last.
	closes := make([]Close, 10)
	for i := range closes {
		closes[i] = Close{Start: boundary.Add(time.Duration(i-10) * 5 * time.Minute), Value: float64(i + 1)}
	}
	hist := &settlingHistory{closes: closes, stale: 40}
	h := startClock(t, filepath.Join(t.TempDir(), "s.db"), hist, clock)
	defer h.stop()
	r := h.rule("u", `{"left":{"indicator":{"name":"sma","interval":"5min","time_period":3}},"op":"gt","right":{"value":0}}`, "ETH/USD")
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.engine.OnStreamTick(Tick{Symbol: "ETH/USD", Price: 100, Time: clock()})
		st, err := h.engine.Status(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if c := st[0].Checks[0]; c.L != nil {
			// SMA(3) of 8, 9, 10 is 9; with the minute-old close it would be (8+9+40)/3 = 19.
			if *c.L != 9 {
				t.Fatalf("sma %v, want 9 (history answers: %d)", *c.L, hist.calls.Load())
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("indicator never warmed up")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
