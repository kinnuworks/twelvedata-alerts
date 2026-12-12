package rule

import (
	"encoding/json"
	"strings"
	"testing"
)

// Inputs that used to be accepted with a silent meaning must be rejected with the JSON path at fault.
func TestRejectsSilentDefaults(t *testing.T) {
	cases := []struct {
		name, symbol, cond, path string
	}{
		{"null constant", "AAPL", `{"left":{"price":{}},"op":"gt","right":{"value":null}}`, "condition.right.value"},
		{"null indicator parameter", "AAPL", `{"left":{"indicator":{"name":"bbands","interval":"5min","time_period":20,"sd":null,"output":"upper_band"}},"op":"gt","right":{"value":1}}`, "condition.left.indicator.sd"},
		{"daily period as text", "AAPL", `{"left":{"indicator":{"name":"adx","interval":"1day","time_period":"abc"}},"op":"gt","right":{"value":25}}`, "condition.left.indicator.time_period"},
		{"daily text parameter with odd characters", "AAPL", `{"left":{"indicator":{"name":"adx","interval":"1day","series_type":"close&apikey=x"}},"op":"gt","right":{"value":25}}`, "condition.left.indicator.series_type"},
		{"control character in symbol", "AA\u0000PL", `{"left":{"price":{}},"op":"gt","right":{"value":1}}`, "symbols[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Compile(Spec{Symbols: []string{c.symbol}, Condition: json.RawMessage(c.cond)})
			if err == nil {
				t.Fatal("accepted")
			}
			if !strings.HasPrefix(err.Error(), c.path+": ") {
				t.Fatalf("error %q, want it to start with %q", err, c.path+": ")
			}
		})
	}
}
