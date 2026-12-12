package rule

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits on one rule.
const (
	MaxSymbols     = 500
	MaxNameLen     = 200
	MaxComparisons = 200
	MaxTextLen     = 200  // a news filter or a field path
	MaxUserRules   = 5000 // rules one trader may keep
)

// Compile validates a spec into a rule (without IDs or times).
func Compile(spec Spec) (*Rule, error) {
	if utf8.RuneCountInString(spec.Name) > MaxNameLen {
		return nil, errAt("name", "must be at most %d characters", MaxNameLen)
	}
	if len(spec.Symbols) == 0 {
		return nil, errAt("symbols", `must list at least one symbol, for example ["EUR/USD"]`)
	}
	if len(spec.Symbols) > MaxSymbols {
		return nil, errAt("symbols", "at most %d symbols per rule", MaxSymbols)
	}
	seen := map[string]bool{}
	symbols := make([]string, 0, len(spec.Symbols))
	for i, s := range spec.Symbols {
		s = strings.TrimSpace(s)
		if s == "" || len(s) > 64 || strings.IndexFunc(s, badSymbolRune) >= 0 {
			return nil, errAt(fmt.Sprintf("symbols[%d]", i), "must be a symbol such as AAPL, EUR/USD or BTC/USD")
		}
		// Symbols keep the case they were written in; duplicates differ only in case.
		if k := strings.ToUpper(s); !seen[k] {
			seen[k] = true
			symbols = append(symbols, s)
		}
	}
	if len(spec.Condition) == 0 || string(spec.Condition) == "null" {
		return nil, errAt("condition", `is required: {"all": [...]}, {"any": [...]} or {"left": ..., "op": ..., "right": ...}`)
	}
	r := &Rule{Name: spec.Name, Symbols: symbols, Condition: spec.Condition}
	if err := r.compile(); err != nil {
		return nil, err
	}
	return r, nil
}

// compile parses the condition and decides the mode.
func (r *Rule) compile() error {
	root, n, err := Parse(r.Condition)
	if err != nil {
		return err
	}
	if n > MaxComparisons {
		return errAt("condition", "has %d comparisons; at most %d", n, MaxComparisons)
	}
	r.root, r.nCmp, r.operands = root, n, root.Operands()
	daily, intraday, news := "", "", false
	for _, o := range r.operands {
		switch v := o.(type) {
		case News:
			news = true
		case Indicator:
			if v.Daily() {
				daily = v.Key()
			} else {
				intraday = v.Key()
			}
		case Field:
			daily = v.Key()
		}
	}
	if daily != "" && intraday != "" {
		return errAt("condition", "mixes daily data (%s) with an intraday interval (%s); a rule runs either on the stream or on daily candles, so split it into two rules", daily, intraday)
	}
	if news && intraday != "" {
		return errAt("condition", "news rules are checked per news item and can combine with daily data and fundamentals, not with an intraday interval (%s)", intraday)
	}
	r.Mode = ModeStream
	switch {
	case news:
		r.Mode = ModeNews
	case daily != "":
		r.Mode = ModeDaily
	}
	// Store the condition compactly.
	var v any
	if err := json.Unmarshal(r.Condition, &v); err == nil {
		if b, err := json.Marshal(v); err == nil {
			r.Condition = b
		}
	}
	return nil
}

// Restore recompiles a rule loaded from storage.
func (r *Rule) Restore() error { return r.compile() }

// badSymbolRune is a character no symbol has: spaces, commas, and control characters.
func badSymbolRune(r rune) bool { return r == ',' || unicode.IsSpace(r) || unicode.IsControl(r) }
