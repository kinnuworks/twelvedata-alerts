// Package market is the stream engine: it turns ticks from the WebSocket and from POST /eval/ticks
// into candles, indicators and alerts, through one code path and one ordered loop.
package market

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"tripwire/platform/twelvedata"

	"github.com/google/uuid"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// EvalPrefix marks symbols that exist only for /eval/ticks.
const EvalPrefix = "EVAL:"

// IsEval reports whether a symbol is an eval symbol.
func IsEval(sym string) bool { return strings.HasPrefix(strings.ToUpper(sym), EvalPrefix) }

func key(sym string) string { return strings.ToUpper(strings.TrimSpace(sym)) }

// History fetches past candle closes for warm-up (oldest first, open times in UTC).
type History interface {
	Closes(ctx context.Context, symbol, interval string) ([]Close, error)
}

// Close is one historical candle.
type Close struct {
	Start time.Time
	Value float64
}

// Subscriber is told which live symbols the engine needs.
type Subscriber interface{ SetSymbols([]string) }

// ValidationError is a bad eval request; nothing from it was applied.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// Service is the stream engine. All state is owned by one goroutine (run); everything else talks
// to it through closures, so ticks, rule changes and eval batches are applied in one order.
type Service struct {
	log     *slog.Logger
	repo    *Repository
	history History
	sub     Subscriber

	jobs  chan func()
	ticks chan Tick
	ready chan struct{}

	// owned by the loop
	rules       map[string]*rule.Rule
	bySymbol    map[string]map[string]*rule.Rule
	symbols     map[string]*symbol
	states      map[string]*rule.State
	watching    map[string][]watch // symbol -> its rules in id order, with their state; rebuilt after a change
	saved       map[string]rule.State
	lastEvalSeq int64

	stats Stats
	lat   []float64 // recent live tick latencies, a ring of latencyWindow
	latAt int
	mu    sync.Mutex // guards stats
	now   func() time.Time
	// streamDrops counts live ticks dropped because the loop was behind.
	streamDrops atomic.Int64
}

// Stats are the engine's counters for /stats.
type Stats struct {
	Rules         int     `json:"stream_rules"`
	Symbols       int     `json:"symbols"`
	LiveSymbols   int     `json:"live_symbols"`
	Ticks         int64   `json:"ticks_processed"`
	Corrections   int64   `json:"candle_corrections"` // WebSocket prices for an older minute, applied to the closed candle
	Evaluations   int64   `json:"rule_evaluations"`
	Alerts        int64   `json:"alerts_fired"`
	LastLatencyMS float64 `json:"last_tick_latency_ms"`
	MaxLatencyMS  float64 `json:"max_tick_latency_ms"`
	AvgLatencyMS  float64 `json:"avg_tick_latency_ms"`
	P50LatencyMS  float64 `json:"p50_tick_latency_ms"`
	P99LatencyMS  float64 `json:"p99_tick_latency_ms"`
	Restored      int     `json:"eval_ticks_replayed_at_start"`
	RestoreMS     float64 `json:"restore_ms"`
	Indicators    int     `json:"indicator_series"`
	Drops         int64   `json:"stream_ticks_dropped"`
	Ready         bool    `json:"ready"`
}

// NewService returns the engine; call Run to start it.
func NewService(log *slog.Logger, repo *Repository, history History, sub Subscriber) *Service {
	return &Service{
		log: log, repo: repo, history: history, sub: sub,
		jobs: make(chan func(), 1024), ticks: make(chan Tick, 1<<16), ready: make(chan struct{}),
		rules: map[string]*rule.Rule{}, bySymbol: map[string]map[string]*rule.Rule{}, watching: map[string][]watch{},
		symbols: map[string]*symbol{}, states: map[string]*rule.State{}, now: time.Now,
	}
}

// Run restores state (stream rules, live states, a replay of every eval tick), then serves ticks
// and jobs until ctx ends. The HTTP server is already listening while it restores.
func (s *Service) Run(ctx context.Context, rules []*rule.Rule) error {
	if err := s.restore(ctx, rules); err != nil {
		return err
	}
	close(s.ready)
	s.publishSymbols()
	for {
		select {
		case <-ctx.Done():
			return nil
		case job := <-s.jobs:
			job()
		case t := <-s.ticks:
			s.liveTick(ctx, t)
		}
	}
}

