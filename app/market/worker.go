package market

import (
	"context"
	"strings"

	"tripwire/platform/twelvedata"
)

// WarmUpBars is how many candles warm an indicator: one credit either way, and enough history for
// EMA and RSI to converge to the API's values.
const WarmUpBars = 5000

// APIHistory serves warm-up history from Twelve Data's /time_series.
type APIHistory struct{ Client *twelvedata.Client }

// Closes returns closed and open candles, oldest first; the engine drops the open one.
func (h APIHistory) Closes(ctx context.Context, symbol, interval string) ([]Close, error) {
	bars, err := h.Client.TimeSeries(ctx, symbol, interval, WarmUpBars)
	if err != nil {
		return nil, err
	}
	out := make([]Close, 0, len(bars))
	for _, b := range bars {
		out = append(out, Close{Start: b.Time, Value: b.Close})
	}
	return out, nil
}

// StreamTicks adapts the WebSocket's ticks to the engine.
func (s *Service) StreamTicks(t twelvedata.Tick) {
	if strings.HasPrefix(strings.ToUpper(t.Symbol), EvalPrefix) {
		return
	}
	s.OnStreamTick(Tick{Symbol: t.Symbol, Price: t.Price, Time: t.Time})
}
