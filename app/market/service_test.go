package market

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"tripwire/app/alert"
	"tripwire/app/rule"
	"tripwire/platform/db"
)

type harness struct {
	t      *testing.T
	db     *sql.DB
	rules  *rule.Service
	engine *Service
	alerts *alert.Repository
	cancel context.CancelFunc
	done   chan struct{}
}

// start boots an engine on the database at path, restoring whatever is stored there.
func start(t *testing.T, path string) *harness { return startWith(t, path, nil) }

// startWith boots an engine whose live symbols warm up from hist.
func startWith(t *testing.T, path string, hist History) *harness {
	t.Helper()
	return startClock(t, path, hist, nil)
}

// startClock starts the engine with its clock set to now (nil keeps the real clock).
func startClock(t *testing.T, path string, hist History, now func() time.Time) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := NewService(log, NewRepository(d), hist, nil)
	if now != nil {
		eng.now = now
	}
	repo := rule.NewRepository(d)
	h := &harness{t: t, db: d, engine: eng, alerts: alert.NewRepository(d), cancel: cancel, done: make(chan struct{}),
		rules: rule.NewService(repo, map[rule.Mode]rule.Runner{rule.ModeStream: eng})}
	stored, err := repo.All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer close(h.done); _ = eng.Run(ctx, stored) }()
	return h
}

// stop simulates kill -9: the loop stops; nothing is flushed beyond what was committed.
func (h *harness) stop() {
	h.cancel()
	<-h.done
	_ = h.db.Close()
}

func (h *harness) rule(user, cond string, symbols ...string) *rule.Rule {
	h.t.Helper()
	r, err := h.rules.Create(context.Background(), user, rule.Spec{Name: "t", Symbols: symbols, Condition: json.RawMessage(cond)})
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func (h *harness) ticks(sym string, start time.Time, step time.Duration, prices ...float64) error {
	ts := make([]Tick, len(prices))
	for i, p := range prices {
		ts[i] = Tick{Symbol: sym, Price: p, Time: start.Add(time.Duration(i) * step)}
	}
	_, err := h.engine.EvalTicks(context.Background(), ts)
	return err
}

func (h *harness) fired(user string) []alert.Alert {
	h.t.Helper()
	a, err := h.alerts.List(context.Background(), user, time.Unix(0, 0), 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	return a
}

var t0 = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

func TestEvalTicksFireOncePerCrossing(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "e.db"))
	defer h.stop()
	r := h.rule("u1", `{"left":{"price":{}},"op":"crosses_above","right":{"value":1.085}}`, "EVAL:A")
	if err := h.ticks("EVAL:A", t0, 300*time.Millisecond, 1.0849, 1.0852, 1.0853, 1.0840, 1.0860); err != nil {
		t.Fatal(err)
	}
	got := h.fired("u1")
	if len(got) != 2 {
		t.Fatalf("got %d alerts, want 2", len(got))
	}
	if got[0].RuleID != r.ID || !got[0].TriggeredAt.Equal(t0.Add(300*time.Millisecond)) || !got[1].TriggeredAt.Equal(t0.Add(1200*time.Millisecond)) {
		t.Fatalf("wrong alerts: %+v", got)
	}
	if other := h.fired("u2"); len(other) != 0 {
		t.Fatalf("another user sees %d alerts", len(other))
	}
}

func TestEvalBatchIsAllOrNothing(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "e.db"))
	defer h.stop()
	h.rule("u1", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "EVAL:B")
	bad := []Tick{
		{Symbol: "EVAL:B", Price: 1, Time: t0.Add(time.Second)},
		{Symbol: "EVAL:B", Price: 2, Time: t0},
	}
	_, err := h.engine.EvalTicks(context.Background(), bad)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("want a validation error, got %v", err)
	}
	if n := len(h.fired("u1")); n != 0 {
		t.Fatalf("a rejected batch fired %d alerts", n)
	}
	// The rejected batch left no trace: an earlier timestamp is still accepted.
	if err := h.ticks("EVAL:B", t0, time.Second, 5); err != nil {
		t.Fatalf("after a rejected batch: %v", err)
	}
	if _, err := h.engine.EvalTicks(context.Background(), []Tick{{Symbol: "AAPL", Price: 1, Time: t0}}); !errors.As(err, &ve) {
		t.Fatalf("a live symbol on /eval/ticks must be rejected, got %v", err)
	}
}

func TestEqualTimestampsAreInOrder(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "e.db"))
	defer h.stop()
	h.rule("u1", `{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}`, "EVAL:C")
	// Up, down, up within one timestamp: two firings, both kept.
	if err := h.ticks("EVAL:C", t0, 0, 9, 11, 9, 11); err != nil {
		t.Fatal(err)
	}
	if n := len(h.fired("u1")); n != 2 {
		t.Fatalf("got %d alerts, want 2", n)
	}
}

