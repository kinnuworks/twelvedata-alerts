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

// A clone carries on exactly like the original and independently of it, so a corrected candle
// can be redone from the state before it.
func TestCloneIsExactAndIndependent(t *testing.T) {
	for _, name := range Names() {
		k, _ := Lookup(name)
		orig, _ := k.New(Params{})
		ref, _ := k.New(Params{})
		for i := range 60 {
			x := 100 + 10*math.Sin(float64(i)/3)
			orig.Update(x)
			ref.Update(x)
		}
		c := orig.Clone()
		c.Update(123)
		ref.Update(123)
		orig.Update(77) // must not reach the clone
		for _, out := range k.Outputs {
			got, ok1 := c.Value(out)
			want, ok2 := ref.Value(out)
			if !ok1 || !ok2 || got != want {
				t.Errorf("%s.%s: clone %v (%v), want %v (%v)", name, out, got, ok1, want, ok2)
			}
		}
	}
}