// do runs fn on the loop and waits for it.
func (s *Service) do(ctx context.Context, fn func() error) error {
	select {
	case <-s.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	done := make(chan error, 1)
	select {
	case s.jobs <- func() { done <- fn() }:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// The job still runs; its result is what the next request will see.
		return ctx.Err()
	}
}

// OnStreamTick queues a WebSocket tick.
func (s *Service) OnStreamTick(t Tick) {
	select {
	case s.ticks <- t:
	default:
		s.streamDrops.Add(1)
	}
}

func (s *Service) restore(ctx context.Context, rules []*rule.Rule) error {
	saved, err := s.repo.States(ctx)
	if err != nil {
		return err
	}
	s.saved = saved
	var stream []*rule.Rule
	for _, r := range rules {
		if r.Mode == rule.ModeStream {
			stream = append(stream, r)
		}
	}
	sort.SliceStable(stream, func(i, j int) bool { return stream[i].TickSeq < stream[j].TickSeq })
	next := 0
	start := time.Now()
	replayed := 0
	err = s.repo.EvalTicks(ctx, func(seq int64, t Tick) error {
		for next < len(stream) && stream[next].TickSeq < seq {
			s.register(stream[next])
			next++
		}
		s.apply(t, true)
		s.lastEvalSeq = seq
		replayed++
		return nil
	})
	if err != nil {
		return err
	}
	for ; next < len(stream); next++ {
		s.register(stream[next])
	}
	s.saved = nil
	// Replay rebuilt every state; alerts from it are already stored. Reset the counters.
	s.mu.Lock()
	s.stats = Stats{Restored: replayed, RestoreMS: float64(time.Since(start).Microseconds()) / 1000}
	s.mu.Unlock()
	s.log.Info("stream engine restored", "rules", len(stream), "eval_ticks_replayed", replayed, "took", time.Since(start).Round(time.Millisecond))
	return nil
}

// Add starts watching a stream rule (rule.Runner).
func (s *Service) Add(ctx context.Context, r *rule.Rule, persist func(int64) error) error {
	return s.do(ctx, func() error {
		if err := persist(s.lastEvalSeq); err != nil {
			return err
		}
		s.register(r)
		s.publishSymbols()
		return nil
	})
}

// Remove stops watching a rule (rule.Runner).
func (s *Service) Remove(ctx context.Context, r *rule.Rule) error {
	return s.do(ctx, func() error {
		s.unregister(r.ID)
		s.publishSymbols()
		return nil
	})
}

func (s *Service) register(r *rule.Rule) {
	s.rules[r.ID] = r
	for _, sym := range r.Symbols {
		k := key(sym)
		sy := s.symbol(k, sym)
		if s.bySymbol[k] == nil {
			s.bySymbol[k] = map[string]*rule.Rule{}
		}
		s.bySymbol[k][r.ID] = r
		st := r.NewState()
		if saved, ok := s.saved[stateKey(r.ID, k)]; ok && !sy.eval {
			st.Active, st.Fires = saved.Active, saved.Fires
		}
		s.states[stateKey(r.ID, k)] = st
		delete(s.watching, k)
		for _, ind := range r.Indicators() {
			s.addIndicator(sy, ind)
		}
	}
}

func (s *Service) unregister(id string) {
	r, ok := s.rules[id]
	if !ok {
		return
	}
	delete(s.rules, id)
	for _, sym := range r.Symbols {
		k := key(sym)
		delete(s.bySymbol[k], id)
		delete(s.states, stateKey(id, k))
		delete(s.watching, k)
		sy := s.symbols[k]
		if sy == nil {
			continue
		}
		for _, ind := range r.Indicators() {
			se := sy.series[ind.Every]
			if se == nil {
				continue
			}
			if c := se.inds[ind.SeriesKey()]; c != nil {
				c.refs--
				if c.refs <= 0 {
					delete(se.inds, ind.SeriesKey())
				}
			}
			if len(se.inds) == 0 && !sy.eval {
				delete(sy.series, ind.Every)
			}
		}
		if len(s.bySymbol[k]) == 0 {
			delete(s.bySymbol, k)
			if !sy.eval {
				delete(s.symbols, k) // eval symbols keep their last timestamp for ordering
			}
		}
	}
}

func (s *Service) symbol(k, name string) *symbol {
	sy, ok := s.symbols[k]
	if !ok {
		sy = &symbol{name: name, eval: IsEval(k), series: map[string]*series{}}
		if sy.eval {
			// An EVAL: symbol builds every stream interval's candles from its first tick, the way
			// a live symbol has them from /time_series.
			for iv, d := range rule.StreamIntervals {
				sy.series[iv] = &series{interval: iv, dur: d, inds: map[string]*calc{}, keep: EvalHistory}
			}
		}
		s.symbols[k] = sy
	}
	return sy
}

func (s *Service) addIndicator(sy *symbol, ind rule.Indicator) {
	se, ok := sy.series[ind.Every]
	if !ok {
		se = &series{interval: ind.Every, dur: rule.StreamIntervals[ind.Every], inds: map[string]*calc{}, corrects: !sy.eval}
		sy.series[ind.Every] = se
	}
	if c, ok := se.inds[ind.SeriesKey()]; ok {
		c.refs++
		return
	}
	calcInd, err := rule.NewIndicatorState(ind)
	if err != nil {
		s.log.Error("indicator", "err", err)
		return
	}
	for _, x := range se.hist {
		calcInd.Update(x)
	}
	se.inds[ind.SeriesKey()] = &calc{spec: ind, ind: calcInd, refs: 1, warm: sy.eval}
	if !sy.eval {
		s.warmUp(sy, se)
	}
}

// warmUp fetches history for a live series in the background and hands it to the loop.
func (s *Service) warmUp(sy *symbol, se *series) {
	if se.fetching || s.history == nil {
		return
	}
	se.fetching = true
	name, interval := sy.name, se.interval
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		closes, err := s.history.Closes(ctx, name, interval)
		s.jobs <- func() { s.applyWarmUp(name, interval, closes, err) }
	}()
}

