package eval_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/alert"
	"tripwire/app/eval"
	"tripwire/app/market"
	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
)

// newRouter wires rules, alerts and /eval/ticks on one running engine, as cmd/serve.go does, with
// no eval token: the organiser calls the endpoint with no Authorization header.
func newRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	engine := market.NewService(log, market.NewRepository(database), nil, nil)
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, nil) }()
	t.Cleanup(func() {
		cancel()
		// Cancelled while restoring is a clean stop too.
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("engine: %v", err)
		}
		_ = database.Close()
	})
	rules := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{rule.ModeStream: engine})
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	rule.NewController(rules).Register(router)
	alert.NewController(alert.NewService(alert.NewRepository(database))).Register(router)
	eval.NewController(engine, "").Register(router)
	return router
}

func send(t *testing.T, router *gin.Engine, method, path, body string) (int, map[string]json.RawMessage) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json") // and nothing else, as the organiser sends
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: not a JSON object: %q", method, path, rec.Body.String())
	}
	return rec.Code, out
}

func createRule(t *testing.T, router *gin.Engine, user, symbol, cond string) string {
	t.Helper()
	code, out := send(t, router, http.MethodPost, "/users/"+user+"/rules", `{"name":"t","symbols":["`+symbol+`"],"condition":`+cond+`}`)
	var id string
	if code != http.StatusCreated || json.Unmarshal(out["rule_id"], &id) != nil || id == "" {
		t.Fatalf("create rule: %d %v", code, out)
	}
	return id
}

type tick struct {
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	Timestamp string  `json:"timestamp"`
}

func ticksBody(ts ...tick) string {
	b, _ := json.Marshal(map[string][]tick{"ticks": ts})
	return string(b)
}

func at(d time.Duration) string {
	return time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).Add(d).Format("2006-01-02T15:04:05.000Z")
}

// postTicks sends ticks and requires the spec's success shape, {"accepted": N}.
func postTicks(t *testing.T, router *gin.Engine, ts ...tick) {
	t.Helper()
	code, out := send(t, router, http.MethodPost, "/eval/ticks", ticksBody(ts...))
	var n int
	if code != http.StatusOK || len(out) != 1 || json.Unmarshal(out["accepted"], &n) != nil || n != len(ts) {
		t.Fatalf(`POST /eval/ticks: %d %v; want 200 {"accepted": %d}`, code, out, len(ts))
	}
}

type firing struct {
	AlertID     string         `json:"alert_id"`
	RuleID      string         `json:"rule_id"`
	Symbol      string         `json:"symbol"`
	TriggeredAt string         `json:"triggered_at"`
	DetectedAt  string         `json:"detected_at"`
	Values      map[string]any `json:"values"`
}

func alerts(t *testing.T, router *gin.Engine, user string) []firing {
	t.Helper()
	code, out := send(t, router, http.MethodGet, "/users/"+user+"/alerts", "")
	var as []firing
	if code != http.StatusOK || json.Unmarshal(out["alerts"], &as) != nil {
		t.Fatalf("GET alerts: %d %v", code, out)
	}
	return as
}

func triggered(as []firing) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.TriggeredAt)
	}
	return out
}

func TestSpecExampleFiresOnceAndIsReadableAtOnce(t *testing.T) {
	router := newRouter(t)
	ruleID := createRule(t, router, "u1", "EVAL:A", `{"left":{"price":{}},"op":"crosses_above","right":{"value":1.085}}`)
	code, out := send(t, router, http.MethodPost, "/eval/ticks", `{"ticks": [
		{"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"},
		{"symbol": "EVAL:A", "price": 1.0852, "timestamp": "2026-12-12T15:00:00.480Z"}
	]}`)
	if code != http.StatusOK || string(out["accepted"]) != "2" || len(out) != 1 {
		t.Fatalf(`got %d %v, want 200 {"accepted": 2}`, code, out)
	}
	// The response comes after the alerts are saved, so they are readable at once.
	got := alerts(t, router, "u1")
	if len(got) != 1 {
		t.Fatalf("got %d alerts, want 1", len(got))
	}
	a := got[0]
	if a.AlertID == "" || a.RuleID != ruleID || a.Symbol != "EVAL:A" || a.TriggeredAt != "2026-12-12T15:00:00.480Z" || a.Values["price"] != 1.0852 {
		t.Fatalf("alert %+v", a)
	}
	if _, err := time.Parse(time.RFC3339Nano, a.DetectedAt); err != nil {
		t.Fatalf("detected_at %q: %v", a.DetectedAt, err)
	}
	if n := len(alerts(t, router, "u2")); n != 0 {
		t.Fatalf("another user sees %d alerts", n)
	}
}

