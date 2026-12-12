package news

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"tripwire/app/alert"
	"tripwire/app/daily"
	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/twelvedata"
)

type fakeFeed struct{ items []Item }

func (f *fakeFeed) Latest(context.Context, string) ([]Item, error) { return f.items, nil }

func TestNewsFiresOncePerFreshItem(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	feed := &fakeFeed{items: []Item{{ID: "1", Title: "Old news", Time: time.Unix(1000, 0)}}}
	data := daily.NewData(twelvedata.NewClient("http://127.0.0.1:1", "", twelvedata.NewLimiter(610), log))
	w := NewRunner(log, feed, data, NewRepository(d))
	rules := rule.NewService(rule.NewRepository(d), map[rule.Mode]rule.Runner{rule.ModeNews: w})
	all, err := rules.Create(ctx, "u", rule.Spec{Symbols: []string{"AAPL"}, Condition: json.RawMessage(`{"left":{"news":{}},"op":"gt","right":{"value":0}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if all.Mode != rule.ModeNews {
		t.Fatalf("mode %s", all.Mode)
	}
	if _, err := rules.Create(ctx, "u", rule.Spec{Symbols: []string{"AAPL"}, Condition: json.RawMessage(`{"left":{"news":{"contains":"dividend"}},"op":"gt","right":{"value":0}}`)}); err != nil {
		t.Fatal(err)
	}
	poll := func() {
		if err := w.poll(ctx, "AAPL"); err != nil {
			t.Fatal(err)
		}
	}
	poll() // baseline: the old item never fires
	feed.items = append(feed.items, Item{ID: "2", Title: "Apple raises dividend", Time: time.Unix(2000, 0)}, Item{ID: "3", Title: "Apple ships", Time: time.Unix(3000, 0)})
	poll()
	poll() // nothing new
	got, err := alert.NewRepository(d).List(ctx, "u", time.Unix(0, 0), 100)
	if err != nil {
		t.Fatal(err)
	}
	// Rule 1 fires for items 2 and 3; rule 2 only for the dividend headline.
	if len(got) != 3 {
		t.Fatalf("got %d alerts, want 3: %+v", len(got), got)
	}
	ids := map[string]int{}
	for _, a := range got {
		ids[a.Values["news_id"].(string)]++
	}
	if ids["2"] != 2 || ids["3"] != 1 || ids["1"] != 0 {
		t.Fatalf("alerts per item: %v", ids)
	}
}

// At creation, news from the last day counts as fresh and fires once; older news never does.
func TestNewsFiresForFreshItemsAtCreation(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now()
	feed := &fakeFeed{items: []Item{
		{ID: "old", Title: "Three days ago", Time: now.Add(-72 * time.Hour)},
		{ID: "fresh", Title: "An hour ago", Time: now.Add(-time.Hour)},
	}}
	data := daily.NewData(twelvedata.NewClient("http://127.0.0.1:1", "", twelvedata.NewLimiter(610), log))
	w := NewRunner(log, feed, data, NewRepository(d))
	rules := rule.NewService(rule.NewRepository(d), map[rule.Mode]rule.Runner{rule.ModeNews: w})
	if _, err := rules.Create(ctx, "u", rule.Spec{Symbols: []string{"MSFT"}, Condition: json.RawMessage(`{"left":{"news":{}},"op":"gt","right":{"value":0}}`)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := w.poll(ctx, "MSFT"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := alert.NewRepository(d).List(ctx, "u", time.Unix(0, 0), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Values["news_id"] != "fresh" {
		t.Fatalf("got %+v", got)
	}
}
