package indicator

// ROC is the rate of change in percent: (x - x[n ago]) / x[n ago] * 100.
type ROC struct {
	r    *ring // the last n+1 values
	last float64
}

func (c *ROC) Update(x float64) {
	c.r.push(x)
	c.last = x
}

func (c *ROC) Clone() Indicator {
	cp := *c
	cp.r = c.r.clone()
	return &cp
}

func (c *ROC) Value(string) (float64, bool) {
	if !c.r.full() {
		return 0, false
	}
	base := c.r.oldest()
	if base == 0 {
		return 0, false
	}
	return (c.last - base) / base * 100, true
}

func init() {
	Register(Kind{Name: "roc", Outputs: []string{"roc"}, Params: []string{"time_period"}, New: func(p Params) (Indicator, error) {
		n, err := p.int("time_period", 9)
		if err != nil {
			return nil, err
		}
		return &ROC{r: newRing(n + 1)}, nil
	}})
}