func TestOperatorsAcrossBatches(t *testing.T) {
	router := newRouter(t)
	createRule(t, router, "cross", "EVAL:C", `{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}`)
	createRule(t, router, "below", "EVAL:C", `{"left":{"price":{}},"op":"crosses_below","right":{"value":10}}`)
	createRule(t, router, "true", "EVAL:C", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`)
	createRule(t, router, "false", "EVAL:C", `{"left":{"price":{}},"op":"lt","right":{"value":0}}`)
	createRule(t, router, "nocross", "EVAL:C", `{"left":{"price":{}},"op":"crosses_above","right":{"value":0}}`)
	createRule(t, router, "either", "EVAL:C", `{"any":[{"left":{"price":{}},"op":"gt","right":{"value":0}},{"left":{"price":{}},"op":"lt","right":{"value":0}}]}`)
	createRule(t, router, "band", "EVAL:C", `{"all":[{"left":{"price":{}},"op":"gte","right":{"value":9}},{"left":{"price":{}},"op":"lte","right":{"value":11}}]}`)

	// Two requests; the second continues the first (crossings see the last tick of the first).
	postTicks(t, router, tick{"EVAL:C", 9, at(0)}, tick{"EVAL:C", 11, at(time.Second)}, tick{"EVAL:C", 12, at(2 * time.Second)})
	postTicks(t, router, tick{"EVAL:C", 9, at(3 * time.Second)}, tick{"EVAL:C", 11, at(4 * time.Second)}, tick{"EVAL:C", 10, at(4 * time.Second)})

	want := map[string][]string{
		"cross":   {at(time.Second), at(4 * time.Second)},
		"below":   {at(3 * time.Second)},
		"true":    {at(0)},
		"false":   {},
		"nocross": {},
		"either":  {at(0)},
		"band":    {at(0), at(3 * time.Second)},
	}
	for user, w := range want {
		if got := triggered(alerts(t, router, user)); !reflect.DeepEqual(got, w) {
			t.Errorf("%s fired at %v, want %v", user, got, w)
		}
	}
}

func TestIndicatorFromTickCandles(t *testing.T) {
	router := newRouter(t)
	createRule(t, router, "u", "EVAL:D", `{"left":{"price":{}},"op":"crosses_above","right":{"indicator":{"name":"sma","interval":"1min","time_period":3}}}`)
	// One tick per minute: each closes the previous minute's candle. At 15:04 the SMA of the closed
	// 11, 12, 10 is 11 and 14 crosses above it.
	var ts []tick
	for i, p := range []float64{10, 11, 12, 10, 14} {
		ts = append(ts, tick{"EVAL:D", p, at(time.Duration(i) * time.Minute)})
	}
	postTicks(t, router, ts...)
	got := alerts(t, router, "u")
	if len(got) != 1 || got[0].TriggeredAt != at(4*time.Minute) || got[0].Values["sma(1min,time_period=3)"] != 11.0 || got[0].Values["price"] != 14.0 {
		t.Fatalf("got %+v", got)
	}
}

func TestBatchIsAllOrNothing(t *testing.T) {
	router := newRouter(t)
	createRule(t, router, "u", "EVAL:B", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`)

	code, out := send(t, router, http.MethodPost, "/eval/ticks", ticksBody(tick{"EVAL:B", 5, at(time.Second)}, tick{"EVAL:B", 6, at(0)}))
	var msg string
	_ = json.Unmarshal(out["error"], &msg)
	want := "ticks[1]: EVAL:B timestamp 2026-12-12T15:00:00.000Z is before the previous tick"
	if code != http.StatusBadRequest || len(out) != 1 || !strings.HasPrefix(msg, want) {
		t.Fatalf("got %d %q, want 400 starting %q", code, msg, want)
	}
	if n := len(alerts(t, router, "u")); n != 0 {
		t.Fatalf("a rejected batch fired %d alerts", n)
	}
	// Nothing from the rejected batch was applied: the earlier timestamp is still accepted.
	postTicks(t, router, tick{"EVAL:B", 6, at(0)})
	if n := len(alerts(t, router, "u")); n != 1 {
		t.Fatalf("got %d alerts, want 1", n)
	}
	// Order holds across requests too.
	code, out = send(t, router, http.MethodPost, "/eval/ticks", ticksBody(tick{"EVAL:B", 7, at(-time.Second)}))
	_ = json.Unmarshal(out["error"], &msg)
	if code != http.StatusBadRequest || !strings.HasPrefix(msg, "ticks[0]: EVAL:B timestamp") {
		t.Fatalf("an older tick in a later request: %d %q", code, msg)
	}
}

