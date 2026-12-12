package rule

import (
	"encoding/json"
	"strings"
	"testing"
)

type fakeEnv struct {
	price float64
	ok    bool
	inds  map[string]float64
}

func (f fakeEnv) Price() (float64, bool) { return f.price, f.ok }
func (f fakeEnv) Indicator(i Indicator) (float64, bool) {
	v, ok := f.inds[i.Key()]
	return v, ok
}

func mustCompile(t *testing.T, cond string) *Rule {
	t.Helper()
	r, err := Compile(Spec{Name: "t", Symbols: []string{"EVAL:A"}, Condition: json.RawMessage(cond)})
	if err != nil {
		t.Fatalf("compile %s: %v", cond, err)
	}
	return r
}

func TestValidationReasons(t *testing.T) {
	cases := []struct {
		name, cond, want string
		symbols          []string
	}{
		{"bad interval", `{"left":{"indicator":{"name":"rsi","interval":"13min","time_period":14}},"op":"lt","right":{"value":30}}`, "condition.left.indicator.interval: unsupported interval", nil},
		{"unknown op", `{"left":{"price":{}},"op":"between","right":{"value":1}}`, "condition.op: unknown operator", nil},
		{"unknown operand", `{"left":{"vibes":{}},"op":"gt","right":{"value":1}}`, `condition.left: unknown operand "vibes"`, nil},
		{"missing right", `{"left":{"price":{}},"op":"gt"}`, `missing "right"`, nil},
		{"empty symbols", `{"left":{"price":{}},"op":"gt","right":{"value":1}}`, "symbols: must list at least one symbol", []string{}},
		{"mixed node", `{"all":[],"left":{"price":{}}}`, "not a mix", nil},
		{"empty group", `{"any":[]}`, "condition.any: must have at least one condition", nil},
		{"deep path", `{"all":[{"any":[{"left":{"price":{}},"op":"gt","right":{"value":"x"}}]}]}`, "condition.all[0].any[0].right.value: must be a finite number", nil},
		{"two keys operand", `{"left":{"price":{},"value":1},"op":"gt","right":{"value":1}}`, "exactly one key", nil},
		{"stream non-price indicator", `{"left":{"indicator":{"name":"obv","interval":"5min"}},"op":"gt","right":{"value":1}}`, "available on 1day", nil},
		{"mixed daily intraday", `{"all":[{"left":{"indicator":{"name":"rsi","interval":"1day"}},"op":"lt","right":{"value":30}},{"left":{"indicator":{"name":"rsi","interval":"5min"}},"op":"lt","right":{"value":30}}]}`, "split it into two rules", nil},
		{"bad field", `{"left":{"field":"nodots"},"op":"gt","right":{"value":1}}`, "condition.left.field", nil},
		{"engine-owned parameter", `{"left":{"indicator":{"name":"rsi","interval":"1day","outputsize":3}},"op":"lt","right":{"value":30}}`, "condition.left.indicator.outputsize: the engine sets outputsize itself", nil},
		{"engine-owned text parameter", `{"left":{"indicator":{"name":"sma","interval":"1day","timezone":"Asia/Dubai"}},"op":"lt","right":{"value":30}}`, "condition.left.indicator.timezone: the engine sets timezone itself", nil},
		{"unknown output on 1day", `{"left":{"indicator":{"name":"macd","interval":"1day","output":"nope"}},"op":"gt","right":{"value":0}}`, "condition.left.indicator.output: macd has outputs macd, macd_signal, macd_hist", nil},
		{"unknown output on stream", `{"left":{"indicator":{"name":"bbands","interval":"5min","output":"top"}},"op":"gt","right":{"value":0}}`, "condition.left.indicator.output: bbands has outputs upper_band, middle_band, lower_band", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			syms := c.symbols
			if syms == nil {
				syms = []string{"EUR/USD"}
			}
			_, err := Compile(Spec{Symbols: syms, Condition: json.RawMessage(c.cond)})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want error containing %q", err, c.want)
			}
		})
	}
}

func TestModes(t *testing.T) {
	cases := map[string]Mode{
		`{"left":{"price":{}},"op":"gt","right":{"value":1}}`:                                                     ModeStream,
		`{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}}`: ModeStream,
		`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`: ModeDaily,
		`{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"gt","right":{"value":0}}`:                     ModeDaily,
		`{"left":{"indicator":{"name":"adx","interval":"1day","time_period":14}},"op":"gt","right":{"value":25}}`: ModeDaily,
	}
	for cond, want := range cases {
		if got := mustCompile(t, cond).Mode; got != want {
			t.Errorf("%s: mode %s, want %s", cond, got, want)
		}
	}
}

