package indicator

// EMA is the exponential moving average with alpha = 2/(n+1), seeded with the SMA of the first n values.
type EMA struct {
	n     int
	alpha float64
	seed  float64
	count int
	v     float64
}

// NewEMA returns an EMA over n values.
func NewEMA(n int) *EMA { return &EMA{n: n, alpha: 2 / float64(n+1)} }

func (e *EMA) Update(x float64) {
	e.count++
	switch {
	case e.count < e.n:
		e.seed += x
	case e.count == e.n:
		e.v = (e.seed + x) / float64(e.n)
	default:
		e.v += e.alpha * (x - e.v)
	}
}

func (e *EMA) Clone() Indicator { return e.clone() }

func (e *EMA) clone() *EMA {
	c := *e
	return &c
}

func (e *EMA) Value(string) (float64, bool) { return e.v, e.count >= e.n }

func init() {
	Register(Kind{Name: "ema", Outputs: []string{"ema"}, Params: []string{"time_period"}, New: func(p Params) (Indicator, error) {
		n, err := p.int("time_period", 9)
		if err != nil {
			return nil, err
		}
		return NewEMA(n), nil
	}})
}
