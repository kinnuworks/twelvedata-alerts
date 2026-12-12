package daily

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
	"tripwire/platform/twelvedata"

	"github.com/google/uuid"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// Runner watches live daily rules: each is checked when it's created and then once per newly
// closed daily candle of each symbol (rule.Runner).
type Runner struct {
	log  *slog.Logger
	data *Data
	repo *Repository
	now  func() time.Time

	mu    sync.Mutex
	rules map[string]*rule.Rule
	next  map[string]time.Time // rule|symbol -> when to look for a new candle
	busy  map[string]bool
	jobs  chan job
	kick  chan struct{} // a new rule asks for a sweep soon
}

type job struct {
	r   *rule.Rule
	sym string
}

// NewRunner returns the daily runner; call Run to start it.
func NewRunner(log *slog.Logger, data *Data, repo *Repository) *Runner {
	return &Runner{log: log, data: data, repo: repo, now: time.Now, rules: map[string]*rule.Rule{},
		next: map[string]time.Time{}, busy: map[string]bool{}, jobs: make(chan job, 1<<16), kick: make(chan struct{}, 1)}
}

// Load registers stored daily rules at startup.
func (w *Runner) Load(rules []*rule.Rule) {
	w.mu.Lock()
	n := 0
	for _, r := range rules {
		if r.Mode == rule.ModeDaily {
			w.rules[r.ID] = r
			n++
		}
	}
	w.mu.Unlock()
	if n > 0 {
		w.kickSoon()
	}
}

// kickSoon asks Run for a sweep after KickDelay, so rules that arrive together share one
// batched fetch.
func (w *Runner) kickSoon() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Add saves the rule and checks it at once against the latest closed candle.
func (w *Runner) Add(_ context.Context, r *rule.Rule, persist func(int64) error) error {
	if err := persist(0); err != nil {
		return err
	}
	w.mu.Lock()
	w.rules[r.ID] = r
	w.mu.Unlock()
	// The next sweep finds it due (it has no next check yet) and fetches its data in a batch
	// with every other rule created meanwhile.
	w.kickSoon()
	return nil
}

// Remove stops watching a rule.
func (w *Runner) Remove(_ context.Context, r *rule.Rule) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.rules, r.ID)
	for _, sym := range r.Symbols {
		delete(w.next, r.ID+"|"+sym)
	}
	return nil
}

// Count is how many daily rules are watched.
func (w *Runner) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.rules)
}

func (w *Runner) enqueue(j job) {
	select {
	case w.jobs <- j:
	default:
		w.log.Warn("daily queue full; the next sweep will pick it up", "rule", j.r.ID)
	}
}

// Run checks due rules every minute with a few workers until ctx ends. Rules from Load or Add
// are first checked one KickDelay after they arrive.
func (w *Runner) Run(ctx context.Context, workers int) {
	for range workers {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-w.jobs:
					w.check(ctx, j)
				}
			}
		}()
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.sweep(ctx)
		case <-w.kick:
			select {
			case <-ctx.Done():
				return
			case <-time.After(KickDelay):
			}
			select { // kicks sent while waiting are covered by this sweep
			case <-w.kick:
			default:
			}
			w.sweep(ctx)
		}
	}
}

// sweep queues every rule and symbol whose next candle may have closed.
func (w *Runner) sweep(ctx context.Context) {
	now := w.now()
	w.mu.Lock()
	var due []job
	for _, r := range w.rules {
		for _, sym := range r.Symbols {
			k := r.ID + "|" + sym
			if w.busy[k] {
				continue
			}
			if t, ok := w.next[k]; !ok || !now.Before(t) {
				due = append(due, job{r, sym})
			}
		}
	}
	w.mu.Unlock()
	// One batched fetch for everything due, so thousands of instruments cost tens of credits.
	needs := make([]Need, 0, len(due))
	for _, j := range due {
		needs = append(needs, Need{Rule: j.r, Symbol: j.sym})
	}
	w.data.Prefetch(ctx, needs)
	for _, j := range due {
		w.enqueue(j)
	}
}