func TestFiresOnceUntilFalse(t *testing.T) {
	r := mustCompile(t, `{"left":{"price":{}},"op":"gt","right":{"value":1}}`)
	st := r.NewState()
	var fired []int
	for i, p := range []float64{2, 3, 0.5, 4, 5} {
		if ok, _ := r.Step(fakeEnv{price: p, ok: true}, st); ok {
			fired = append(fired, i)
		}
	}
	if len(fired) != 2 || fired[0] != 0 || fired[1] != 3 {
		t.Fatalf("fired at %v, want [0 3]", fired)
	}
	if st.Fires != 2 {
		t.Fatalf("fires = %d", st.Fires)
	}
}

func TestCrossingsNeedAPreviousValue(t *testing.T) {
	above := mustCompile(t, `{"left":{"price":{}},"op":"crosses_above","right":{"value":1.085}}`)
	below := mustCompile(t, `{"left":{"price":{}},"op":"crosses_below","right":{"value":1.085}}`)
	sa, sb := above.NewState(), below.NewState()
	prices := []float64{1.09, 1.0849, 1.085, 1.0852, 1.0852, 1.0840}
	var ups, downs []int
	for i, p := range prices {
		if ok, _ := above.Step(fakeEnv{price: p, ok: true}, sa); ok {
			ups = append(ups, i)
		}
		if ok, _ := below.Step(fakeEnv{price: p, ok: true}, sb); ok {
			downs = append(downs, i)
		}
	}
	// The first tick is never a crossing; 1.085 -> 1.0852 crosses above (previous <= right).
	if len(ups) != 1 || ups[0] != 3 {
		t.Fatalf("crosses_above at %v, want [3]", ups)
	}
	if len(downs) != 2 || downs[0] != 1 || downs[1] != 5 {
		t.Fatalf("crosses_below at %v, want [1 5]", downs)
	}
}

func TestMissingValueIsFalseAndResetsCrossing(t *testing.T) {
	r := mustCompile(t, `{"left":{"indicator":{"name":"sma","interval":"1min","time_period":2}},"op":"crosses_above","right":{"value":10}}`)
	st := r.NewState()
	key := "sma(1min,time_period=2)"
	steps := []fakeEnv{
		{inds: map[string]float64{key: 9}},
		{inds: map[string]float64{}}, // indicator missing: false, and no previous value any more
		{inds: map[string]float64{key: 11}},
		{inds: map[string]float64{key: 9}},
		{inds: map[string]float64{key: 11}},
	}
	var fired []int
	for i, e := range steps {
		if ok, _ := r.Step(e, st); ok {
			fired = append(fired, i)
		}
	}
	if len(fired) != 1 || fired[0] != 4 {
		t.Fatalf("fired at %v, want [4]", fired)
	}
}

func TestNestedAllAnyNoShortCircuit(t *testing.T) {
	// The crossing inside the any must see every tick even when the other branch is already true.
	r := mustCompile(t, `{"all":[{"any":[{"left":{"price":{}},"op":"gt","right":{"value":0}},{"left":{"price":{}},"op":"crosses_above","right":{"value":5}}]},{"left":{"price":{}},"op":"crosses_above","right":{"value":5}}]}`)
	st := r.NewState()
	var fired []int
	for i, p := range []float64{4, 6, 4, 6} {
		if ok, _ := r.Step(fakeEnv{price: p, ok: true}, st); ok {
			fired = append(fired, i)
		}
	}
	if len(fired) != 2 || fired[0] != 1 || fired[1] != 3 {
		t.Fatalf("fired at %v, want [1 3]", fired)
	}
}

func TestFieldLookup(t *testing.T) {
	var doc any
	_ = json.Unmarshal([]byte(`{"earnings":[{"surprise_prc":"3.2","eps_actual":1.5},{"surprise_prc":null}],"meta":{"symbol":"AAPL"}}`), &doc)
	cases := []struct {
		path []string
		want float64
		ok   bool
	}{
		{[]string{"earnings", "0", "surprise_prc"}, 3.2, true},
		{[]string{"earnings", "0", "eps_actual"}, 1.5, true},
		{[]string{"earnings", "1", "surprise_prc"}, 0, false},
		{[]string{"earnings", "5", "surprise_prc"}, 0, false},
		{[]string{"meta", "symbol"}, 0, false},
	}
	for _, c := range cases {
		v, ok := Field{Endpoint: "earnings", Path: c.path}.Lookup(doc)
		if ok != c.ok || (ok && v != c.want) {
			t.Errorf("%v: got %v %v, want %v %v", c.path, v, ok, c.want, c.ok)
		}
	}
}

func TestSymbolsKeepTheirCase(t *testing.T) {
	r, err := Compile(Spec{Symbols: []string{" eur/usd", "EUR/USD", "Eval:x"}, Condition: json.RawMessage(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Symbols) != 2 || r.Symbols[0] != "eur/usd" || r.Symbols[1] != "Eval:x" {
		t.Fatalf("symbols %q", r.Symbols)
	}
}
