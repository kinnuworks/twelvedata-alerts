// Package daily runs rules on daily candles: backtests over the last N trading days, and live daily
// rules checked once per newly closed candle, with fundamentals through field.
package daily

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"tripwire/app/market/indicator"
	"tripwire/app/rule"
	"tripwire/platform/twelvedata"
)

// Bar is one closed daily candle.
type Bar struct {
	Date  string // YYYY-MM-DD as the API gives it
	Close float64
}

// Data fetches daily candles, indicators and fundamentals through one credit budget, with caching.
type Data struct {
	client *twelvedata.Client
	bars   *cache[[]Bar]
	inds   *cache[map[string]map[string]float64]
	docs   *cache[any]
	kinds  sync.Map // symbol -> instrument type from /time_series meta, e.g. "ETF"
	now    func() time.Time
	log    *slog.Logger
}

// fundsLack lists, per fundamentals endpoint, what a fund lacks: the spec's "earnings for an ETF"
// has no path, even though the API answers /earnings for some ETFs.
var fundsLack = map[string]bool{"earnings": true}

// isFund reports whether the API's instrument type is a fund rather than a company.
func isFund(kind string) bool {
	k := strings.ToLower(kind)
	return strings.Contains(k, "etf") || strings.Contains(k, "fund") || strings.Contains(k, "etn")
}

// NewData returns the daily data source.
func NewData(client *twelvedata.Client) *Data {
	return &Data{
		client: client,
		bars:   newCache[[]Bar](10*time.Minute, 20000),
		inds:   newCache[map[string]map[string]float64](10*time.Minute, 50000),
		docs:   newCache[any](6*time.Hour, 50000),
		now:    time.Now,
		log:    slog.Default(),
	}
}

// History is how many daily candles we fetch: enough for any window we serve (one credit either way).
const History = 400

// Bars returns a symbol's closed daily candles, oldest first. The newest candle is dropped while
// it is still open: for 24-hour markets (crypto, forex) until midnight UTC, for exchanges until the
// evening of its date in the exchange's time zone.
func (d *Data) Bars(ctx context.Context, symbol string) ([]Bar, error) {
	return d.bars.get(ctx, "bars|"+symbol, func(ctx context.Context) ([]Bar, error) {
		s, err := d.client.Series(ctx, symbol, rule.DailyInterval, History)
		if err != nil {
			return nil, err
		}
		return d.toBars(symbol, s), nil
	})
}

// toBars turns a /time_series answer into closed daily candles and notes the instrument type.
func (d *Data) toBars(symbol string, s twelvedata.Series) []Bar {
	d.kinds.Store(symbol, s.Type)
	out := make([]Bar, 0, len(s.Bars))
	for _, b := range s.Bars {
		out = append(out, Bar{Date: b.Date[:min(10, len(b.Date))], Close: b.Close})
	}
	if n := len(out); n > 0 && d.isOpen(out[n-1].Date, symbol, s.Timezone) {
		out = out[:n-1]
	}
	return out
}

// isOpen reports whether the candle dated date is still forming.
func (d *Data) isOpen(date, symbol, tz string) bool {
	now := d.now().UTC()
	if strings.Contains(symbol, "/") || tz == "" || tz == "UTC" {
		return date >= now.Format("2006-01-02")
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)
	today := local.Format("2006-01-02")
	if date > today {
		return true
	}
	// US cash markets settle the daily close shortly after 16:00 local.
	return date == today && local.Hour() < 17
}

// Indicator returns an indicator's values by date (each date maps output name -> value).
func (d *Data) Indicator(ctx context.Context, symbol string, ind rule.Indicator) (map[string]map[string]float64, error) {
	return d.inds.get(ctx, "ind|"+symbol+"|"+ind.SeriesKey(), func(ctx context.Context) (map[string]map[string]float64, error) {
		pts, err := d.client.Indicator(ctx, ind.Name, symbol, rule.DailyInterval, History, ind.QueryParams())
		if err != nil {
			return nil, err
		}
		return byDate(pts), nil
	})
}

func byDate(pts []twelvedata.Point) map[string]map[string]float64 {
	out := make(map[string]map[string]float64, len(pts))
	for _, p := range pts {
		out[p.Date[:min(10, len(p.Date))]] = p.Values
	}
	return out
}

// Need is one rule on one symbol, for Prefetch.
type Need struct {
	Rule   *rule.Rule
	Symbol string
}

