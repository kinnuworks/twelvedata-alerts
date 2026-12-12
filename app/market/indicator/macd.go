package indicator

import "fmt"

// MACD is EMA(fast) - EMA(slow), its signal line EMA(signal) of the MACD line, and their difference.
type MACD struct {
	fast, slow *EMA
	signal     *EMA
}

func (m *MACD) Update(x float64) {
	m.fast.Update(x)
	m.slow.Update(x)
	if line, ok := m.line(); ok {
		m.signal.Update(line)
	}
}

func (m *MACD) Clone() Indicator {
	return &MACD{fast: m.fast.clone(), slow: m.slow.clone(), signal: m.signal.clone()}
}

func (m *MACD) line() (float64, bool) {
	f, ok1 := m.fast.Value("")
	s, ok2 := m.slow.Value("")
	return f - s, ok1 && ok2
}

func (m *MACD) Value(out string) (float64, bool) {
	line, ok := m.line()
	sig, sok := m.signal.Value("")
	if !ok || !sok {
		return 0, false
	}
	switch out {
	case "macd_signal":
		return sig, true
	case "macd_hist":
		return line - sig, true
	default:
		return line, true
	}
}

func init() {
	Register(Kind{Name: "macd", Outputs: []string{"macd", "macd_signal", "macd_hist"},
		Params: []string{"fast_period", "slow_period", "signal_period"},
		New: func(p Params) (Indicator, error) {
			f, err := p.int("fast_period", 12)
			if err != nil {
				return nil, err
			}
			s, err := p.int("slow_period", 26)
			if err != nil {
				return nil, err
			}
			g, err := p.int("signal_period", 9)
			if err != nil {
				return nil, err
			}
			if f >= s {
				return nil, fmt.Errorf("fast_period (%d) must be less than slow_period (%d)", f, s)
			}
			return &MACD{fast: NewEMA(f), slow: NewEMA(s), signal: NewEMA(g)}, nil
		}})
}
