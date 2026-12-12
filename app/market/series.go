package market

import (
	"time"

	"tripwire/app/market/indicator"
	"tripwire/app/rule"
)

// Tick is one price for one symbol, from the WebSocket or from POST /eval/ticks.
type Tick struct {
	Symbol string    `json:"symbol"`
	Price  float64   `json:"price"`
	Time   time.Time `json:"timestamp"`
	// Arrived is when a WebSocket price was read from the socket. The feed stamps prices with the
	// quote's minute, which places them in candles; Arrived is the tick's time for its alerts.
	// Zero for eval ticks, whose timestamps are exact.
	Arrived time.Time `json:"-"`
}

// symbol is everything the engine knows about one symbol.
type symbol struct {
	name   string
	eval   bool // EVAL: symbols: ticks only from /eval/ticks, time from their timestamps, no warm-up
	price  float64
	has    bool
	last   time.Time
	series map[string]*series // by interval
}

// series builds one interval's candles from ticks and feeds their closes to its indicators.
type series struct {
	interval string
	dur      time.Duration
	open     bool
	bucket   time.Time // the open candle's start
	close    float64   // the open candle's last price
	inds     map[string]*calc
	last     Close // the candle that closed last; Start is zero before the first
	corrects bool  // live series take corrections, so their indicators keep the state before the last close
	fetching bool
	fails    int       // warm-ups failed in a row, for the retry backoff
	keep     int       // EVAL: symbols keep their last closes so a new indicator starts from them
	hist     []float64 // those closes, oldest first
}

// EvalHistory is how many closed candles per interval an EVAL: symbol keeps.
const EvalHistory = 2000

// calc is one indicator's running computation for one symbol, shared by every rule that reads it.
type calc struct {
	spec    rule.Indicator
	ind     indicator.Indicator
	refs    int
	warm    bool    // has its history (always true for EVAL: symbols)
	pending []Close // candles closed before the warm-up arrived
	// before is the indicator as it was before the last closed candle, to redo that candle when
	// the stream corrects its close. Nil until a candle closes after the warm-up.
	before indicator.Indicator
}

func bucketOf(t time.Time, d time.Duration) time.Time { return t.Truncate(d) }

// onTick rolls the candle: a candle closes when the first tick of the next interval arrives.
func (s *series) onTick(t time.Time, price float64) {
	b := bucketOf(t, s.dur)
	switch {
	case !s.open:
		s.open, s.bucket, s.close = true, b, price
	case b.After(s.bucket):
		s.closeCandle(Close{Start: s.bucket, Value: s.close})
		s.bucket, s.close = b, price
	default:
		s.close = price
	}
}

func (s *series) closeCandle(x Close) {
	s.last = x
	if s.keep > 0 {
		if len(s.hist) >= s.keep {
			s.hist = append(s.hist[:0], s.hist[len(s.hist)-s.keep+1:]...)
		}
		s.hist = append(s.hist, x.Value)
	}
	for _, c := range s.inds {
		if c.warm {
			if s.corrects {
				c.before = c.ind.Clone()
			}
			c.ind.Update(x.Value)
		} else {
			c.pending = append(c.pending, x)
		}
	}
}

// correct replaces the close of the candle that closed last when t falls in it: the WebSocket
// re-sends a minute's price after the next minute began. Each indicator redoes that candle from
// the state it had before it. A t in the open candle changes nothing (its close is a newer price),
// nor does one in an older candle. It reports whether anything changed.
func (s *series) correct(t time.Time, price float64) bool {
	if s.last.Start.IsZero() || !bucketOf(t, s.dur).Equal(s.last.Start) || s.last.Value == price {
		return false
	}
	s.last.Value = price
	if n := len(s.hist); n > 0 {
		s.hist[n-1] = price
	}
	for _, c := range s.inds {
		switch {
		case c.warm && c.before != nil:
			c.ind = c.before.Clone()
			c.ind.Update(price)
		case !c.warm && len(c.pending) > 0 && c.pending[len(c.pending)-1].Start.Equal(s.last.Start):
			c.pending[len(c.pending)-1].Value = price
		}
	}
	return true
}

// warming reports whether a live symbol is still waiting for the history of one of the
// rule's indicators. Such a rule is not evaluated yet: "unknown" must not count as false, or a
// rule that was true before a restart would fire again once its indicator arrives.
func (sy *symbol) warming(r *rule.Rule) bool {
	if sy.eval {
		return false
	}
	for _, ind := range r.Indicators() {
		if se := sy.series[ind.Every]; se != nil {
			if c := se.inds[ind.SeriesKey()]; c != nil && !c.warm {
				return true
			}
		}
	}
	return false
}

// env serves a symbol's data to rule operands.
type env struct{ s *symbol }

func (e env) Price() (float64, bool) { return e.s.price, e.s.has }

func (e env) Indicator(i rule.Indicator) (float64, bool) {
	se, ok := e.s.series[i.Every]
	if !ok {
		return 0, false
	}
	c, ok := se.inds[i.SeriesKey()]
	if !ok || !c.warm {
		return 0, false
	}
	return c.ind.Value(i.Output)
}
