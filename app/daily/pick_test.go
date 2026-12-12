package daily

import (
	"encoding/json"
	"testing"

	"tripwire/app/rule"
)

// A daily indicator without output reads its first line, as the spec says ("macd and upper_band").
func TestDailyDefaultIsTheFirstLine(t *testing.T) {
	cases := []struct {
		ind  string
		vals map[string]float64
		want float64
	}{
		{`{"name":"bbands","interval":"1day"}`, map[string]float64{"upper_band": 3, "middle_band": 2, "lower_band": 1}, 3},
		{`{"name":"macd","interval":"1day"}`, map[string]float64{"macd": 5, "macd_signal": 4, "macd_hist": 1}, 5},
		{`{"name":"rsi","interval":"1day"}`, map[string]float64{"rsi": 40}, 40},
	}
	for _, c := range cases {
		r, err := rule.Compile(rule.Spec{Symbols: []string{"AAPL"}, Condition: json.RawMessage(`{"left":{"indicator":` + c.ind + `},"op":"gt","right":{"value":0}}`)})
		if err != nil {
			t.Fatal(err)
		}
		ind := r.Indicators()[0]
		if got, ok := pick(c.vals, ind); !ok || got != c.want {
			t.Errorf("%s: got %v %v, want %v", c.ind, got, ok, c.want)
		}
	}
}
