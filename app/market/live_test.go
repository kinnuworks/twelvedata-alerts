package market

import (
	"context"
	"path/filepath"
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
