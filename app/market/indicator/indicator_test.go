package indicator

import (
	"math"
	"testing"
)

// The spec: "Without output the rule uses the first line: macd and upper_band."
func TestDefaultIsTheFirstLine(t *testing.T) {
	for _, name := range Names() {
		k, _ := Lookup(name)
		ind, err := k.New(Params{})
		if err != nil {
			t.Fatal(err)
		}
		for i := range 60 {
			ind.Update(100 + 10*math.Sin(float64(i)/3))
		}
		def, ok1 := ind.Value("")
		first, ok2 := ind.Value(k.Outputs[0])
		if !ok1 || !ok2 || def != first {
			t.Errorf("%s: default %v (%v), first line %s %v (%v)", name, def, ok1, k.Outputs[0], first, ok2)
		}
	}
	if k, _ := Lookup("bbands"); k.Outputs[0] != "upper_band" {
		t.Errorf("bbands' first line is %s, want upper_band", k.Outputs[0])
	}
	if k, _ := Lookup("macd"); k.Outputs[0] != "macd" {
		t.Errorf("macd's first line is %s, want macd", k.Outputs[0])
	}
}
