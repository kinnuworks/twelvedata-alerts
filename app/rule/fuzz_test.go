package rule_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"reflect"
	"strings"
	"testing"

	"tripwire/app/rule"
)

// fuzzEnv serves every kind of operand with a value derived from its key, so comparisons vary.
type fuzzEnv struct{ salt uint64 }

func (e fuzzEnv) value(key string) (float64, bool) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	x := h.Sum64() ^ e.salt
	if x%7 == 0 {
		return 0, false // sometimes missing, like an indicator still warming up
	}
	return float64(x%2000)/10 - 100, true
}

func (e fuzzEnv) Price() (float64, bool)                     { return e.value("price") }
func (e fuzzEnv) Indicator(i rule.Indicator) (float64, bool) { return e.value(i.Key()) }
func (e fuzzEnv) Field(f rule.Field) (float64, bool)         { return e.value(f.Key()) }
func (e fuzzEnv) News(n rule.News) (float64, bool)           { return e.value(n.Key()) }

// fuzzSeeds are the shapes of the organiser's public cases plus the edges of each operand kind.
func fuzzSeeds(f *testing.F) {
	type seed struct {
		symbol string
		cond   []byte
	}
	var seeds []seed
	if b, err := os.ReadFile("../../evals/public_cases.json"); err == nil {
		var cases map[string]json.RawMessage
		if err := json.Unmarshal(b, &cases); err != nil {
			f.Fatal(err)
		}
		for _, section := range []string{"validation", "daily", "fundamentals", "stream"} {
			var list []struct {
				Body    *rule.Spec `json:"body"`
				Rule    *rule.Spec `json:"rule"`
				RawBody string     `json:"raw_body"`
			}
			if err := json.Unmarshal(cases[section], &list); err != nil {
				f.Fatalf("%s: %v", section, err)
			}
			for _, c := range list {
				s := c.Body
				if s == nil {
					s = c.Rule
				}
				switch {
				case s != nil && len(s.Symbols) > 0:
					seeds = append(seeds, seed{s.Symbols[0], s.Condition})
				case s != nil:
					seeds = append(seeds, seed{"", s.Condition})
				default:
					seeds = append(seeds, seed{"EUR/USD", []byte(c.RawBody)})
				}
			}
		}
	}
	for _, c := range []string{
		`{"left":{"news":{}},"op":"gt","right":{"value":0}}`,
		`{"left":{"news":{"contains":"dividend"}},"op":"gt","right":{"value":0}}`,
		`{"left":{"field":"income_statement.income_statement.1.sales"},"op":"gte","right":{"field":"income_statement.income_statement.0.sales"}}`,
		`{"left":{"indicator":{"name":"macd","interval":"1h","output":"macd_hist","fast_period":12,"slow_period":26,"signal_period":9}},"op":"crosses_above","right":{"value":0}}`,
		`{"left":{"price":{}},"op":"lte","right":{"indicator":{"name":"bbands","interval":"15min","time_period":20,"sd":2,"output":"lower_band"}}}`,
		`{"left":{"indicator":{"name":"roc","interval":"4h","time_period":10,"series_type":"close"}},"op":"gt","right":{"value":-1.5e-3}}`,
		`{"left":{"indicator":{"name":"Stoch","interval":"1day","fast_k_period":14,"output":"slow_k","ma_type":"SMA"}},"op":"lt","right":{"value":20}}`,
		`{"any":[{"all":[{"left":{"price":{}},"op":"gt","right":{"value":1}}]},{"left":{"value":2},"op":"crosses_below","right":{"price":{}}}]}`,
		`{"left":{"price":{}},"op":"gt","right":{"value":null}}`,
		`{"left":{"price":{}},"op":"gt","right":{"value":1},"left":{"value":3}}`,
		`{"left":{"price":{}},"op":"gt","right":{"value":1e308}}`,
		`{"all":[{"all":[{"all":[{"all":[{"left":{"price":{}},"op":"gt","right":{"value":0}}]}]}]}]}`,
		` {"left" : {"price" : { } } , "op" : "gt" , "right" : {"value" : 1.0} } `,
		`{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":0}},"op":"lt","right":{"value":30}}`,
		`{"left":{"indicator":{"name":"sma","interval":"1min","time_period":5001}},"op":"lt","right":{"value":30}}`,
		`{"left":{"field":"earnings..0"},"op":"gt","right":{"value":0}}`,
		`"condition"`, `[]`, `null`, `{}`, ``,
	} {
		seeds = append(seeds, seed{"EVAL:F", []byte(c)})
	}
	for _, s := range seeds {
		f.Add(s.symbol, s.cond)
	}
	f.Add(" AAPL ", []byte(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`))
	f.Add("A,B", []byte(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`))
}

func operandKeys(r *rule.Rule) []string {
	out := make([]string, 0, len(r.Operands()))
	for _, o := range r.Operands() {
		out = append(out, o.Kind()+" "+o.Key())
	}
	return out
}

// FuzzCompile: the parser never panics, every rejection is a ParseError with a JSON path (a 400,
// never a 500), and every accepted rule round-trips: its stored condition compiles again to the
// same mode, comparisons and operands, and evaluates without panicking.
func FuzzCompile(f *testing.F) {
	fuzzSeeds(f)
	f.Fuzz(func(t *testing.T, symbol string, cond []byte) {
		r, err := rule.Compile(rule.Spec{Name: "fuzz", Symbols: []string{symbol}, Condition: cond})
		if err != nil {
			var pe *rule.ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("rejection %v (%T) is not a ParseError: the API would answer 500", err, err)
			}
			if pe.Path == "" || pe.Msg == "" || !strings.HasPrefix(err.Error(), pe.Path+": ") {
				t.Fatalf("rejection %q has no path or reason", err)
			}
			return
		}
		switch r.Mode {
		case rule.ModeStream, rule.ModeDaily, rule.ModeNews:
		default:
			t.Fatalf("mode %q", r.Mode)
		}
		if n := r.Comparisons(); n < 1 || n > rule.MaxComparisons {
			t.Fatalf("%d comparisons", n)
		}
		if len(r.Symbols) != 1 || r.Symbols[0] != strings.TrimSpace(symbol) {
			t.Fatalf("symbols %q from %q", r.Symbols, symbol)
		}
		if !json.Valid(r.Condition) {
			t.Fatalf("stored condition is not JSON: %q", r.Condition)
		}

		// Marshal the stored condition and compile it again.
		var v any
		if err := json.Unmarshal(r.Condition, &v); err != nil {
			t.Fatalf("stored condition %s: %v", r.Condition, err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		again, err := rule.Compile(rule.Spec{Name: r.Name, Symbols: r.Symbols, Condition: b})
		if err != nil {
			t.Fatalf("accepted %q, but its stored form %s is refused: %v", cond, b, err)
		}
		if again.Mode != r.Mode || again.Comparisons() != r.Comparisons() {
			t.Fatalf("round trip changed mode %s -> %s, comparisons %d -> %d", r.Mode, again.Mode, r.Comparisons(), again.Comparisons())
		}
		if !reflect.DeepEqual(operandKeys(again), operandKeys(r)) {
			t.Fatalf("round trip changed operands %v -> %v", operandKeys(r), operandKeys(again))
		}
		if !bytes.Equal(again.Condition, r.Condition) {
			t.Fatalf("stored form is not stable: %s -> %s", r.Condition, again.Condition)
		}

		// Evaluating never panics, with no data or with every kind of data.
		st := r.NewState()
		r.Step(nil, st)
		for salt := range uint64(3) {
			r.Step(fuzzEnv{salt: salt}, st)
		}
	})
}
