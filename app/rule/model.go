package rule

import (
	"encoding/json"
	"time"
)

// Mode says what drives a rule's evaluation.
type Mode string

const (
	// ModeStream rules are checked on every tick of their symbols.
	ModeStream Mode = "stream"
	// ModeDaily rules are checked once per closed daily candle.
	ModeDaily Mode = "daily"
	// ModeNews rules are checked once per fresh news item of their symbols.
	ModeNews Mode = "news"
)

// Rule is one trader's rule.
type Rule struct {
	ID        string          `json:"rule_id"`
	UserID    string          `json:"user_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
	Mode      Mode            `json:"mode"`
	CreatedAt time.Time       `json:"created_at"`
	// TickSeq is the last eval tick stored before the rule was created; a replay after a restart
	// shows the rule only the ticks that came after it.
	TickSeq int64 `json:"-"`

	root     *Node
	nCmp     int
	operands []Operand
}

// Spec is the body of POST /users/{user_id}/rules.
type Spec struct {
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
}

// Comparisons is the number of comparisons in the rule's condition.
func (r *Rule) Comparisons() int { return r.nCmp }

// Operands lists the rule's distinct operands.
func (r *Rule) Operands() []Operand { return r.operands }

// Indicators lists the rule's distinct indicator operands.
func (r *Rule) Indicators() []Indicator {
	var out []Indicator
	for _, o := range r.operands {
		if ind, ok := o.(Indicator); ok {
			out = append(out, ind)
		}
	}
	return out
}

// News lists the rule's distinct news operands.
func (r *Rule) News() []News {
	var out []News
	for _, o := range r.operands {
		if n, ok := o.(News); ok {
			out = append(out, n)
		}
	}
	return out
}

// Fields lists the rule's distinct field operands.
func (r *Rule) Fields() []Field {
	var out []Field
	for _, o := range r.operands {
		if f, ok := o.(Field); ok {
			out = append(out, f)
		}
	}
	return out
}
