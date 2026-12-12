package daily

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tripwire/app/rule"
	"tripwire/platform/twelvedata"
)

// The organiser's public daily cases, replayed offline against their own candle snapshot.

type candle struct {
	Date  string  `json:"date"`
	Close float64 `json:"close"`
	RSI   float64 `json:"rsi_14"`
	SMA   float64 `json:"sma_20"`
}

type snapshot struct {
	Candles  map[string][]candle `json:"candles"`
	Earnings map[string]any      `json:"earnings"`
}

type evalCase struct {
	ID   string    `json:"id"`
	Rule rule.Spec `json:"rule"`
	Days int       `json:"days"`
	Want []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

func load[T any](t *testing.T, path string) T {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("public eval data not found: %v", err)
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// fakeTwelveData serves /time_series, /rsi, /sma and /earnings from the snapshot. It adds a still-open
// candle for today on 24-hour symbols, which a backtest must ignore.
func fakeTwelveData(t *testing.T, snap snapshot, today string, calls *atomic.Int64) *httptest.Server {
	// one answers for a single symbol, as the API does: a status and a JSON body.
	one := func(path, sym string) (int, any) {
		if path == "earnings" {
			if e, ok := snap.Earnings[sym]; ok {
				return http.StatusOK, e
			}
			// Like the real API, /earnings answers for an ETF too (with rows the spec says to ignore).
			if sym == "SPY" {
				return http.StatusOK, snap.Earnings["AAPL"]
			}
			return http.StatusNotFound, map[string]any{"code": 404, "message": "not found", "status": "error"}
		}
		rows, ok := snap.Candles[sym]
		if !ok {
			return http.StatusBadRequest, map[string]any{"code": 400, "message": "symbol not found", "status": "error"}
		}
		tz, typ := "America/New_York", "Common Stock"
		if sym == "SPY" {
			typ = "ETF"
		}
		if strings.Contains(sym, "/") {
			tz, typ = "UTC", "Digital Currency"
			rows = append(append([]candle{}, rows...), candle{Date: today, Close: rows[len(rows)-1].Close * 1.5, RSI: 99, SMA: 1})
		}
		values := []map[string]string{}
		for _, c := range rows {
			v := map[string]string{"datetime": c.Date}
			switch path {
			case "time_series":
				v["close"] = fmt.Sprint(c.Close)
			case "rsi":
				v["rsi"] = fmt.Sprint(c.RSI)
			case "sma":
				v["sma"] = fmt.Sprint(c.SMA)
			default:
				t.Errorf("unexpected endpoint %s", path)
			}
			values = append(values, v)
		}
		return http.StatusOK, map[string]any{"meta": map[string]string{"symbol": sym, "exchange_timezone": tz, "type": typ}, "values": values, "status": "ok"}
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		path := strings.Trim(r.URL.Path, "/")
		syms := strings.Split(r.URL.Query().Get("symbol"), ",")
		if len(syms) == 1 {
			code, body := one(path, syms[0])
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		// A batch: one answer per symbol, keyed by symbol, each with its own status. One credit.
		all := map[string]any{}
		for _, sym := range syms {
			_, all[sym] = one(path, sym)
		}
		_ = json.NewEncoder(w).Encode(all)
	}))
}

func TestPublicDailyCases(t *testing.T) {
	snap := load[snapshot](t, "../../evals/public_candles.json")
	cases := load[struct {
		Daily        []evalCase `json:"daily"`
		Fundamentals []evalCase `json:"fundamentals"`
	}](t, "../../evals/public_cases.json")
	var calls atomic.Int64
	srv := fakeTwelveData(t, snap, "2026-12-12", &calls)
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	data := NewData(twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log))
	data.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	svc := NewService(data)

	for _, c := range append(cases.Daily, cases.Fundamentals...) {
		t.Run(c.ID, func(t *testing.T) {
			r, err := rule.Compile(c.Rule)
			if err != nil {
				t.Fatalf("compile: %v", err)
			}
			res, err := svc.Backtest(context.Background(), r, c.Days)
			if err != nil {
				t.Fatalf("backtest: %v", err)
			}
			var got, want []string
			for _, a := range res.Alerts {
				got = append(got, a.Symbol+" "+a.TriggeredAt)
			}
			for _, w := range c.Want {
				want = append(want, w.Symbol+" "+w.Date)
			}
			sort.Strings(got)
			sort.Strings(want)
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("got %v\nwant %v", got, want)
			}
		})
	}
	// The second pass over the same symbols comes from the cache.
	before := calls.Load()
	r, _ := rule.Compile(cases.Daily[0].Rule)
	if _, err := svc.Backtest(context.Background(), r, 30); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != before {
		t.Fatalf("a repeated backtest spent %d credits; want 0 (cached)", calls.Load()-before)
	}
}

// A backtest over many symbols spends one credit per endpoint, not one per symbol.
func TestBacktestBatchesSymbols(t *testing.T) {
	snap := load[snapshot](t, "../../evals/public_candles.json")
	var calls atomic.Int64
	srv := fakeTwelveData(t, snap, "2026-12-12", &calls)
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	data := NewData(twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log))
	data.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	syms := []string{"AAPL", "MSFT", "SPY", "BTC/USD", "ETH/USD", "EUR/USD", "GBP/USD", "NOPE"}
	r, err := rule.Compile(rule.Spec{Symbols: syms, Condition: json.RawMessage(`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewService(data).Backtest(context.Background(), r, 30)
	if err != nil {
		t.Fatal(err)
	}
	// One batch for candles, one for RSI; NOPE fails alone and is retried once on its own.
	if n := calls.Load(); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "NOPE") {
		t.Fatalf("errors %v", res.Errors)
	}
}

// A symbol the API rejects is remembered for the cache's lifetime: asking again for the same
// backtest spends nothing on it.
func TestRejectedSymbolsAreNotFetchedAgain(t *testing.T) {
	snap := load[snapshot](t, "../../evals/public_candles.json")
	var calls atomic.Int64
	srv := fakeTwelveData(t, snap, "2026-12-12", &calls)
	defer srv.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	data := NewData(twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log))
	data.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	r, err := rule.Compile(rule.Spec{Symbols: []string{"AAPL", "NOPE"}, Condition: json.RawMessage(`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`)})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(data)
	if _, err := svc.Backtest(context.Background(), r, 30); err != nil {
		t.Fatal(err)
	}
	first := calls.Load()
	if _, err := svc.Backtest(context.Background(), r, 30); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load() - first; n != 0 {
		t.Fatalf("second backtest made %d calls, want 0", n)
	}
}
