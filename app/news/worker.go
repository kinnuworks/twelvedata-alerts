// Package news fires news rules: an alert when a symbol gets a fresh news item from the API, once
// per item. Twelve Data's news feed is /press_releases.
package news

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"tripwire/app/alert"
	"tripwire/app/daily"
	"tripwire/app/rule"
	"tripwire/platform/twelvedata"
)

// Item is one news item.
type Item struct {
	ID    string
	Title string
	Time  time.Time
}

// Feed returns a symbol's latest news items.
type Feed interface {
	Latest(ctx context.Context, symbol string) ([]Item, error)
}

// PressReleases reads Twelve Data's /press_releases.
type PressReleases struct{ Client *twelvedata.Client }

// Latest returns the newest items (up to 10, the API's maximum page).
func (p PressReleases) Latest(ctx context.Context, symbol string) ([]Item, error) {
	raw, err := p.Client.Get(ctx, "press_releases", map[string]string{"symbol": symbol, "outputsize": "10", "timezone": "UTC"})
	if err != nil {
		return nil, err
	}
	var r struct {
		Items []map[string]any `json:"press_releases"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(r.Items))
	for _, it := range r.Items {
		id := fmt.Sprint(it["id"])
		title, _ := it["title"].(string)
		title = html.UnescapeString(title) // the API sends HTML entities ("&amp;")
		ds, _ := it["datetime"].(string)
		t, err := twelvedata.ParseTime(ds)
		if err != nil || id == "" || id == "<nil>" {
			continue
		}
		out = append(out, Item{ID: id, Title: title, Time: t})
	}
	return out, nil
}

// Runner polls the news of every symbol that has news rules (rule.Runner).
type Runner struct {
	log  *slog.Logger
	feed Feed
	data *daily.Data
	repo *Repository
	now  func() time.Time

	mu    sync.Mutex
	rules map[string]*rule.Rule
	next  map[string]time.Time // symbol -> next poll
}

// NewRunner returns the news runner; call Run to start it.
func NewRunner(log *slog.Logger, feed Feed, data *daily.Data, repo *Repository) *Runner {
	return &Runner{log: log, feed: feed, data: data, repo: repo, now: time.Now, rules: map[string]*rule.Rule{}, next: map[string]time.Time{}}
}

// Load registers stored news rules at startup.
func (w *Runner) Load(rules []*rule.Rule) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range rules {
		if r.Mode == rule.ModeNews {
			w.rules[r.ID] = r
		}
	}
}

// Add saves the rule and polls its symbols soon.
func (w *Runner) Add(_ context.Context, r *rule.Rule, persist func(int64) error) error {
	if err := persist(0); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rules[r.ID] = r
	for _, s := range r.Symbols {
		if _, ok := w.next[s]; !ok {
			w.next[s] = time.Time{}
		}
	}
	return nil
}

// Remove stops watching a rule.
func (w *Runner) Remove(_ context.Context, r *rule.Rule) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.rules, r.ID)
	return nil
}

// Count is how many news rules are watched.
func (w *Runner) Count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.rules)
}

// Fresh is how old a news item may be and still alert when a symbol's news is first read: a
// new rule hears about the last day's news, never about older items.
const Fresh = 24 * time.Hour

// Every is how often each symbol is polled, at least: one credit per symbol per poll, and news
// polling takes at most about a third of the minute's credits however many symbols there are.
func Every(symbols int) time.Duration {
	d := time.Duration(symbols/200+1) * time.Minute
	return max(d, 2*time.Minute)
}

// Run polls due symbols until ctx ends.
func (w *Runner) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		for _, sym := range w.due() {
			if err := w.poll(ctx, sym); err != nil && ctx.Err() == nil {
				w.log.Warn("news poll", "symbol", sym, "err", err)
				if twelvedata.Rejected(err) { // an unknown symbol: ask again in an hour, not every pass
					w.mu.Lock()
					w.next[sym] = w.now().Add(time.Hour)
					w.mu.Unlock()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Runner) due() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	symbols := map[string]bool{}
	for _, r := range w.rules {
		for _, s := range r.Symbols {
			symbols[s] = true
		}
	}
	now := w.now()
	var out []string
	for s := range symbols {
		if now.After(w.next[s]) {
			out = append(out, s)
			w.next[s] = now.Add(Every(len(symbols)))
		}
	}
	sort.Strings(out)
	return out
}

func (w *Runner) rulesFor(sym string) []*rule.Rule {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*rule.Rule
	for _, r := range w.rules {
		for _, s := range r.Symbols {
			if s == sym {
				out = append(out, r)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// poll fetches a symbol's news and fires each of its rules once per item that is fresh for that
// rule, oldest first. A rule's first poll records items older than Fresh as its baseline, so a
// new rule gets the last day's news once, whatever other rules on the symbol already handled.
func (w *Runner) poll(ctx context.Context, sym string) error {
	rules := w.rulesFor(sym)
	if len(rules) == 0 {
		return nil
	}
	items, err := w.feed.Latest(ctx, sym)
	if err != nil {
		return err
	}
	seen, err := w.repo.Seen(ctx, sym)
	if err != nil {
		return err
	}
	cutoff := w.now().Add(-Fresh)
	for _, r := range rules {
		if seen[r.ID][baselineID] {
			continue
		}
		if seen[r.ID] == nil {
			seen[r.ID] = map[string]bool{}
		}
		ids := make([]string, 0, len(items))
		for _, it := range items {
			if it.Time.Before(cutoff) {
				ids = append(ids, it.ID)
				seen[r.ID][it.ID] = true
			}
		}
		if err := w.repo.Baseline(ctx, r.ID, sym, ids); err != nil {
			return err
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Time.Before(items[j].Time) })
	for _, it := range items {
		var todo []*rule.Rule
		for _, r := range rules {
			if !seen[r.ID][it.ID] {
				todo = append(todo, r)
			}
		}
		if len(todo) == 0 {
			continue
		}
		if err := w.handle(ctx, sym, it, todo); err != nil {
			return err
		}
	}
	return nil
}

// env serves a news item plus the symbol's daily data.
type env struct {
	daily.DayEnv
	item   Item
	active bool
}

func (e env) News(n rule.News) (float64, bool) {
	if e.active && n.Matches(e.item.Title) {
		return 1, true
	}
	return 0, true
}

// handle checks one item against the rules that haven't handled it yet.
func (w *Runner) handle(ctx context.Context, sym string, it Item, rules []*rule.Rule) error {
	now := w.now().UTC()
	var alerts []alert.Alert
	states := map[string]rule.State{}
	for _, r := range rules {
		base, err := w.data.Latest(ctx, r, sym)
		if err != nil {
			w.log.Warn("news rule data", "rule", r.ID, "err", err)
		}
		st, err := w.repo.State(ctx, r.ID, sym)
		if err != nil {
			return err
		}
		if len(st.Prev) != r.Comparisons() {
			st.Prev = make([]rule.Prev, r.Comparisons())
		}
		fired, vals := r.Step(env{DayEnv: base, item: it, active: true}, &st)
		// Re-arm at once: the next item is a new event.
		r.Step(env{DayEnv: base, item: it}, &st)
		states[r.ID] = st
		if !fired {
			continue
		}
		vals["news_id"], vals["headline"] = it.ID, it.Title
		at := it.Time
		if at.After(now) {
			at = now
		}
		alerts = append(alerts, alert.Alert{ID: newID(), UserID: r.UserID, RuleID: r.ID, Symbol: sym, Seq: st.Fires,
			TriggeredAt: at, DetectedAt: now, Values: vals})
	}
	if len(alerts) > 0 {
		w.log.Info("news fired", "symbol", sym, "item", it.ID, "alerts", len(alerts), "headline", strings.TrimSpace(it.Title))
	}
	return w.repo.Handled(context.WithoutCancel(ctx), sym, it.ID, alerts, states)
}

func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return "a_" + uuid.NewString()
	}
	return "a_" + id.String()
}
