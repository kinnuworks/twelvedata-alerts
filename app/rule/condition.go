package rule

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// MaxDepth bounds nesting so a hostile rule can't blow the stack.
const MaxDepth = 32

// Node is one node of a condition tree: a group (all / any) or a comparison.
type Node struct {
	All []*Node
	Any []*Node
	Cmp *Comparison
}

// Comparison is `left op right`. ID indexes the rule's per-symbol state (previous values for crossings).
type Comparison struct {
	ID    int
	Left  Operand
	Op    Operator
	Right Operand
}

// ParseError is a validation error with the JSON path that caused it.
type ParseError struct {
	Path string
	Msg  string
}

func (e *ParseError) Error() string { return e.Path + ": " + e.Msg }

func errAt(path, format string, a ...any) error {
	return &ParseError{Path: path, Msg: fmt.Sprintf(format, a...)}
}

// Parse validates a raw condition and returns its tree and the number of comparisons in it.
func Parse(raw json.RawMessage) (*Node, int, error) {
	p := &parser{}
	n, err := p.node(raw, "condition", 0)
	if err != nil {
		return nil, 0, err
	}
	return n, p.next, nil
}

type parser struct{ next int }

func (p *parser) node(raw json.RawMessage, path string, depth int) (*Node, error) {
	if depth > MaxDepth {
		return nil, errAt(path, "nesting is deeper than %d levels", MaxDepth)
	}
	obj, err := object(raw, path)
	if err != nil {
		return nil, err
	}
	_, hasAll := obj["all"]
	_, hasAny := obj["any"]
	_, hasLeft := obj["left"]
	_, hasOp := obj["op"]
	_, hasRight := obj["right"]
	isCmp := hasLeft || hasOp || hasRight
	switch {
	case hasAll && hasAny, (hasAll || hasAny) && isCmp:
		return nil, errAt(path, `a node is either {"all": [...]}, {"any": [...]} or {"left", "op", "right"}, not a mix (got keys %s)`, keys(obj))
	case hasAll:
		if err := only(obj, path, "all"); err != nil {
			return nil, err
		}
		kids, err := p.group(obj["all"], path+".all", depth)
		return &Node{All: kids}, err
	case hasAny:
		if err := only(obj, path, "any"); err != nil {
			return nil, err
		}
		kids, err := p.group(obj["any"], path+".any", depth)
		return &Node{Any: kids}, err
	case isCmp:
		return p.comparison(obj, path)
	default:
		return nil, errAt(path, `expected {"all": [...]}, {"any": [...]} or {"left": ..., "op": ..., "right": ...}, got keys %s`, keys(obj))
	}
}

func (p *parser) group(raw json.RawMessage, path string, depth int) ([]*Node, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errAt(path, "must be an array of conditions")
	}
	if len(items) == 0 {
		return nil, errAt(path, "must have at least one condition")
	}
	out := make([]*Node, 0, len(items))
	for i, it := range items {
		n, err := p.node(it, fmt.Sprintf("%s[%d]", path, i), depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (p *parser) comparison(obj map[string]json.RawMessage, path string) (*Node, error) {
	if err := only(obj, path, "left", "op", "right"); err != nil {
		return nil, err
	}
	for _, k := range []string{"left", "op", "right"} {
		if _, ok := obj[k]; !ok {
			return nil, errAt(path, `missing "%s": a comparison needs "left", "op" and "right"`, k)
		}
	}
	var opName string
	if err := json.Unmarshal(obj["op"], &opName); err != nil {
		return nil, errAt(path+".op", "must be a string, one of %s", strings.Join(OperatorNames(), ", "))
	}
	op, ok := LookupOperator(opName)
	if !ok {
		return nil, errAt(path+".op", "unknown operator %q; use one of %s", opName, strings.Join(OperatorNames(), ", "))
	}
	left, err := ParseOperand(obj["left"], path+".left")
	if err != nil {
		return nil, err
	}
	right, err := ParseOperand(obj["right"], path+".right")
	if err != nil {
		return nil, err
	}
	c := &Comparison{ID: p.next, Left: left, Op: op, Right: right}
	p.next++
	return &Node{Cmp: c}, nil
}

func object(raw json.RawMessage, path string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, errAt(path, "must be a JSON object")
	}
	return obj, nil
}

func only(obj map[string]json.RawMessage, path string, allowed ...string) error {
	for k := range obj {
		found := false
		for _, a := range allowed {
			if k == a {
				found = true
				break
			}
		}
		if !found {
			return errAt(path, "unknown key %q; allowed keys here: %s", k, strings.Join(allowed, ", "))
		}
	}
	return nil
}

func keys(obj map[string]json.RawMessage) string {
	ks := make([]string, 0, len(obj))
	for k := range obj {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return "[" + strings.Join(ks, ", ") + "]"
}

// Walk calls fn for every comparison in the tree, in ID order.
func (n *Node) Walk(fn func(*Comparison)) {
	switch {
	case n.Cmp != nil:
		fn(n.Cmp)
	default:
		for _, k := range n.All {
			k.Walk(fn)
		}
		for _, k := range n.Any {
			k.Walk(fn)
		}
	}
}

// Operands returns every operand in the tree, deduplicated by key.
func (n *Node) Operands() []Operand {
	seen := map[string]bool{}
	var out []Operand
	n.Walk(func(c *Comparison) {
		for _, o := range []Operand{c.Left, c.Right} {
			if !seen[o.Key()] {
				seen[o.Key()] = true
				out = append(out, o)
			}
		}
	})
	return out
}
