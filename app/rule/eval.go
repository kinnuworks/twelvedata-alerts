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
	L  float64 `json:"l"`
	R  float64 `json:"r"`
	OK bool    `json:"ok"`
}

// NewState returns the state of a rule that hasn't been evaluated yet: inactive, no history.
func (r *Rule) NewState() *State { return &State{Prev: make([]Prev, r.nCmp)} }

// Step evaluates the rule once against env, updates st, and reports whether the rule fires now
// (its condition became true). On firing it returns the operand values it saw.
func (r *Rule) Step(env Env, st *State) (bool, map[string]float64) {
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
	vals := map[string]float64{}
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
		var prev *Pair
		if p := st.Prev[c.ID]; p.OK {
			prev = &Pair{L: p.L, R: p.R}
		}
		st.Prev[c.ID] = Prev{L: l, R: rv, OK: true}
		return c.Op.Holds(prev, Pair{L: l, R: rv})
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
