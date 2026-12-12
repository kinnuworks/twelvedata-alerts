package indicator

// RSI is Wilder's relative strength index: average gain and loss seeded with the mean of the first
// n changes, then smoothed as avg = (avg*(n-1) + x) / n.
type RSI struct {
	n         int
	prev      float64
	seen      int // values seen
	gain, los float64
}

// NewRSI returns an RSI over n changes.
func NewRSI(n int) *RSI { return &RSI{n: n} }

func (r *RSI) Clone() Indicator {
	c := *r
	return &c
}

func (r *RSI) Update(x float64) {
	r.seen++
	if r.seen == 1 {
		r.prev = x
		return
	}
	ch := x - r.prev
	r.prev = x
	g, l := 0.0, 0.0
	if ch > 0 {
		g = ch
	} else {
		l = -ch
	}
	changes := r.seen - 1
	n := float64(r.n)
	if changes <= r.n {
		r.gain += g
		r.los += l
		if changes == r.n {
			r.gain /= n
			r.los /= n
		}
		return
	}
	r.gain = (r.gain*(n-1) + g) / n
	r.los = (r.los*(n-1) + l) / n
}

func (r *RSI) Value(string) (float64, bool) {
	if r.seen-1 < r.n {
		return 0, false
	}
	if r.los == 0 {
		if r.gain == 0 {
			return 50, true
		}
		return 100, true
	}
	return 100 - 100/(1+r.gain/r.los), true
}

func init() {
	Register(Kind{Name: "rsi", Outputs: []string{"rsi"}, Params: []string{"time_period"}, New: func(p Params) (Indicator, error) {
		n, err := p.int("time_period", 14)
		if err != nil {
			return nil, err
		}
		return NewRSI(n), nil
	}})
}