func TestIndicatorOnTickCandles(t *testing.T) {
	h := start(t, filepath.Join(t.TempDir(), "e.db"))
	defer h.stop()
	h.rule("u1", `{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"sma","interval":"1min","time_period":3}}}`, "EVAL:D")
	// One tick per minute: each tick closes the previous minute's candle.
	if err := h.ticks("EVAL:D", t0, time.Minute, 10, 11, 12, 10, 14); err != nil {
		t.Fatal(err)
	}
	// At 15:03 the SMA of closed 10, 11, 12 is 11 and price 10 is below. At 15:04 the SMA of
	// 11, 12, 10 is 11 and price 14 crosses above it.
	got := h.fired("u1")
	if len(got) != 1 || !got[0].TriggeredAt.Equal(t0.Add(4*time.Minute)) {
		t.Fatalf("got %+v", got)
	}
	if v := got[0].Values["sma(1min,time_period=3)"]; v != float64(11) {
		t.Fatalf("sma value %v, want 11", v)
	}
}

func TestRestartReplaysExactlyAndNeverRepeats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "e.db")
	h := start(t, path)
	cross := `{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"ema","interval":"1min","time_period":2}}}`
	h.rule("u1", cross, "EVAL:R")
	if err := h.ticks("EVAL:R", t0, time.Minute, 10, 9, 8, 12, 11); err != nil {
		t.Fatal(err)
	}
	// A rule created now sees only later ticks, before and after the restart alike.
	h.rule("u2", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`, "EVAL:R")
	before := len(h.fired("u1"))
	h.stop()

	h = start(t, path)
	defer h.stop()
	if n := len(h.fired("u1")); n != before {
		t.Fatalf("restart changed alerts: %d -> %d", before, n)
	}
	// Continue the same series: the rebuilt EMA and crossing state must match an engine that never stopped.
	if err := h.ticks("EVAL:R", t0.Add(5*time.Minute), time.Minute, 8, 15); err != nil {
		t.Fatal(err)
	}
	ref := start(t, filepath.Join(t.TempDir(), "ref.db"))
	defer ref.stop()
	ref.rule("u1", cross, "EVAL:R")
	if err := ref.ticks("EVAL:R", t0, time.Minute, 10, 9, 8, 12, 11, 8, 15); err != nil {
		t.Fatal(err)
	}
	a, b := h.fired("u1"), ref.fired("u1")
	if len(a) != len(b) {
		t.Fatalf("restarted engine fired %d, uninterrupted %d", len(a), len(b))
	}
	for i := range a {
		if !a[i].TriggeredAt.Equal(b[i].TriggeredAt) {
			t.Fatalf("alert %d at %v, want %v", i, a[i].TriggeredAt, b[i].TriggeredAt)
		}
	}
	if n := len(h.fired("u2")); n != 1 {
		t.Fatalf("u2's always-true rule fired %d times, want 1", n)
	}
}

// Candles of an EVAL: symbol come from every tick it received, also ticks sent before a rule
// asked for the indicator, and they come back the same after a restart.
func TestEvalIndicatorUsesEarlierTicks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.db")
	h := start(t, path)
	if err := h.ticks("EVAL:H", t0, time.Minute, 10, 11, 12, 13); err != nil {
		t.Fatal(err)
	}
	h.rule("u", `{"left":{"price":{}},"op":"gt","right":{"indicator":{"name":"sma","interval":"1min","time_period":3}}}`, "EVAL:H")
	// 15:04 closes the 15:03 candle: sma of 11, 12, 13 is 12, and 12.5 is above it.
	if err := h.ticks("EVAL:H", t0.Add(4*time.Minute), time.Minute, 12.5); err != nil {
		t.Fatal(err)
	}
	got := h.fired("u")
	if len(got) != 1 || got[0].Values["sma(1min,time_period=3)"] != float64(12) {
		t.Fatalf("got %+v", got)
	}
	h.stop()
	h = start(t, path)
	defer h.stop()
	// 15:05 closes 15:04: sma of 12, 13, 12.5 is 12.5 and 12.4 is below; 15:06 closes 15:05: sma
	// of 13, 12.5, 12.4 is 12.63 and 12.7 is above.
	if err := h.ticks("EVAL:H", t0.Add(5*time.Minute), time.Minute, 12.4, 12.7); err != nil {
		t.Fatal(err)
	}
	if got := h.fired("u"); len(got) != 2 {
		t.Fatalf("after restart: %d alerts, want 2", len(got))
	}
}