func (s *Service) applyWarmUp(name, interval string, closes []Close, err error) {
	sy := s.symbols[key(name)]
	if sy == nil {
		return
	}
	se := sy.series[interval]
	if se == nil {
		return
	}
	se.fetching = false
	if err != nil {
		se.fails++
		wait := min(WarmUpRetryAfterError<<min(se.fails-1, 5), 30*time.Minute)
		if twelvedata.Rejected(err) {
			wait = WarmUpRetryRejected
		}
		s.log.Warn("warm-up failed", "symbol", name, "interval", interval, "err", err, "retry_in", wait)
		time.AfterFunc(wait, func() {
			s.jobs <- func() {
				if sy := s.symbols[key(name)]; sy != nil {
					if se := sy.series[interval]; se != nil {
						s.warmUp(sy, se)
					}
				}
			}
		})
		return
	}
	se.fails = 0
	// History ends before the candle that is open now: the stream builds that one, and the
	// candles closed since the request are in each calc's pending list.
	cutoff := bucketOf(s.now().UTC(), se.dur)
	if se.open {
		cutoff = se.bucket
	}
	// The API publishes a closed candle some seconds after it closes. If history stops short of
	// the candle just before the stream's own, and that candle closed only moments ago, ask again
	// shortly rather than leave a gap in the indicators.
	for _, c := range se.inds {
		if c.warm {
			continue
		}
		limit := cutoff
		if len(c.pending) > 0 && c.pending[0].Start.Before(limit) {
			limit = c.pending[0].Start
		}
		want := limit.Add(-se.dur)
		var last time.Time
		for _, h := range closes {
			if h.Start.Before(limit) && h.Start.After(last) {
				last = h.Start
			}
		}
		since := s.now().Sub(limit)
		missing := len(closes) > 0 && last.Before(want)
		// A longer candle is listed before its last minute is in; its close is then a minute old.
		unsettled := se.dur > time.Minute && !last.Before(want) && since < WarmUpSettle
		if (missing || unsettled) && since < WarmUpPatience {
			wait := WarmUpRetry
			if unsettled {
				wait = WarmUpSettle - since
			}
			se.fetching = true
			time.AfterFunc(wait, func() {
				s.jobs <- func() {
					se.fetching = false
					if sy := s.symbols[key(name)]; sy != nil && sy.series[interval] == se {
						s.warmUp(sy, se)
					}
				}
			})
			return
		}
	}
	for _, c := range se.inds {
		if c.warm {
			continue
		}
		// History up to the first candle the stream closed itself (or the open candle), so no
		// candle is counted twice or lost, whatever the API had when it answered.
		limit := cutoff
		if len(c.pending) > 0 && c.pending[0].Start.Before(limit) {
			limit = c.pending[0].Start
		}
		var kept []float64
		for _, h := range closes {
			if h.Start.Before(limit) {
				kept = append(kept, h.Value)
			}
		}
		fresh, err := rule.NewIndicatorState(c.spec)
		if err != nil {
			continue
		}
		for _, x := range kept {
			fresh.Update(x)
		}
		for i, x := range c.pending {
			if i == len(c.pending)-1 {
				c.before = fresh.Clone()
			}
			fresh.Update(x.Value)
		}
		c.ind, c.pending, c.warm = fresh, nil, true
	}
}

