package market

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"tripwire/app/rule"
	"tripwire/platform/db"
)

// Benchmarks of one live tick through the engine, at the shapes level 5 asks about: many rules on
// one symbol, and many symbols with a few rules each. Run them with
//
//	go test -bench . -benchmem -run '^$' ./app/market/

var benchShapes = []struct {
	name               string
	symbols, perSymbol int
}{
	{"rules=1", 1, 1},
	{"rules=100", 1, 100},
	{"rules=10000", 1, 10000},
	{"symbols=1000x10", 1000, 10},
}

// benchOps cycles through every operator, with one nested group in every ten rules.
var benchOps = []string{"gt", "lt", "gte", "lte", "crosses_above", "crosses_below"}

func benchCondition(i int, threshold float64) json.RawMessage {
	cmp := fmt.Sprintf(`{"left":{"price":{}},"op":%q,"right":{"value":%g}}`, benchOps[i%len(benchOps)], threshold)
	if i%10 == 9 {
		cmp = fmt.Sprintf(`{"any":[%s,{"all":[{"left":{"price":{}},"op":"gt","right":{"value":%g}},{"left":{"price":{}},"op":"lt","right":{"value":%g}}]}]}`, cmp, threshold-1, threshold+1)
	}
	return json.RawMessage(cmp)
}

// benchEngine stores and registers perSymbol rules on each of n live symbols, with thresholds
// spread from 90 to 110 around a price that wanders near 100. The loop isn't running: the
// benchmark calls the engine's tick path itself, as the loop would.
func benchEngine(b *testing.B, n, perSymbol int) (*Service, []string) {
	b.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = d.Close() })
	s := NewService(slog.New(slog.DiscardHandler), NewRepository(d), nil, nil)
	rules := rule.NewRepository(d)
	symbols := make([]string, n)
	for si := range symbols {
		symbols[si] = fmt.Sprintf("S%04d/USD", si)
		for i := range perSymbol {
			threshold := 90 + 20*(float64(i)+0.5)/float64(perSymbol)
			r, err := rule.Compile(rule.Spec{Name: "bench", Symbols: []string{symbols[si]}, Condition: benchCondition(i, threshold)})
			if err != nil {
				b.Fatal(err)
			}
			seq := si*perSymbol + i
			r.ID, r.UserID, r.CreatedAt = fmt.Sprintf("r_%07d", seq), fmt.Sprintf("u%03d", seq%300), time.Now()
			if err := rules.Insert(ctx, r); err != nil {
				b.Fatal(err)
			}
			s.register(r)
		}
	}
	return s, symbols
}

// walk is a mean-reverting random walk around 100, the same for every run.
func walk(n int) []float64 {
	rng := rand.New(rand.NewPCG(1, 2))
	out := make([]float64, n)
	p := 100.0
	for i := range out {
		p += 0.05*rng.NormFloat64() - 0.002*(p-100)
		out[i] = p
	}
	return out
}

func benchTicks(b *testing.B, persist bool) {
	for _, shape := range benchShapes {
		b.Run(shape.name, func(b *testing.B) {
			s, symbols := benchEngine(b, shape.symbols, shape.perSymbol)
			prices := walk(1 << 16)
			ctx := context.Background()
			base := time.Now().Add(-24 * time.Hour)
			i := 0
			for b.Loop() {
				si := i % len(symbols)
				t := Tick{Symbol: symbols[si], Price: prices[(i/len(symbols)+si*37)%len(prices)], Time: base.Add(time.Duration(i) * time.Millisecond)}
				if persist {
					s.liveTick(ctx, t)
				} else {
					s.apply(t, false)
				}
				i++
			}
			s.mu.Lock()
			fired, evals := s.stats.Alerts, s.stats.Evaluations
			s.mu.Unlock()
			b.ReportMetric(float64(fired)/float64(i), "alerts/op")
			b.ReportMetric(float64(evals)/float64(i), "rules/op")
		})
	}
}

// BenchmarkLiveTick is the whole live path for one WebSocket tick: candles, the symbol's rules,
// and one SQLite transaction for the alerts and states it changed.
func BenchmarkLiveTick(b *testing.B) { benchTicks(b, true) }

// BenchmarkEvaluate is the same tick without saving: finding the symbol's rules and evaluating them.
func BenchmarkEvaluate(b *testing.B) { benchTicks(b, false) }
