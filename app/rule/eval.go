package rule

// State is a rule's evaluation state for one symbol.
type State struct {
	// Active is the condition's last result: the rule fires on false -> true.
	Active bool `json:"active"`
	// Fires counts the rule's firings for this symbol; the n-th firing is stored once, as n.
	Fires int64 `json:"fires"`
	// Prev holds each comparison's last values, for crossings.
	Prev []Prev `json:"prev"`
}

// Prev is one comparison's values at the previous evaluation; OK is false when there was none.
type Prev struct {
	Pair
	OK bool `json:"ok"`
}

// NewState returns the state of a rule that hasn't been evaluated yet: inactive, no history.
func (r *Rule) NewState() *State { return &State{Prev: make([]Prev, r.nCmp)} }

// Observe records env's values as each comparison's previous values, without firing and without
// changing whether the rule is active: for values that changed between ticks, such as a corrected
// candle close, so the next tick doesn't see a crossing that no candle close made.
func (r *Rule) Observe(env Env, st *State) {
	if len(st.Prev) != r.nCmp {
		st.Prev = make([]Prev, r.nCmp)
	}
	eval(r.root, env, st)
}

// Step evaluates the rule once against env, updates st, and reports whether the rule fires now
// (its condition became true). On firing it returns the operand values it saw.
func (r *Rule) Step(env Env, st *State) (bool, map[string]any) {
	if len(st.Prev) != r.nCmp {
		st.Prev = make([]Prev, r.nCmp)
	}
	now := eval(r.root, env, st)
	fire := now && !st.Active
	st.Active = now
	if !fire {
		return false, nil
	}
	st.Fires++
	vals := map[string]any{}
	for _, o := range r.operands {
		if o.Kind() == "value" {
			continue
		}
		if v, ok := o.Resolve(env); ok {
			vals[o.Key()] = v
		}
	}
	return true, vals
}

// eval evaluates every node, without short-circuiting, so each crossing sees every evaluation.
func eval(n *Node, env Env, st *State) bool {
	switch {
	case n.Cmp != nil:
		c := n.Cmp
		l, okL := c.Left.Resolve(env)
		rv, okR := c.Right.Resolve(env)
		if !okL || !okR {
			st.Prev[c.ID] = Prev{}
			return false
		}
		cur := Pair{L: l, R: rv}
		var prev *Pair
		if st.Prev[c.ID].OK {
			prev = &st.Prev[c.ID].Pair // points into the state: no allocation per tick
		}
		holds := c.Op.Holds(prev, cur)
		st.Prev[c.ID] = Prev{Pair: cur, OK: true}
		return holds
	case n.All != nil:
		res := true
		for _, k := range n.All {
			if !eval(k, env, st) {
				res = false
			}
		}
		return res
	default:
		res := false
		for _, k := range n.Any {
			if eval(k, env, st) {
				res = true
			}
		}
		return res
	}
}

// Check is one comparison as it stands now, for showing a trader how close a rule is to firing.
type Check struct {
	Left  string   `json:"left"`
	Op    string   `json:"op"`
	Right string   `json:"right"`
	L     *float64 `json:"left_value"`
	R     *float64 `json:"right_value"`
	Holds bool     `json:"holds"`
}

// Peek reports every comparison's current values and whether it would hold now, without
// changing st. A crossing holds only if this value would cross from the previous one.
func (r *Rule) Peek(env Env, st *State) []Check {
	var out []Check
	r.root.Walk(func(c *Comparison) {
		ch := Check{Left: c.Left.Key(), Op: c.Op.Name(), Right: c.Right.Key()}
		l, okL := c.Left.Resolve(env)
		rv, okR := c.Right.Resolve(env)
		if okL {
			ch.L = &l
		}
		if okR {
			ch.R = &rv
		}
		if okL && okR {
			var prev *Pair
			if st != nil && c.ID < len(st.Prev) && st.Prev[c.ID].OK {
				p := st.Prev[c.ID].Pair
				prev = &p
			}
			ch.Holds = c.Op.Holds(prev, Pair{L: l, R: rv})
		}
		out = append(out, ch)
	})
	return out
}
