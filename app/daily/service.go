package daily

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"tripwire/app/rule"
	"tripwire/platform/twelvedata"
)

// MaxDays bounds a backtest window.
const MaxDays = History - 30

// Fired is one firing in a backtest.
type Fired struct {
	Symbol      string         `json:"symbol"`
	TriggeredAt string         `json:"triggered_at"`
	Values      map[string]any `json:"values"`
}

// Result is a backtest's answer. Errors lists symbols that couldn't be loaded.
type Result struct {
	Alerts []Fired  `json:"alerts"`
	Days   int      `json:"days"`
	Errors []string `json:"errors,omitempty"`
	Window []string `json:"window,omitempty"`
}

// Service runs backtests.
type Service struct{ data *Data }

// NewService returns the backtest service.
func NewService(data *Data) *Service { return &Service{data: data} }

// ErrIntraday means the rule reads intraday candles, which a daily backtest can't replay.
type ErrIntraday struct{ Key string }

func (e ErrIntraday) Error() string {
	return fmt.Sprintf("backtest replays daily candles, but this rule reads %s; use interval 1day for a backtest", e.Key)
}

// Backtest returns what the rule would have fired over the last `days` closed trading days of each
// symbol. A day is a day with a daily candle for that symbol. The rule starts inactive at the window's
// first day, with the previous day's values available for crossings.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) (Result, error) {
	for _, ind := range r.Indicators() {
		if !ind.Daily() {
			return Result{}, ErrIntraday{ind.Key()}
		}
	}
	ctx = twelvedata.WithPriority(ctx)
	needs := make([]Need, 0, len(r.Symbols))
	for _, sym := range r.Symbols {
		needs = append(needs, Need{Rule: r, Symbol: sym})
	}
	s.data.Prefetch(ctx, needs)
	type out struct {
		fired  []Fired
		err    error
		window []string
	}
	results := make([]out, len(r.Symbols))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, sym := range r.Symbols {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			sd, err := s.data.load(ctx, r, sym)
			if err != nil {
				results[i].err = err
				return
			}
			results[i].fired, results[i].window = replay(r, sym, sd, days)
		}()
	}
	wg.Wait()
	res := Result{Alerts: []Fired{}, Days: days}
	for i, o := range results {
		if o.err != nil {
			res.Errors = append(res.Errors, o.err.Error())
			continue
		}
		res.Alerts = append(res.Alerts, o.fired...)
		if i == 0 && len(o.window) == 2 {
			res.Window = o.window
		}
	}
	if len(res.Errors) == len(r.Symbols) && len(r.Symbols) > 0 {
		return res, fmt.Errorf("no symbol could be loaded: %s", res.Errors[0])
	}
	sort.SliceStable(res.Alerts, func(i, j int) bool { return res.Alerts[i].TriggeredAt < res.Alerts[j].TriggeredAt })
	return res, nil
}

// replay steps the rule through the window and returns its firings and the window's first and last date.
func replay(r *rule.Rule, sym string, sd *symbolData, days int) ([]Fired, []string) {
	bars := sd.bars
	if len(bars) == 0 {
		return nil, nil
	}
	start := max(0, len(bars)-days)
	st := r.NewState()
	if start > 0 {
		warm(r, sd.env, bars[start-1], st)
	}
	var fired []Fired
	for _, b := range bars[start:] {
		env := sd.env
		env.bar, env.hasBar = b, true
		if ok, vals := r.Step(env, st); ok {
			fired = append(fired, Fired{Symbol: sym, TriggeredAt: b.Date, Values: vals})
		}
	}
	return fired, []string{bars[start].Date, bars[len(bars)-1].Date}
}

// warm evaluates the rule on the day before a window, only to record values for crossings: the
// rule still starts the window inactive and unfired.
func warm(r *rule.Rule, env DayEnv, b Bar, st *rule.State) {
	env.bar, env.hasBar = b, true
	fires := st.Fires
	r.Step(env, st)
	st.Active, st.Fires = false, fires
}
