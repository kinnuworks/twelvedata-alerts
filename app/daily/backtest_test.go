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
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		sym := r.URL.Query().Get("symbol")
		rows, ok := snap.Candles[sym]
		path := strings.Trim(r.URL.Path, "/")
		if path == "earnings" {
			if e, ok := snap.Earnings[sym]; ok {
				_ = json.NewEncoder(w).Encode(e)
				return
			}
			// Like the real API, /earnings answers for an ETF too (with rows the spec says to ignore).
			if sym == "SPY" {
				_ = json.NewEncoder(w).Encode(snap.Earnings["AAPL"])
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":404,"message":"not found","status":"error"}`)
			return
		}
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":400,"message":"symbol not found","status":"error"}`)
			return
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
		_ = json.NewEncoder(w).Encode(map[string]any{"meta": map[string]string{"symbol": sym, "exchange_timezone": tz, "type": typ}, "values": values, "status": "ok"})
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