// check evaluates every closed candle the rule hasn't seen yet for one symbol.
func (w *Runner) check(ctx context.Context, j job) {
	k := j.r.ID + "|" + j.sym
	w.mu.Lock()
	if w.busy[k] || w.rules[j.r.ID] == nil {
		w.mu.Unlock()
		return
	}
	w.busy[k] = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.busy, k)
		w.mu.Unlock()
	}()

	sd, err := w.data.load(ctx, j.r, j.sym)
	if err != nil {
		w.log.Warn("daily rule data", "rule", j.r.ID, "symbol", j.sym, "err", err)
		wait := 10 * time.Minute
		if twelvedata.Rejected(err) { // an unknown symbol stays unknown
			wait = 6 * time.Hour
		}
		w.setNext(k, w.now().Add(wait))
		return
	}
	if len(sd.bars) == 0 {
		w.setNext(k, w.now().Add(time.Hour))
		return
	}
	st, err := w.repo.Load(ctx, j.r.ID, j.sym)
	if err != nil {
		w.log.Error("daily state", "err", err)
		return
	}
	latest := sd.bars[len(sd.bars)-1]
	var todo []Bar
	if st == nil {
		// A new rule: its first look is the latest closed candle, with the one before for crossings.
		st = &dayState{State: *j.r.NewState()}
		if n := len(sd.bars); n >= 2 {
			warm(j.r, sd.env, sd.bars[n-2], &st.State)
		}
		todo = []Bar{latest}
	} else {
		for _, b := range sd.bars {
			if b.Date > st.LastDate {
				todo = append(todo, b)
			}
		}
	}
	if len(todo) == 0 {
		w.setNext(k, w.now().Add(30*time.Minute))
		return
	}
	var alerts []alert.Alert
	now := w.now().UTC()
	for _, b := range todo {
		env := sd.env
		env.bar, env.hasBar = b, true
		if fired, vals := j.r.Step(env, &st.State); fired {
			day, _ := time.Parse("2006-01-02", b.Date)
			alerts = append(alerts, alert.Alert{ID: newID(), UserID: j.r.UserID, RuleID: j.r.ID, Symbol: j.sym, Seq: st.Fires,
				TriggeredAt: day.UTC(), DetectedAt: now, DateOnly: true, Values: vals})
		}
		st.LastDate = b.Date
	}
	if err := w.repo.Save(context.WithoutCancel(ctx), j.r.ID, j.sym, st, alerts); err != nil {
		w.log.Error("save daily alerts", "err", err)
		return
	}
	if len(alerts) > 0 {
		w.log.Info("daily rule fired", "rule", j.r.ID, "symbol", j.sym, "alerts", len(alerts))
	}
	w.setNext(k, nextClose(latest.Date, j.sym))
}

func (w *Runner) setNext(k string, t time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.next[k] = t
}

// nextClose is when the candle after `date` should be closed and in the API: midnight UTC plus a
// margin for 24-hour markets; for exchanges the next weekday's US close (21:15 UTC covers both
// daylight saving and standard time). A holiday just means one more look half an hour later.
func nextClose(date, symbol string) time.Time {
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		return time.Now().Add(time.Hour)
	}
	if strings.Contains(symbol, "/") {
		return d.AddDate(0, 0, 2).Add(5 * time.Minute)
	}
	n := d.AddDate(0, 0, 1)
	for n.Weekday() == time.Saturday || n.Weekday() == time.Sunday {
		n = n.AddDate(0, 0, 1)
	}
	return n.Add(21*time.Hour + 15*time.Minute)
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return "a_" + uuid.NewString()
	}
	return "a_" + id.String()
}

// SymbolStatus is a daily rule's state on one symbol, on its latest closed candle.
type SymbolStatus struct {
	Symbol string       `json:"symbol"`
	Date   string       `json:"candle_date,omitempty"`
	Close  *float64     `json:"price"`
	Active bool         `json:"active"`
	Fires  int64        `json:"fires"`
	Checks []rule.Check `json:"checks"`
	Error  string       `json:"error,omitempty"`
}

// Status reports a daily rule's values on each symbol's latest closed candle (cached data, so
// it usually costs no credits).
func (w *Runner) Status(ctx context.Context, r *rule.Rule) []SymbolStatus {
	needs := make([]Need, 0, len(r.Symbols))
	for _, sym := range r.Symbols {
		needs = append(needs, Need{Rule: r, Symbol: sym})
	}
	w.data.Prefetch(ctx, needs)
	out := make([]SymbolStatus, 0, len(r.Symbols))
	for _, sym := range r.Symbols {
		st := SymbolStatus{Symbol: sym, Checks: []rule.Check{}}
		env, err := w.data.Latest(ctx, r, sym)
		if err != nil {
			st.Error = err.Error()
			out = append(out, st)
			continue
		}
		saved, err := w.repo.Load(ctx, r.ID, sym)
		state := r.NewState()
		if err == nil && saved != nil {
			s := saved.State
			state = &s
			st.Active, st.Fires = s.Active, s.Fires
		}
		if env.hasBar {
			c := env.bar.Close
			st.Date, st.Close = env.bar.Date, &c
		}
		st.Checks = r.Peek(env, state)
		out = append(out, st)
	}
	return out
}

// KickDelay is how long a new rule waits for others created with it, so their first data comes
// in one batched fetch.
var KickDelay = time.Second