// Prefetch loads, in as few calls as it can, the daily candles and indicators these rules need
// and the cache lacks: one call carries up to twelvedata.MaxBatch symbols for one credit. What a
// batch can't serve (a symbol's own error) is left for the single fetch, which reports it.
func (d *Data) Prefetch(ctx context.Context, needs []Need) {
	bars := map[string]bool{}
	type group struct {
		ind     rule.Indicator
		symbols map[string]bool
	}
	inds := map[string]*group{}
	for _, n := range needs {
		if !d.bars.fresh("bars|" + n.Symbol) {
			bars[n.Symbol] = true
		}
		for _, ind := range n.Rule.Indicators() {
			if !ind.Daily() || d.inds.fresh("ind|"+n.Symbol+"|"+ind.SeriesKey()) {
				continue
			}
			g := inds[ind.SeriesKey()]
			if g == nil {
				g = &group{ind: ind, symbols: map[string]bool{}}
				inds[ind.SeriesKey()] = g
			}
			g.symbols[n.Symbol] = true
		}
	}
	if len(bars) > 1 {
		syms := sorted(bars)
		bodies, _, err := d.client.Batch(ctx, "time_series", syms, twelvedata.SeriesParams(rule.DailyInterval, History))
		if err != nil {
			d.log.Warn("batch daily candles", "symbols", len(syms), "err", err)
		}
		for sym, body := range bodies {
			if s, err := twelvedata.ParseSeries(sym, body); err == nil {
				d.bars.put("bars|"+sym, d.toBars(sym, s))
			}
		}
	}
	for key, g := range inds {
		if len(g.symbols) < 2 {
			continue
		}
		syms := sorted(g.symbols)
		bodies, _, err := d.client.Batch(ctx, g.ind.Name, syms, twelvedata.IndicatorParams(rule.DailyInterval, History, g.ind.QueryParams()))
		if err != nil {
			d.log.Warn("batch daily indicator", "indicator", key, "symbols", len(syms), "err", err)
		}
		for sym, body := range bodies {
			if pts, err := twelvedata.ParsePoints(g.ind.Name, sym, body); err == nil {
				d.inds.put("ind|"+sym+"|"+key, byDate(pts))
			}
		}
	}
}

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Document returns an endpoint's response for a symbol (fundamentals), refreshed at least daily.
// A symbol the endpoint has nothing for gives a nil document, so every comparison with it is false.
func (d *Data) Document(ctx context.Context, endpoint, symbol string) (any, error) {
	return d.docs.get(ctx, "doc|"+endpoint+"|"+symbol, func(ctx context.Context) (any, error) {
		raw, err := d.client.Get(ctx, endpoint, map[string]string{"symbol": symbol})
		var apiErr *twelvedata.APIError
		if errors.As(err, &apiErr) && apiErr.Code != 429 && apiErr.Code < 500 {
			return nil, nil // not available for this symbol: the path doesn't exist
		}
		if err != nil {
			return nil, err
		}
		var doc any
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("%s %s: %w", endpoint, symbol, err)
		}
		return doc, nil
	})
}

// pick chooses an indicator's output: the one asked for, else the first line (the spec's default:
// macd, upper_band), which is the one named like the indicator or, for the indicators the engine
// also computes on the stream, their first output; else the only one.
func pick(vals map[string]float64, ind rule.Indicator) (float64, bool) {
	if vals == nil {
		return 0, false
	}
	if ind.Output != "" {
		v, ok := vals[ind.Output]
		return v, ok
	}
	if v, ok := vals[ind.Name]; ok {
		return v, true
	}
	if k, ok := indicator.Lookup(ind.Name); ok {
		v, ok := vals[k.Outputs[0]]
		return v, ok
	}
	if len(vals) == 1 {
		for _, v := range vals {
			return v, true
		}
	}
	return 0, false
}

// DayEnv serves one symbol's data on one daily candle to rule operands.
type DayEnv struct {
	bar    Bar
	hasBar bool
	inds   map[string]map[string]map[string]float64 // series key -> date -> outputs
	docs   map[string]any                           // endpoint -> document
}

func (e DayEnv) Price() (float64, bool) { return e.bar.Close, e.hasBar }

func (e DayEnv) Indicator(i rule.Indicator) (float64, bool) {
	return pick(e.inds[i.SeriesKey()][e.bar.Date], i)
}

func (e DayEnv) Field(f rule.Field) (float64, bool) {
	doc := e.docs[f.Endpoint]
	if doc == nil {
		return 0, false
	}
	if v, ok := f.Lookup(doc); ok {
		return v, true
	}
	// Some endpoints wrap their answer in a key named after themselves: {"statistics": {...}}.
	if m, ok := doc.(map[string]any); ok {
		if inner, ok := m[f.Endpoint]; ok {
			return f.Lookup(inner)
		}
	}
	return 0, false
}

// symbolData is everything one rule needs for one symbol.
type symbolData struct {
	bars []Bar
	env  DayEnv
}

// load fetches a symbol's candles and every indicator and document the rule reads.
func (d *Data) load(ctx context.Context, r *rule.Rule, symbol string) (*symbolData, error) {
	bars, err := d.Bars(ctx, symbol)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", symbol, err)
	}
	sd := &symbolData{bars: bars, env: DayEnv{inds: map[string]map[string]map[string]float64{}, docs: map[string]any{}}}
	for _, ind := range r.Indicators() {
		vals, err := d.Indicator(ctx, symbol, ind)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", symbol, ind.Name, err)
		}
		sd.env.inds[ind.SeriesKey()] = vals
	}
	kind, _ := d.kinds.Load(symbol)
	for _, f := range r.Fields() {
		if _, ok := sd.env.docs[f.Endpoint]; ok {
			continue
		}
		if k, _ := kind.(string); fundsLack[f.Endpoint] && isFund(k) {
			sd.env.docs[f.Endpoint] = nil // no path: every comparison with it is false
			continue
		}
		doc, err := d.Document(ctx, f.Endpoint, symbol)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", symbol, f.Endpoint, err)
		}
		sd.env.docs[f.Endpoint] = doc
	}
	return sd, nil
}

// Latest returns the rule's data for a symbol on its latest closed daily candle (for rules driven by
// events rather than candles, such as news).
func (d *Data) Latest(ctx context.Context, r *rule.Rule, symbol string) (DayEnv, error) {
	sd, err := d.load(ctx, r, symbol)
	if err != nil {
		return DayEnv{}, err
	}
	env := sd.env
	if n := len(sd.bars); n > 0 {
		env.bar = sd.bars[n-1]
		env.hasBar = true
	}
	return env, nil
}