func TestBadRequestsSayWhatToFix(t *testing.T) {
	router := newRouter(t)
	createRule(t, router, "u", "EVAL:E", `{"left":{"price":{}},"op":"gt","right":{"value":0}}`)
	cases := []struct{ name, body, prefix string }{
		{"not JSON", `{"ticks": [`, "body: "},
		{"ticks not an array", `{"ticks": {"symbol": "EVAL:E"}}`, "body: "},
		{"missing symbol", `{"ticks": [{"price": 1, "timestamp": "2026-12-12T15:00:00Z"}]}`, "ticks[0]: symbol"},
		{"missing price", `{"ticks": [{"symbol": "EVAL:E", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}, {"symbol": "EVAL:E", "timestamp": "2026-12-12T15:00:01Z"}]}`, "ticks[1]: price"},
		{"missing timestamp", `{"ticks": [{"symbol": "EVAL:E", "price": 1}]}`, "ticks[0]: timestamp"},
		{"bad timestamp", `{"ticks": [{"symbol": "EVAL:E", "price": 1, "timestamp": "noon"}]}`, "ticks[0]: timestamp"},
		{"live symbol", `{"ticks": [{"symbol": "EVAL:E", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}, {"symbol": "BTC/USD", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}]}`, "ticks[1]: "},
		{"prefix only", `{"ticks": [{"symbol": "EVAL:", "price": 1, "timestamp": "2026-12-12T15:00:00Z"}]}`, "ticks[0]: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out := send(t, router, http.MethodPost, "/eval/ticks", c.body)
			var msg string
			if code != http.StatusBadRequest || len(out) != 1 || json.Unmarshal(out["error"], &msg) != nil || !strings.HasPrefix(msg, c.prefix) {
				t.Fatalf(`got %d %v, want 400 {"error": "%s..."}`, code, out, c.prefix)
			}
		})
	}
	if n := len(alerts(t, router, "u")); n != 0 {
		t.Fatalf("rejected requests fired %d alerts", n)
	}
	// An empty batch is valid and applies nothing.
	code, out := send(t, router, http.MethodPost, "/eval/ticks", `{"ticks": []}`)
	if code != http.StatusOK || string(out["accepted"]) != "0" {
		t.Fatalf("empty batch: %d %v", code, out)
	}
}

func TestTimestampsAsUnixSeconds(t *testing.T) {
	router := newRouter(t)
	createRule(t, router, "u", "EVAL:N", `{"left":{"price":{}},"op":"crosses_above","right":{"value":1}}`)
	start := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC).Unix()
	code, out := send(t, router, http.MethodPost, "/eval/ticks", fmt.Sprintf(`{"ticks": [
		{"symbol": "EVAL:N", "price": 0.5, "timestamp": %d},
		{"symbol": "EVAL:N", "price": 1.5, "timestamp": "%d.25"}]}`, start, start+1))
	if code != http.StatusOK {
		t.Fatalf("got %d %v", code, out)
	}
	if got := triggered(alerts(t, router, "u")); !reflect.DeepEqual(got, []string{"2026-12-12T15:00:01.250Z"}) {
		t.Fatalf("triggered %v", got)
	}
}

// Requests for different symbols run concurrently (run with -race); each symbol's alerts are
// exactly its own crossings.
func TestConcurrentBatches(t *testing.T) {
	router := newRouter(t)
	const symbols, batches = 8, 15
	for i := range symbols {
		createRule(t, router, fmt.Sprintf("u%d", i), fmt.Sprintf("EVAL:P%d", i), `{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`)
	}
	var wg sync.WaitGroup
	for i := range symbols {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sym := fmt.Sprintf("EVAL:P%d", i)
			for b := range batches {
				base := time.Duration(2*b) * time.Second
				body := ticksBody(tick{sym, 99, at(base)}, tick{sym, 101, at(base + time.Second)})
				req := httptest.NewRequest(http.MethodPost, "/eval/ticks", strings.NewReader(body))
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("%s batch %d: %d %s", sym, b, rec.Code, rec.Body.String())
					return
				}
			}
		}()
	}
	wg.Wait()
	for i := range symbols {
		got := alerts(t, router, fmt.Sprintf("u%d", i))
		if len(got) != batches {
			t.Fatalf("u%d got %d alerts, want %d", i, len(got), batches)
		}
		ids := make([]string, 0, len(got))
		for _, a := range got {
			ids = append(ids, a.AlertID)
		}
		sort.Strings(ids)
		for j := 1; j < len(ids); j++ {
			if ids[j] == ids[j-1] {
				t.Fatalf("alert id %s repeated", ids[j])
			}
		}
	}
}
