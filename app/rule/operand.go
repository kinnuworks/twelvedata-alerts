package rule

import (
	"encoding/json"
	"sort"
	"strings"
)

// Operand is one side of a comparison. Resolve reads its current value from the evaluation
// environment; ok is false when the value doesn't exist (an indicator not warmed up yet, a field
// path missing for this symbol), and a comparison with a missing side is false.
type Operand interface {
	Kind() string
	// Key identifies the operand's data: equal keys read the same value for the same symbol.
	Key() string
	Resolve(env Env) (v float64, ok bool)
}

// Env is where operands read their data. Each kind of data has its own small interface below, and
// an environment implements the ones it can serve; an operand whose source is missing resolves to
// "no value".
type Env any

// Timed is implemented by operands bound to a candle interval.
type Timed interface{ Interval() string }

type operandParser func(raw json.RawMessage, path string) (Operand, error)

var operandParsers = map[string]operandParser{}

// RegisterOperand adds an operand kind; each kind registers itself in its own file.
func RegisterOperand(kind string, p operandParser) { operandParsers[kind] = p }

// OperandKinds lists every operand kind, sorted.
func OperandKinds() []string {
	out := make([]string, 0, len(operandParsers))
	for k := range operandParsers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ParseOperand validates one operand: an object with exactly one known key.
func ParseOperand(raw json.RawMessage, path string) (Operand, error) {
	obj, err := object(raw, path)
	if err != nil {
		return nil, errAt(path, `must be an operand object such as {"value": 1.085} or {"price": {}}; kinds: %s`, strings.Join(OperandKinds(), ", "))
	}
	if len(obj) != 1 {
		return nil, errAt(path, "an operand has exactly one key, one of %s (got %s)", strings.Join(OperandKinds(), ", "), keys(obj))
	}
	for kind, body := range obj {
		p, ok := operandParsers[kind]
		if !ok {
			return nil, errAt(path, "unknown operand %q; use one of %s", kind, strings.Join(OperandKinds(), ", "))
		}
		return p(body, path+"."+kind)
	}
	return nil, errAt(path, "empty operand")
}
