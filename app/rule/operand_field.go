package rule

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// FieldSource serves fundamentals: the current value at a path in an endpoint's response.
type FieldSource interface{ Field(f Field) (float64, bool) }

// Field is {"field": "earnings.earnings.0.surprise_prc"}: the endpoint, then the path in its
// response; a number in the path is an array index.
type Field struct {
	Endpoint string
	Path     []string
}

func (Field) Kind() string { return "field" }
func (f Field) Key() string {
	return "field:" + f.Endpoint + "." + strings.Join(f.Path, ".")
}

func (f Field) Resolve(env Env) (float64, bool) {
	if s, ok := env.(FieldSource); ok {
		return s.Field(f)
	}
	return 0, false
}

// Lookup walks the path in a decoded JSON response. Numbers may be JSON numbers or numeric strings.
func (f Field) Lookup(doc any) (float64, bool) {
	cur := doc
	for _, seg := range f.Path {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[seg]
			if !ok {
				return 0, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(node) {
				return 0, false
			}
			cur = node[i]
		default:
			return 0, false
		}
	}
	switch v := cur.(type) {
	case float64:
		return v, true
	case json.Number:
		x, err := v.Float64()
		return x, err == nil
	case string:
		x, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "%"), 64)
		return x, err == nil
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

var endpointRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func init() {
	RegisterOperand("field", func(raw json.RawMessage, path string) (Operand, error) {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errAt(path, `must be a string "<endpoint>.<path>", for example "statistics.valuations_metrics.trailing_pe"`)
		}
		if len(s) > MaxTextLen {
			return nil, errAt(path, "must be at most %d characters", MaxTextLen)
		}
		parts := strings.Split(strings.TrimSpace(s), ".")
		if len(parts) < 2 || !endpointRe.MatchString(parts[0]) {
			return nil, errAt(path, `must be "<endpoint>.<path in its response>", for example "earnings.earnings.0.surprise_prc"`)
		}
		for _, p := range parts[1:] {
			if p == "" {
				return nil, errAt(path, "has an empty path segment in %q", s)
			}
		}
		return Field{Endpoint: parts[0], Path: parts[1:]}, nil
	})
}
