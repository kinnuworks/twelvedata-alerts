package market

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

type fixedHistory []Close

func (f fixedHistory) Closes(context.Context, string, string) ([]Close, error) { return f, nil }

// The organisers: "An event with an older minute is a correction to a closed candle's close."
// The corrected close reaches the indicators; the current price stays the latest; the correction
// itself fires nothing, and it makes no crossing, because a crossing counts only on the tick that
// closes its candle.
func TestOlderMinuteCorrectsTheClosedCandle(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	var hist fixedHistory
	for i := 20; i >= 0; i-- {
		hist = append(hist, Close{Start: now.Add(-time.Duration(i) * time.Minute), Value: 1})
	}
	h := startWith(t, filepath.Join(t.TempDir(), "c.db"), hist)
	defer h.stop()
	sma := `{"indicator":{"name":"sma","interval":"1min","time_period":3}}`
	gt := h.rule("gt", `{"left":`+sma+`,"op":"gt","right":{"value":2.5}}`, "BTC/USD")
	h.rule("cross", `{"left":`+sma+`,"op":"crosses_above","right":{"value":2.5}}`, "BTC/USD")
	h.rule("price", `{"left":{"price":{}},"op":"lt","right":{"value":5}}`, "BTC/USD")
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := h.engine.Status(context.Background(), gt)
		if err == nil && len(st) == 1 && !st[0].Warming {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never warmed up")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m := now.Add(-10 * time.Minute) // minute stamps, as the WebSocket sends them
	send := func(n int64, stamp time.Time, p float64) {
		h.engine.OnStreamTick(Tick{Symbol: "BTC/USD", Price: p, Time: stamp})
		h.waitTicks(n)
	}
	send(1, m, 2)                    // opens candle m
	send(2, m.Add(time.Minute), 3)   // closes m at 2: sma(1, 1, 2)
	send(3, m.Add(2*time.Minute), 4) // closes m+1 at 3: sma(1, 2, 3) = 2
	if n := len(h.fired("gt")) + len(h.fired("cross")); n != 0 {
		t.Fatalf("sma 2 fired %d alerts", n)
	}
	send(4, m.Add(time.Minute), 7) // correction: m+1 closed at 7, sma(1, 2, 7) = 3.33
	if n := len(h.fired("gt")) + len(h.fired("cross")); n != 0 {
		t.Fatalf("the correction itself fired %d alerts", n)
	}
	send(5, m.Add(2*time.Minute), 4.5) // the next tick sees the corrected sma
	h.waitAlerts("gt", 1)
	got := h.fired("gt")
	if v, _ := got[0].Values["sma(1min,time_period=3)"].(float64); math.Abs(v-10.0/3) > 1e-9 {
		t.Fatalf("sma after the correction: %v, want 3.333", got[0].Values)
	}
	if n := len(h.fired("cross")); n != 0 {
		t.Fatalf("the correction made a crossing between candle closes: %d alerts", n)
	}
	if n := len(h.fired("price")); n != 1 {
		t.Fatalf("price rule fired %d times, want 1: the correction must not replace the current price", n)
	}
}

// A live alert's triggered_at is when the price reached the socket, not when the engine got to it.
func TestLiveAlertIsStampedWithItsArrival(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "a.db"))
	defer h.stop()
	h.rule("u", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "ETH/USD")
	arrived := time.Now().UTC().Add(-1500 * time.Millisecond)
	h.engine.OnStreamTick(Tick{Symbol: "ETH/USD", Price: 1, Time: arrived.Truncate(time.Minute), Arrived: arrived})
	h.waitAlerts("u", 1)
	got := h.fired("u")[0]
	if d := got.TriggeredAt.Sub(arrived); d < -time.Millisecond || d > time.Millisecond {
		t.Fatalf("triggered_at %v, arrived %v", got.TriggeredAt, arrived)
	}
	if lag := got.DetectedAt.Sub(got.TriggeredAt); lag < 1400*time.Millisecond {
		t.Fatalf("detected %v after arrival, want the real wait (about 1.5 s)", lag)
	}
}