// liveTick applies one WebSocket tick and saves what it changed.
func (s *Service) liveTick(ctx context.Context, t Tick) {
	k := key(t.Symbol)
	sy, ok := s.symbols[k]
	if !ok || sy.eval {
		return
	}
	received := t.Arrived
	if received.IsZero() {
		received = s.now()
	}
	if t.Time.Before(sy.last) {
		s.correct(sy, t)
		s.mu.Lock()
		s.stats.Ticks++
		s.stats.Corrections++
		s.mu.Unlock()
		return
	}
	if t.Time.After(received) {
		t.Time = received // the stream's clock may run ahead of ours; never trigger after detection
	}
	t.Arrived = received
	alerts, states := s.apply(t, false)
	if len(alerts) > 0 || len(states) > 0 {
		if _, err := s.repo.Commit(ctx, nil, alerts, states); err != nil {
			s.log.Error("save stream alerts", "err", err)
		}
	}
	s.observe(received)
}

// correct applies a WebSocket price stamped with an older minute than the symbol's last one. The
// organisers: "An event with an older minute is a correction to a closed candle's close." The
// candle's close and the indicators on it change, the current price stays the latest, and nothing
// fires, because a crossing counts only on the tick that closes its candle. Rules take the
// corrected values in as their previous values, so the next tick can't see a crossing that no
// candle close made.
func (s *Service) correct(sy *symbol, t Tick) {
	changed := false
	for _, se := range sy.series {
		changed = se.correct(t.Time, t.Price) || changed
	}
	k := key(t.Symbol)
	if !changed || len(s.bySymbol[k]) == 0 {
		return
	}
	e := env{sy}
	for _, w := range s.watchers(k, s.bySymbol[k]) {
		if !sy.warming(w.r) {
			w.r.Observe(e, w.st)
		}
	}
}

// apply runs one tick through the candles, indicators and the symbol's rules. It returns the
// alerts fired and the live states that changed. In replay it returns nothing to save.
func (s *Service) apply(t Tick, replay bool) ([]alert.Alert, []StateRow) {
	k := key(t.Symbol)
	sy, ok := s.symbols[k]
	if !ok {
		sy = s.symbol(k, t.Symbol)
	}
	for _, se := range sy.series {
		se.onTick(t.Time, t.Price)
	}
	sy.price, sy.has, sy.last = t.Price, true, t.Time
	rules := s.bySymbol[k]
	if len(rules) == 0 {
		return nil, nil
	}
	e := env{sy}
	now := s.now().UTC()
	at := t.Time
	if !t.Arrived.IsZero() {
		at = t.Arrived
	}
	var alerts []alert.Alert
	var states []StateRow
	ws := s.watchers(k, rules)
	for _, w := range ws {
		id, r, st := w.id, w.r, w.st
		if sy.warming(r) {
			continue
		}
		was := st.Active
		fired, vals := r.Step(e, st)
		if !sy.eval && (fired || st.Active != was) {
			states = append(states, StateRow{RuleID: id, Symbol: k, State: *st})
		}
		if fired {
			alerts = append(alerts, alert.Alert{
				ID: newAlertID(), UserID: r.UserID, RuleID: id, Symbol: symbolAsWritten(r, k), Seq: st.Fires,
				TriggeredAt: at, DetectedAt: now, Values: vals,
			})
		}
	}
	s.mu.Lock()
	s.stats.Ticks++
	s.stats.Evaluations += int64(len(ws))
	s.stats.Alerts += int64(len(alerts))
	s.mu.Unlock()
	if replay {
		return nil, nil
	}
	return alerts, states
}

