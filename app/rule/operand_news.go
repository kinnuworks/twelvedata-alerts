package rule

import (
	"encoding/json"
	"strings"
)

// NewsSource serves the news operand: 1 while the engine is handling a fresh news item for the
// symbol that matches, 0 otherwise.
type NewsSource interface{ News(n News) (float64, bool) }

// News is {"news": {}} or {"news": {"contains": "dividend"}}: a rule like
// {"left": {"news": {}}, "op": "gt", "right": {"value": 0}} fires once per fresh news item.
type News struct{ Contains string }

func (News) Kind() string { return "news" }
func (n News) Key() string {
	if n.Contains == "" {
		return "news"
	}
	return "news(" + n.Contains + ")"
}

func (n News) Resolve(env Env) (float64, bool) {
	if s, ok := env.(NewsSource); ok {
		return s.News(n)
	}
	return 0, false
}

// Matches reports whether a headline passes the filter.
func (n News) Matches(title string) bool {
	return n.Contains == "" || strings.Contains(strings.ToLower(title), strings.ToLower(n.Contains))
}

func init() {
	RegisterOperand("news", func(raw json.RawMessage, path string) (Operand, error) {
		obj, err := object(raw, path)
		if err != nil {
			return nil, errAt(path, `must be {} or {"contains": "<word in the headline>"}`)
		}
		if err := only(obj, path, "contains"); err != nil {
			return nil, err
		}
		var n News
		if c, ok := obj["contains"]; ok {
			if err := json.Unmarshal(c, &n.Contains); err != nil || strings.TrimSpace(n.Contains) == "" {
				return nil, errAt(path+".contains", "must be a non-empty string")
			}
			if len(n.Contains) > MaxTextLen {
				return nil, errAt(path+".contains", "must be at most %d characters", MaxTextLen)
			}
		}
		return n, nil
	})
}
