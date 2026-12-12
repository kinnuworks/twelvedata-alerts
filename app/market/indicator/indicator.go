// Package indicator computes price-based technical indicators incrementally, one closed candle at
// a time, the way Twelve Data defines them, so stream rules never call the API per tick.
package indicator

import (
	"fmt"
	"sort"
)

// Indicator takes one closed candle's value at a time.
type Indicator interface {
	Update(x float64)
	// Value returns the named output ("" for the default) once enough candles have been seen.
	Value(output string) (float64, bool)
	// Clone returns an independent copy, so a corrected candle can be redone from the state before it.
	Clone() Indicator
}

// Params are an indicator's numeric parameters (time_period, sd, fast_period, ...).
type Params map[string]float64

func (p Params) int(name string, def int) (int, error) {
	v, ok := p[name]
	if !ok {
		return def, nil
	}
	if v != float64(int(v)) || v < 1 || v > 5000 {
		return 0, fmt.Errorf("%s must be a whole number from 1 to 5000", name)
	}
	return int(v), nil
}

func (p Params) float(name string, def float64) float64 {
	if v, ok := p[name]; ok {
		return v
	}
	return def
}

// Kind describes one indicator the engine computes itself.
type Kind struct {
	Name    string
	Outputs []string // the first is the default
	Params  []string // accepted numeric parameters
	New     func(p Params) (Indicator, error)
}

var kinds = map[string]Kind{}

// Register adds an indicator kind; each kind registers itself in its own file.
func Register(k Kind) { kinds[k.Name] = k }

// Lookup finds a kind by name.
func Lookup(name string) (Kind, bool) {
	k, ok := kinds[name]
	return k, ok
}

// Names lists every kind the engine computes, sorted.
func Names() []string {
	out := make([]string, 0, len(kinds))
	for k := range kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// HasOutput reports whether the kind has this output ("" is the default).
func (k Kind) HasOutput(out string) bool {
	if out == "" {
		return true
	}
	for _, o := range k.Outputs {
		if o == out {
			return true
		}
	}
	return false
}

// AcceptsParam reports whether the kind takes this numeric parameter.
func (k Kind) AcceptsParam(name string) bool {
	for _, p := range k.Params {
		if p == name {
			return true
		}
	}
	return false
}

// ring keeps the last n values.
type ring struct {
	buf   []float64
	next  int
	count int
}

func newRing(n int) *ring { return &ring{buf: make([]float64, n)} }

// push adds x and returns the value it pushed out (ok when the ring was full).
func (r *ring) push(x float64) (old float64, full bool) {
	full = r.count == len(r.buf)
	old = r.buf[r.next]
	r.buf[r.next] = x
	r.next = (r.next + 1) % len(r.buf)
	if !full {
		r.count++
	}
	return old, full
}

func (r *ring) full() bool { return r.count == len(r.buf) }

func (r *ring) clone() *ring {
	c := *r
	c.buf = append([]float64(nil), r.buf...)
	return &c
}

// oldest is the earliest value still in a full ring.
func (r *ring) oldest() float64 { return r.buf[r.next] }
