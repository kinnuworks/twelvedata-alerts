package rule

import (
	"encoding/json"
	"math"
	"strconv"
)

// Value is a constant: {"value": 1.085}.
type Value struct{ V float64 }

func (Value) Kind() string                  { return "value" }
func (v Value) Key() string                 { return "value:" + strconv.FormatFloat(v.V, 'g', -1, 64) }
func (v Value) Resolve(Env) (float64, bool) { return v.V, true }

func init() {
	RegisterOperand("value", func(raw json.RawMessage, path string) (Operand, error) {
		var f float64
		if err := json.Unmarshal(raw, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, errAt(path, "must be a finite number, for example 1.085")
		}
		return Value{f}, nil
	})
}
