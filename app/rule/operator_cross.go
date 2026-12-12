package rule

// crossOp holds only at the moment of crossing: on the previous evaluation left <= right and now
// left > right (crosses_above), or the reverse (crosses_below). No previous evaluation is no crossing.
type crossOp struct {
	name  string
	above bool
}

func (o crossOp) Name() string { return o.name }

func (o crossOp) Holds(prev *Pair, cur Pair) bool {
	if prev == nil {
		return false
	}
	if o.above {
		return prev.L <= prev.R && cur.L > cur.R
	}
	return prev.L >= prev.R && cur.L < cur.R
}

func init() {
	RegisterOperator(crossOp{"crosses_above", true})
	RegisterOperator(crossOp{"crosses_below", false})
}
