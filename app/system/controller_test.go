package system_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/alert"
	"tripwire/app/daily"
	"tripwire/app/market"
	"tripwire/app/news"
	"tripwire/app/rule"
	"tripwire/app/system"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
)

type fixture struct {
	router *gin.Engine
	rules  *rule.Service
	engine *market.Service
}

// newFixture wires /health and /stats on real components, as cmd/serve.go does. The stream and
// the runners are not started, so nothing calls Twelve Data.
func newFixture(t *testing.T, started time.Time, boots int64) *fixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "system.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	td := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	limiter := twelvedata.NewLimiter(610)
	client := twelvedata.NewClient(td.URL, "test", limiter, log)
	engine := market.NewService(log, market.NewRepository(database), nil, nil)
	stream := twelvedata.NewStream("ws://127.0.0.1:1", "test", log, engine.StreamTicks)
	engine.SetSubscriber(stream)
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, nil) }()
	t.Cleanup(func() {
		cancel()
		// Cancelled while restoring is a clean stop too.
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("engine: %v", err)
		}
		td.Close()
		_ = database.Close()
	})
	data := daily.NewData(client)
	runner := daily.NewRunner(log, data, daily.NewRepository(database))
	newsRunner := news.NewRunner(log, news.PressReleases{Client: client}, data, news.NewRepository(database))
	rules := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{
		rule.ModeStream: engine, rule.ModeDaily: runner, rule.ModeNews: newsRunner,
	})
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	system.NewController(system.Counters{Engine: engine, Stream: stream, Limiter: limiter, Daily: runner, News: newsRunner,
		Alerts: alert.NewRepository(database), Started: started, Boots: boots}).Register(router)
	return &fixture{router: router, rules: rules, engine: engine}
}

func (f *fixture) get(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, rec.Code)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET %s: %q is not a JSON object", path, rec.Body.String())
	}
	return out
}

func keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func number(t *testing.T, raw json.RawMessage) float64 {
	t.Helper()
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("want a number, got %s", raw)
	}
	return f
}

func TestHealth(t *testing.T) {
	f := newFixture(t, time.Now().Add(-90*time.Second), 1)
	out := f.get(t, "/health")
	if got := keys(out); !reflect.DeepEqual(got, []string{"status", "uptime_s", "version"}) {
		t.Fatalf("keys %v", got)
	}
	if string(out["status"]) != `"ok"` {
		t.Fatalf("status %s", out["status"])
	}
	// The build's commit (set at build time; "dev" for go run), so a check can say what it ran on.
	if string(out["version"]) != `"`+system.Version+`"` || system.Version == "" {
		t.Fatalf("version %s, want %q", out["version"], system.Version)
	}
	if up := number(t, out["uptime_s"]); up < 90 || up > 95 {
		t.Fatalf("uptime_s %v, want about 90", up)
	}
}

func TestStatsCountWhatTheEngineDid(t *testing.T) {
	f := newFixture(t, time.Now(), 3)
	ctx := context.Background()
	create := func(symbol, cond string) {
		t.Helper()
		if _, err := f.rules.Create(ctx, "u", rule.Spec{Name: "t", Symbols: []string{symbol}, Condition: json.RawMessage(cond)}); err != nil {
			t.Fatal(err)
		}
	}
	create("EVAL:A", `{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}`)
	create("EVAL:A", `{"left":{"indicator":{"name":"ema","interval":"1min","time_period":3}},"op":"gt","right":{"value":0}}`)
	create("BTC/USD", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`)
	create("AAPL", `{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`)
	create("AAPL", `{"left":{"news":{}},"op":"gt","right":{"value":0}}`)
	t0 := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	ticks := []market.Tick{{Symbol: "EVAL:A", Price: 9, Time: t0}, {Symbol: "EVAL:A", Price: 11, Time: t0.Add(time.Second)}, {Symbol: "EVAL:A", Price: 12, Time: t0.Add(2 * time.Second)}}
	if _, err := f.engine.EvalTicks(ctx, ticks); err != nil {
		t.Fatal(err)
	}

	out := f.get(t, "/stats")
	for _, k := range []string{"alerts", "credits", "daily_rules", "duplicates_blocked", "engine", "news_rules", "restarts", "stream", "uptime_s"} {
		if _, ok := out[k]; !ok {
			t.Fatalf("/stats has no %q (keys %v)", k, keys(out))
		}
	}
	if number(t, out["restarts"]) != 2 || number(t, out["duplicates_blocked"]) < 0 {
		t.Fatalf("restarts %s after 3 boots, duplicates_blocked %s", out["restarts"], out["duplicates_blocked"])
	}
	var engine market.Stats
	if err := json.Unmarshal(out["engine"], &engine); err != nil {
		t.Fatal(err)
	}
	if !engine.Ready || engine.Rules != 3 || engine.Symbols != 2 || engine.LiveSymbols != 1 || engine.Ticks != 3 || engine.Alerts != 1 || engine.Evaluations != 6 {
		t.Fatalf("engine %+v", engine)
	}
	if number(t, out["alerts"]) != 1 || number(t, out["daily_rules"]) != 1 || number(t, out["news_rules"]) != 1 {
		t.Fatalf("alerts %s, daily_rules %s, news_rules %s", out["alerts"], out["daily_rules"], out["news_rules"])
	}
	var credits struct {
		Used  *int   `json:"used_this_minute"`
		Per   int    `json:"per_minute"`
		Total *int64 `json:"used_since_start"`
	}
	if err := json.Unmarshal(out["credits"], &credits); err != nil || credits.Per != 610 || credits.Used == nil || *credits.Used != 0 || credits.Total == nil || *credits.Total != 0 {
		t.Fatalf("credits %s", out["credits"])
	}
	var stream twelvedata.Status
	if err := json.Unmarshal(out["stream"], &stream); err != nil || stream.Connected || stream.Wanted != 1 {
		t.Fatalf("stream %s: only BTC/USD is wanted from the WebSocket, and it isn't connected in the test", out["stream"])
	}
}