// WarmUpRetry is how long to wait before asking again for history that lacks the newest closed
// candle; WarmUpPatience is how long after that candle closed we keep asking. WarmUpSettle is how
// long after a candle longer than a minute closes the API takes to add its last minute: before
// that, the API lists the candle with the previous minute's close (measured: +18 s stale, +40 s
// final, 12 Dec), so a warm-up asks again once it has passed.
var (
	WarmUpRetry    = 10 * time.Second
	WarmUpPatience = 2 * time.Minute
	WarmUpSettle   = 60 * time.Second
)

// WarmUpRetryAfterError is the first wait after a failed warm-up; it doubles with each failure
// up to 30 minutes. WarmUpRetryRejected is the wait after the API rejects the symbol itself
// (400, 403, 404), so made-up symbols cost a credit an hour, not one a minute.
var (
	WarmUpRetryAfterError = time.Minute
	WarmUpRetryRejected   = time.Hour
)

// latencyWindow is how many recent live ticks the percentiles cover.
const latencyWindow = 4096

func (s *Service) observe(start time.Time) {
	ms := float64(s.now().Sub(start).Microseconds()) / 1000
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lat) < latencyWindow {
		s.lat = append(s.lat, ms)
	} else {
		s.lat[s.latAt%latencyWindow] = ms
	}
	s.latAt++
	s.stats.LastLatencyMS = ms
	s.stats.MaxLatencyMS = math.Max(s.stats.MaxLatencyMS, ms)
	if s.stats.AvgLatencyMS == 0 {
		s.stats.AvgLatencyMS = ms
	} else {
		s.stats.AvgLatencyMS = 0.99*s.stats.AvgLatencyMS + 0.01*ms
	}
}

// symbolAsWritten returns the symbol as the rule wrote it.
func symbolAsWritten(r *rule.Rule, k string) string {
	for _, sym := range r.Symbols {
		if key(sym) == k {
			return sym
		}
	}
	return k
}

func newAlertID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return "a_" + uuid.NewString()
	}
	return "a_" + id.String()
}

// publishSymbols tells the WebSocket which live symbols rules need.
func (s *Service) publishSymbols() {
	if s.sub == nil {
		return
	}
	out := make([]string, 0, len(s.bySymbol))
	for k := range s.bySymbol {
		if sy := s.symbols[k]; sy != nil && !sy.eval {
			out = append(out, sy.name)
		}
	}
	// If the plan's WebSocket symbol limit binds, the symbols at the end are refused. Crypto and
	// forex trade around the clock, so they go first, then the symbols most rules watch.
	sort.Slice(out, func(i, j int) bool {
		a, b := strings.Contains(out[i], "/"), strings.Contains(out[j], "/")
		if a != b {
			return a
		}
		na, nb := len(s.bySymbol[key(out[i])]), len(s.bySymbol[key(out[j])])
		if na != nb {
			return na > nb
		}
		return out[i] < out[j]
	})
	s.sub.SetSymbols(out)
}

// EvalTicks applies a batch of eval ticks: all of them or none. It returns once every tick has
// been checked against the rules and the alerts are saved.
func (s *Service) EvalTicks(ctx context.Context, ticks []Tick) (int, error) {
	var n int
	err := s.do(ctx, func() error {
		last := map[string]time.Time{}
		for i, t := range ticks {
			k := key(t.Symbol)
			switch {
			case !IsEval(k):
				return &ValidationError{fmt.Sprintf("ticks[%d]: symbol %q must start with %q; live symbols come from the WebSocket", i, t.Symbol, EvalPrefix)}
			case len(k) <= len(EvalPrefix):
				return &ValidationError{fmt.Sprintf("ticks[%d]: symbol %q needs a name after %q", i, t.Symbol, EvalPrefix)}
			case math.IsNaN(t.Price) || math.IsInf(t.Price, 0):
				return &ValidationError{fmt.Sprintf("ticks[%d]: price must be a finite number", i)}
			case t.Time.IsZero():
				return &ValidationError{fmt.Sprintf("ticks[%d]: timestamp is required (RFC 3339)", i)}
			}
			prev, seen := last[k]
			if !seen {
				if sy := s.symbols[k]; sy != nil && sy.has {
					prev, seen = sy.last, true
				}
			}
			if seen && t.Time.Before(prev) {
				return &ValidationError{fmt.Sprintf("ticks[%d]: %s timestamp %s is before the previous tick (%s)", i, t.Symbol,
					t.Time.UTC().Format(alert.TimeLayout), prev.UTC().Format(alert.TimeLayout))}
			}
			last[k] = t.Time
		}
		var alerts []alert.Alert
		for _, t := range ticks {
			a, _ := s.apply(t, false)
			alerts = append(alerts, a...)
		}
		seq, err := s.repo.Commit(context.WithoutCancel(ctx), ticks, alerts, nil)
		if err != nil {
			return fmt.Errorf("save eval ticks: %w", err)
		}
		if seq > 0 {
			s.lastEvalSeq = seq
		}
		n = len(ticks)
		return nil
	})
	return n, err
}

