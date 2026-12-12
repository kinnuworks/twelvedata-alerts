package indicator

import (
	"fmt"
	"math"
)

// BBands are Bollinger bands: the SMA of n values, plus and minus sd population standard deviations.
type BBands struct {
	r       *ring
	sum, sq float64
	sd      float64
}

func (b *BBands) Clone() Indicator {
	c := *b
	c.r = b.r.clone()
	return &c
}

func (b *BBands) Update(x float64) {
	old, full := b.r.push(x)
	b.sum += x
	b.sq += x * x
	if full {
		b.sum -= old
		b.sq -= old * old
	}
}

func (b *BBands) Value(out string) (float64, bool) {
	if !b.r.full() {
		return 0, false
	}
	n := float64(len(b.r.buf))
	mid := b.sum / n
	// Recompute the variance from the window to avoid drift from the running sums.
	var v float64
	for _, x := range b.r.buf {
		v += (x - mid) * (x - mid)
	}
	std := math.Sqrt(v / n)
	switch out {
	case "middle_band":
		return mid, true
	case "lower_band":
		return mid - b.sd*std, true
	default:
		return mid + b.sd*std, true
	}
}

func init() {
	Register(Kind{Name: "bbands", Outputs: []string{"upper_band", "middle_band", "lower_band"},
		Params: []string{"time_period", "sd"},
		New: func(p Params) (Indicator, error) {
			n, err := p.int("time_period", 20)
			if err != nil {
				return nil, err
			}
			sd := p.float("sd", 2)
			if sd <= 0 || sd > 100 {
				return nil, fmt.Errorf("sd must be above 0")
			}
			return &BBands{r: newRing(n), sd: sd}, nil
		}})
}
