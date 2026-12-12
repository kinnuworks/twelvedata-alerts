package daily

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/twelvedata"
)

// Rules created in a burst are first checked together, in batched calls, not one symbol at a time.
func TestNewRulesAreFetchedInBatches(t *testing.T) {
	prev := KickDelay
	// Long enough that all seven Adds land inside one window even under -race on a slow CI
	// runner (50 ms was not: CI saw two windows, 4 calls).
	KickDelay = 500 * time.Millisecond
	defer func() { KickDelay = prev }()
	snap := load[snapshot](t, "../../evals/public_candles.json")
	var calls atomic.Int64
	srv := fakeTwelveData(t, snap, "2026-12-12", &calls)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	data := NewData(twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log))
	data.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	w := NewRunner(log, data, NewRepository(d))
	stopped := make(chan struct{})
	go func() { w.Run(ctx, 4); close(stopped) }()
	defer func() { cancel(); <-stopped }() // before KickDelay is put back: Run reads it
	syms := []string{"AAPL", "MSFT", "SPY", "BTC/USD", "ETH/USD", "EUR/USD", "GBP/USD"}
	for i, s := range syms {
		r, err := rule.Compile(rule.Spec{Symbols: []string{s}, Condition: json.RawMessage(`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`)})
		if err != nil {
			t.Fatal(err)
		}
		r.ID, r.UserID = string(rune('a'+i)), "u"
		if err := w.Add(ctx, r, func(int64) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.mu.Lock()
		n := len(w.next)
		w.mu.Unlock()
		if n == len(syms) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d checked", n, len(syms))
		}
		time.Sleep(10 * time.Millisecond)
	}
	// One batch for the candles and one for RSI.
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d calls, want 2", n)
	}
}

// Rules loaded from the database at boot are checked soon after Run starts, in one batch.
func TestLoadedRulesAreCheckedAtStart(t *testing.T) {
	prev := KickDelay
	KickDelay = 50 * time.Millisecond
	defer func() { KickDelay = prev }()
	snap := load[snapshot](t, "../../evals/public_candles.json")
	var calls atomic.Int64
	srv := fakeTwelveData(t, snap, "2026-12-12", &calls)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	data := NewData(twelvedata.NewClient(srv.URL, "test", twelvedata.NewLimiter(610), log))
	data.now = func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }
	w := NewRunner(log, data, NewRepository(d))
	var stored []*rule.Rule
	for i, s := range []string{"AAPL", "MSFT", "SPY"} {
		r, err := rule.Compile(rule.Spec{Symbols: []string{s}, Condition: json.RawMessage(`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`)})
		if err != nil {
			t.Fatal(err)
		}
		r.ID, r.UserID = string(rune('a'+i)), "u"
		stored = append(stored, r)
	}
	w.Load(stored) // before Run, as serve does
	stopped := make(chan struct{})
	go func() { w.Run(ctx, 4); close(stopped) }()
	defer func() { cancel(); <-stopped }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.mu.Lock()
		n := len(w.next)
		w.mu.Unlock()
		if n == len(stored) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d loaded rules checked", n, len(stored))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d calls, want 2 (one batch for candles, one for RSI)", n)
	}
}