// Snapshot returns the engine's counters.
func (s *Service) Snapshot(ctx context.Context) Stats {
	var st Stats
	_ = s.do(ctx, func() error {
		s.mu.Lock()
		st = s.stats
		lat := append([]float64(nil), s.lat...)
		s.mu.Unlock()
		if len(lat) > 0 {
			sort.Float64s(lat)
			st.P50LatencyMS = lat[len(lat)/2]
			st.P99LatencyMS = lat[len(lat)*99/100]
		}
		st.Rules = len(s.rules)
		st.Symbols = len(s.bySymbol)
		for k := range s.bySymbol {
			if sy := s.symbols[k]; sy != nil && !sy.eval {
				st.LiveSymbols++
			}
		}
		for _, sy := range s.symbols {
			for _, se := range sy.series {
				st.Indicators += len(se.inds)
			}
		}
		return nil
	})
	st.Drops = s.streamDrops.Load()
	select {
	case <-s.ready:
		st.Ready = true
	default:
	}
	return st
}

// SetSubscriber sets who is told which live symbols to stream (before Run).
func (s *Service) SetSubscriber(sub Subscriber) { s.sub = sub }

// SymbolStatus is a stream rule's live state on one symbol.
type SymbolStatus struct {
	Symbol   string       `json:"symbol"`
	Price    *float64     `json:"price"`
	LastTick *time.Time   `json:"last_tick"`
	Warming  bool         `json:"warming"`
	Active   bool         `json:"active"`
	Fires    int64        `json:"fires"`
	Checks   []rule.Check `json:"checks"`
}

// Status reports a stream rule's live values on each symbol, read on the engine loop.
func (s *Service) Status(ctx context.Context, r *rule.Rule) ([]SymbolStatus, error) {
	var out []SymbolStatus
	err := s.do(ctx, func() error {
		for _, sym := range r.Symbols {
			k := key(sym)
			st := SymbolStatus{Symbol: sym, Checks: []rule.Check{}}
			sy := s.symbols[k]
			state := s.states[stateKey(r.ID, k)]
			if state != nil {
				st.Active, st.Fires = state.Active, state.Fires
			}
			if sy != nil {
				if sy.has {
					p, at := sy.price, sy.last
					st.Price, st.LastTick = &p, &at
				}
				st.Warming = sy.warming(r)
				st.Checks = r.Peek(env{sy}, state)
			}
			out = append(out, st)
		}
		return nil
	})
	return out, err
}

// watch is one rule on one symbol, with its state, in the order ticks check them.
type watch struct {
	id string
	r  *rule.Rule
	st *rule.State
}

// watchers returns symbol k's rules in id order (a fixed order keeps replays identical). The list
// is built once after rules change, so a tick neither sorts nor looks up state keys.
func (s *Service) watchers(k string, rules map[string]*rule.Rule) []watch {
	if ws, ok := s.watching[k]; ok {
		return ws
	}
	ws := make([]watch, 0, len(rules))
	for id, r := range rules {
		ws = append(ws, watch{id: id, r: r, st: s.states[stateKey(id, k)]})
	}
	sort.Slice(ws, func(i, j int) bool { return ws[i].id < ws[j].id })
	s.watching[k] = ws
	return ws
}
