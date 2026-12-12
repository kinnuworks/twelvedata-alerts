package daily_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/daily"
	"tripwire/app/market"
	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
)

// The organiser's candle snapshot (evals/public_candles.json) and cases (evals/public_cases.json).
type snapshotFile struct {
	Candles map[string][]struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
		RSI   float64 `json:"rsi_14"`
		SMA   float64 `json:"sma_20"`
	} `json:"candles"`
	Earnings map[string]json.RawMessage `json:"earnings"`
}

type publicCase struct {
	ID       string          `json:"id"`
	Rule     json.RawMessage `json:"rule"`
	Days     int             `json:"days"`
	Expected []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

func readJSON[T any](t *testing.T, path string) T {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("public eval data not found: %v", err)
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// twelveData is a fake of the API endpoints a backtest reads, served from the snapshot. It counts
// calls per endpoint so tests can check what a backtest spends.
type twelveData struct {
	*httptest.Server
	mu    sync.Mutex
	calls map[string]int
}

func (f *twelveData) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func (f *twelveData) count(paths ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range paths {
		n += f.calls[p]
	}
	return n
}

func newTwelveData(t *testing.T, snap snapshotFile) *twelveData {
	t.Helper()
	f := &twelveData{calls: map[string]int{}}
	fail := func(w http.ResponseWriter, code int, msg string) {
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"code":%d,"message":%q,"status":"error"}`, code, msg)
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(r.URL.Path, "/")
		sym := r.URL.Query().Get("symbol")
		f.mu.Lock()
		f.calls[path]++
		f.mu.Unlock()
		if r.URL.Query().Get("apikey") == "" {
			fail(w, http.StatusUnauthorized, "apikey is missing")
			return
		}
		if path == "earnings" {
			e, ok := snap.Earnings[sym]
			if !ok && sym == "SPY" {
				// Like the real API, /earnings answers for an ETF too; the spec says it has no path.
				e, ok = snap.Earnings["AAPL"]
			}
			if !ok {
				fail(w, http.StatusNotFound, "no earnings for "+sym)
				return
			}
			_, _ = w.Write(e)
			return
		}
		rows, ok := snap.Candles[sym]
		if !ok {
			fail(w, http.StatusBadRequest, "symbol not found: "+sym)
			return
		}
		tz, typ := "America/New_York", "Common Stock"
		switch {
		case sym == "SPY":
			typ = "ETF"
		case strings.Contains(sym, "/"):
			tz, typ = "UTC", "Digital Currency"
		}
		values := make([]map[string]string, 0, len(rows))
		for _, c := range rows {
			v := map[string]string{"datetime": c.Date}
			switch path {
			case "time_series":
				v["close"] = fmt.Sprint(c.Close)
			case "rsi":
				v["rsi"] = fmt.Sprint(c.RSI)
			case "sma":
				v["sma"] = fmt.Sprint(c.SMA)
			default:
				fail(w, http.StatusNotFound, "the snapshot has no "+path)
				return
			}
			values = append(values, v)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta":   map[string]string{"symbol": sym, "interval": "1day", "exchange_timezone": tz, "type": typ},
			"values": values, "status": "ok",
		})
	}))
	t.Cleanup(f.Close)
	return f
}

// newRouter wires the rules API and the backtest as cmd/serve.go does, on the fake API.
func newRouter(t *testing.T, td *twelveData) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "daily.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	client := twelvedata.NewClient(td.URL, "test", twelvedata.NewLimiter(610), log)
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
	data := daily.NewData(client)
	// The daily runner is registered but not started, so only backtests call the fake API.
	rules := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{
		rule.ModeStream: engine,
		rule.ModeDaily:  daily.NewRunner(log, data, daily.NewRepository(database)),
	})
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	rule.NewController(rules).Register(router)
	daily.NewController(daily.NewService(data), rules).Register(router)
	return router
}

func call(t *testing.T, router *gin.Engine, method, path, body string) (int, map[string]json.RawMessage) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%s %s: Content-Type %q", method, path, ct)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: not a JSON object: %q", method, path, rec.Body.String())
	}
	return rec.Code, out
}

func create(t *testing.T, router *gin.Engine, user string, spec json.RawMessage) string {
	t.Helper()
	code, out := call(t, router, http.MethodPost, "/users/"+user+"/rules", string(spec))
	var id string
	if code != http.StatusCreated || json.Unmarshal(out["rule_id"], &id) != nil || id == "" {
		t.Fatalf("create: %d %v", code, out)
	}
	return id
}

// backtested is one firing exactly as GET .../backtest writes it.
type backtested struct {
	Symbol      string         `json:"symbol"`
	TriggeredAt string         `json:"triggered_at"`
	Values      map[string]any `json:"values"`
}

// backtest calls the endpoint and checks the shape the organiser parses:
// {"alerts": [{"symbol", "triggered_at", "values"}]} with triggered_at the candle's date.
func backtest(t *testing.T, router *gin.Engine, user, ruleID, query string) ([]backtested, map[string]json.RawMessage) {
	t.Helper()
	code, out := call(t, router, http.MethodGet, "/users/"+user+"/rules/"+ruleID+"/backtest"+query, "")
	if code != http.StatusOK {
		t.Fatalf("backtest: status %d (%s)", code, out["error"])
	}
	var objs []map[string]json.RawMessage
	if err := json.Unmarshal(out["alerts"], &objs); err != nil || objs == nil {
		t.Fatalf(`"alerts" must be an array, got %s`, out["alerts"])
	}
	res := make([]backtested, 0, len(objs))
	for _, o := range objs {
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, []string{"symbol", "triggered_at", "values"}) {
			t.Fatalf("backtest alert keys %v", keys)
		}
		b, _ := json.Marshal(o)
		var a backtested
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		if _, err := time.Parse(time.DateOnly, a.TriggeredAt); err != nil {
			t.Fatalf("triggered_at %q is not the candle's date", a.TriggeredAt)
		}
		res = append(res, a)
	}
	return res, out
}

// The public daily and fundamentals cases, end to end through the HTTP API as run_evals.py runs them.
func TestBacktestPublicCasesOverHTTP(t *testing.T) {
	snap := readJSON[snapshotFile](t, "../../evals/public_candles.json")
	cases := readJSON[struct {
		Daily        []publicCase `json:"daily"`
		Fundamentals []publicCase `json:"fundamentals"`
	}](t, "../../evals/public_cases.json")
	td := newTwelveData(t, snap)
	router := newRouter(t, td)

	for _, c := range append(cases.Daily, cases.Fundamentals...) {
		t.Run(c.ID, func(t *testing.T) {
			id := create(t, router, "eval-user", c.Rule)
			got, out := backtest(t, router, "eval-user", id, fmt.Sprintf("?days=%d", c.Days))
			var days int
			if json.Unmarshal(out["days"], &days) != nil || days != c.Days {
				t.Fatalf("days %s, want %d", out["days"], c.Days)
			}
			var have, want []string
			for _, a := range got {
				have = append(have, a.Symbol+" "+a.TriggeredAt)
				if len(a.Values) == 0 {
					t.Errorf("%s %s: no values", a.Symbol, a.TriggeredAt)
				}
			}
			for _, e := range c.Expected {
				want = append(want, e.Symbol+" "+e.Date)
			}
			sort.Strings(have)
			sort.Strings(want)
			if !reflect.DeepEqual(have, want) {
				t.Fatalf("got %v\nwant %v", have, want)
			}
		})
	}

	// D01 again: its window is the 30 closed AAPL candles, and the answer comes from the cache.
	before := td.total()
	id := create(t, router, "eval-user", cases.Daily[0].Rule)
	_, out := backtest(t, router, "eval-user", id, "")
	if string(out["days"]) != "30" || string(out["window"]) != `["2026-10-30","2026-12-11"]` {
		t.Fatalf("default window: days %s, window %s", out["days"], out["window"])
	}
	if spent := td.total() - before; spent != 0 {
		t.Fatalf("a repeated backtest spent %d credits, want 0", spent)
	}
}

func TestBacktestRequestErrors(t *testing.T) {
	snap := readJSON[snapshotFile](t, "../../evals/public_candles.json")
	td := newTwelveData(t, snap)
	router := newRouter(t, td)
	dailyID := create(t, router, "alice", json.RawMessage(`{"name":"d","symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}}`))
	intraday := create(t, router, "alice", json.RawMessage(`{"name":"i","symbols":["EUR/USD"],"condition":{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}}}`))
	missing := create(t, router, "alice", json.RawMessage(`{"name":"m","symbols":["NOPE"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}`))

	cases := []struct {
		name, path string
		code       int
		prefix     string
	}{
		{"days zero", "/users/alice/rules/" + dailyID + "/backtest?days=0", http.StatusBadRequest, "days: "},
		{"days negative", "/users/alice/rules/" + dailyID + "/backtest?days=-5", http.StatusBadRequest, "days: "},
		{"days not a number", "/users/alice/rules/" + dailyID + "/backtest?days=month", http.StatusBadRequest, "days: "},
		{"days too many", fmt.Sprintf("/users/alice/rules/%s/backtest?days=%d", dailyID, daily.MaxDays+1), http.StatusBadRequest, "days: "},
		{"unknown rule", "/users/alice/rules/r_nope/backtest", http.StatusNotFound, "rule r_nope"},
		{"another user's rule", "/users/mallory/rules/" + dailyID + "/backtest", http.StatusNotFound, "rule " + dailyID},
		{"intraday rule", "/users/alice/rules/" + intraday + "/backtest", http.StatusBadRequest, "backtest replays daily candles"},
		{"no symbol loads", "/users/alice/rules/" + missing + "/backtest", http.StatusBadGateway, "no symbol could be loaded"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out := call(t, router, http.MethodGet, c.path, "")
			var msg string
			if code != c.code || len(out) != 1 || json.Unmarshal(out["error"], &msg) != nil || !strings.HasPrefix(msg, c.prefix) {
				t.Fatalf(`got %d %v, want %d {"error": "%s..."}`, code, out, c.code, c.prefix)
			}
		})
	}
	// A rejected request spends nothing; only the unloadable symbol was asked for.
	if n, ts := td.count("rsi", "earnings"), td.count("time_series"); n != 0 || ts != 1 {
		t.Fatalf("rejected requests spent %d indicator credits and %d time_series credits; want 0 and 1", n, ts)
	}

	// days at the maximum is accepted.
	if _, out := backtest(t, router, "alice", dailyID, fmt.Sprintf("?days=%d", daily.MaxDays)); string(out["days"]) != fmt.Sprint(daily.MaxDays) {
		t.Fatalf("days %s", out["days"])
	}
}

// A symbol that can't be loaded is reported next to the firings of the ones that can.
func TestBacktestReportsSymbolsItCouldNotLoad(t *testing.T) {
	snap := readJSON[snapshotFile](t, "../../evals/public_candles.json")
	router := newRouter(t, newTwelveData(t, snap))
	id := create(t, router, "u", json.RawMessage(`{"symbols":["AAPL","NOPE"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":355}}}`))
	got, out := backtest(t, router, "u", id, "?days=30")
	if len(got) != 3 || got[0].Symbol != "AAPL" || got[0].TriggeredAt != "2026-11-11" || got[0].Values["price"] == nil {
		t.Fatalf("alerts %+v", got)
	}
	var errs []string
	if json.Unmarshal(out["errors"], &errs) != nil || len(errs) != 1 || !strings.HasPrefix(errs[0], "NOPE") {
		t.Fatalf("errors %s, want one for NOPE", out["errors"])
	}
}

// A rule can be backtested before it is saved: POST /users/{user_id}/backtest takes the same
// body as creating a rule, answers like the saved rule's backtest, and saves nothing.
func TestBacktestBeforeSaving(t *testing.T) {
	snap := readJSON[snapshotFile](t, "../../evals/public_candles.json")
	cases := readJSON[struct {
		Daily []publicCase `json:"daily"`
	}](t, "../../evals/public_cases.json")
	td := newTwelveData(t, snap)
	router := newRouter(t, td)

	for _, c := range cases.Daily {
		t.Run(c.ID, func(t *testing.T) {
			code, out := call(t, router, http.MethodPost, fmt.Sprintf("/users/draft-user/backtest?days=%d", c.Days), string(c.Rule))
			if code != http.StatusOK {
				t.Fatalf("status %d (%s)", code, out["error"])
			}
			var got []backtested
			if err := json.Unmarshal(out["alerts"], &got); err != nil || got == nil {
				t.Fatalf(`"alerts" must be an array, got %s`, out["alerts"])
			}
			var have, want []string
			for _, a := range got {
				have = append(have, a.Symbol+" "+a.TriggeredAt)
			}
			for _, e := range c.Expected {
				want = append(want, e.Symbol+" "+e.Date)
			}
			sort.Strings(have)
			sort.Strings(want)
			if !reflect.DeepEqual(have, want) {
				t.Fatalf("got %v\nwant %v", have, want)
			}
		})
	}
	if code, out := call(t, router, http.MethodGet, "/users/draft-user/rules", ""); code != http.StatusOK || string(out["rules"]) != "[]" {
		t.Fatalf("backtesting saved something: %d %s", code, out["rules"])
	}

	for _, c := range []struct{ name, body, prefix string }{
		{"bad condition", `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":0}},"op":"lt","right":{"value":30}}}`, "condition.left.indicator.time_period: "},
		{"intraday", `{"symbols":["EUR/USD"],"condition":{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}}}`, ""},
		{"not JSON", `{"symbols":`, "body: "},
	} {
		code, out := call(t, router, http.MethodPost, "/users/draft-user/backtest", c.body)
		var msg string
		_ = json.Unmarshal(out["error"], &msg)
		if code != http.StatusBadRequest || !strings.HasPrefix(msg, c.prefix) {
			t.Errorf("%s: %d %q, want 400 starting %q", c.name, code, msg, c.prefix)
		}
	}
}
