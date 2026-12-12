package market

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// A restart after a long eval history must still come back well inside the 30 s the spec allows:
// 100,000 stored ticks on 50 symbols with indicator rules are replayed in a few seconds at most.
func TestRestartAfterLargeEvalHistoryIsFast(t *testing.T) {
	if testing.Short() {
		t.Skip("feeds 100,000 ticks")
	}
	path := filepath.Join(t.TempDir(), "big.db")
	h := start(t, path)
	const symbols, perSymbol, batch = 50, 2000, 1000
	for s := range symbols {
		sym := fmt.Sprintf("EVAL:S%d", s)
		h.rule("u", `{"any":[{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"ema","interval":"1min","time_period":9}}},{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"crosses_below","right":{"value":30}}]}`, sym)
	}
	feedStart := time.Now()
	for s := range symbols {
		sym := fmt.Sprintf("EVAL:S%d", s)
		for b := 0; b < perSymbol; b += batch {
			prices := make([]float64, batch)
			for i := range prices {
				n := b + i
				prices[i] = 100 + float64((n*7+s)%23) - float64((n*3)%17)
			}
			if err := h.ticks(sym, t0.Add(time.Duration(b)*20*time.Second), 20*time.Second, prices...); err != nil {
				t.Fatal(err)
			}
		}
	}
	fired := len(h.fired("u"))
	t.Logf("fed %d ticks in %s; %d alerts", symbols*perSymbol, time.Since(feedStart).Round(time.Millisecond), fired)
	h.stop()

	restart := time.Now()
	h = start(t, path)
	defer h.stop()
	st := h.engine.Snapshot(context.Background())
	took := time.Since(restart)
	t.Logf("restart: %d ticks replayed, restore %.0f ms, ready after %s", st.Restored, st.RestoreMS, took.Round(time.Millisecond))
	if st.Restored != symbols*perSymbol {
		t.Fatalf("replayed %d ticks, want %d", st.Restored, symbols*perSymbol)
	}
	if took > 10*time.Second {
		t.Fatalf("restart took %s", took)
	}
	if n := len(h.fired("u")); n != fired {
		t.Fatalf("restart changed alerts: %d -> %d", fired, n)
	}
}
