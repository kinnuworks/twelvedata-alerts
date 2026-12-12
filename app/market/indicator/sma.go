package indicator

// SMA is the simple moving average of the last time_period values.
type SMA struct {
	r   *ring
	sum float64
}

// NewSMA returns an SMA over n values.
func NewSMA(n int) *SMA { return &SMA{r: newRing(n)} }

func (s *SMA) Update(x float64) {
	old, full := s.r.push(x)
	s.sum += x
	if full {
		s.sum -= old
	}
}

func (s *SMA) Clone() Indicator {
	c := *s
	c.r = s.r.clone()
	return &c
}

func (s *SMA) Value(string) (float64, bool) {
	if !s.r.full() {
		return 0, false
	}
	return s.sum / float64(len(s.r.buf)), true
}

func init() {
	Register(Kind{Name: "sma", Outputs: []string{"sma"}, Params: []string{"time_period"}, New: func(p Params) (Indicator, error) {
		n, err := p.int("time_period", 9)
		if err != nil {
			return nil, err
		}
		return NewSMA(n), nil
	}})
}
