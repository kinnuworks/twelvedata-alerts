package rule

// compareOp holds when its test holds on the current values; it ignores history.
type compareOp struct {
	name string
	test func(l, r float64) bool
}

func (o compareOp) Name() string                 { return o.name }
func (o compareOp) Holds(_ *Pair, cur Pair) bool { return o.test(cur.L, cur.R) }

func init() {
	RegisterOperator(compareOp{"gt", func(l, r float64) bool { return l > r }})
	RegisterOperator(compareOp{"gte", func(l, r float64) bool { return l >= r }})
	RegisterOperator(compareOp{"lt", func(l, r float64) bool { return l < r }})
	RegisterOperator(compareOp{"lte", func(l, r float64) bool { return l <= r }})
}
