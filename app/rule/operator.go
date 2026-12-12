package rule

import "sort"

// Operator compares the two sides of a comparison. prev is the previous evaluation's values for the
// same rule and symbol, or nil when there was none (no previous tick or candle, or a side was missing).
type Operator interface {
	Name() string
	Holds(prev *Pair, cur Pair) bool
}

// Pair is the value of both sides at one evaluation.
type Pair struct {
	L float64 `json:"l"`
	R float64 `json:"r"`
}

var operators = map[string]Operator{}

// RegisterOperator adds an operator; each operator registers itself in its own file.
func RegisterOperator(op Operator) { operators[op.Name()] = op }

// LookupOperator finds an operator by name.
func LookupOperator(name string) (Operator, bool) {
	op, ok := operators[name]
	return op, ok
}

// OperatorNames lists every operator, sorted.
func OperatorNames() []string {
	out := make([]string, 0, len(operators))
	for k := range operators {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
