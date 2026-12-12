package inspect_test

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
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"tripwire/app/daily"
	"tripwire/app/eval"
	"tripwire/app/inspect"
	"tripwire/app/market"
	"tripwire/app/news"
	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
)

// newRouter wires rules, /eval/ticks and the status endpoint as cmd/serve.go does. The fake
// Twelve Data knows no symbol, so a daily rule's status reports why it has no values.
func newRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "inspect.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	td := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":400,"message":"symbol not found","status":"error"}`))
	}))
	client := twelvedata.NewClient(td.URL, "test", twelvedata.NewLimiter(610), log)
	engine := market.NewService(log, market.NewRepository(database), nil, nil)
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, nil) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("engine: %v", err)
		}
		td.Close()
		_ = database.Close()
	})
	data := daily.NewData(client)
	runner := daily.NewRunner(log, data, daily.NewRepository(database))
	rules := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{
		rule.ModeStream: engine,
		rule.ModeDaily:  runner,
		rule.ModeNews:   news.NewRunner(log, news.PressReleases{Client: client}, data, news.NewRepository(database)),
	})
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	rule.NewController(rules).Register(router)
	eval.NewController(engine, "").Register(router)
	inspect.NewController(rules, engine, runner).Register(router)
	return router
}

func send(t *testing.T, router *gin.Engine, method, path, body string) (int, map[string]json.RawMessage) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: not a JSON object: %q", method, path, rec.Body.String())
	}
	return rec.Code, out
}

func create(t *testing.T, router *gin.Engine, user, body string) string {
	t.Helper()
	code, out := send(t, router, http.MethodPost, "/users/"+user+"/rules", body)
	var id string
	if code != http.StatusCreated || json.Unmarshal(out["rule_id"], &id) != nil {
		t.Fatalf("create: %d %v", code, out)
	}
	return id
}

type check struct {
	Left  string   `json:"left"`
	Op    string   `json:"op"`
	Right string   `json:"right"`
	L     *float64 `json:"left_value"`
	R     *float64 `json:"right_value"`
	Holds bool     `json:"holds"`
}

type symbolStatus struct {
	Symbol string   `json:"symbol"`
	Price  *float64 `json:"price"`
	Active bool     `json:"active"`
	Fires  int64    `json:"fires"`
	Checks []check  `json:"checks"`
	Error  string   `json:"error"`
}

func status(t *testing.T, router *gin.Engine, user, id string) (string, []symbolStatus) {
	t.Helper()
	code, out := send(t, router, http.MethodGet, "/users/"+user+"/rules/"+id+"/status", "")
	if code != http.StatusOK {
		t.Fatalf("status: %d %v", code, out)
	}
	keys := make([]string, 0, len(out))
	for k := range out {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"mode", "rule_id", "symbols"}) {
		t.Fatalf("keys %v", keys)
	}
	var mode string
	var syms []symbolStatus
	if json.Unmarshal(out["mode"], &mode) != nil || json.Unmarshal(out["symbols"], &syms) != nil || syms == nil {
		t.Fatalf("status body %v", out)
	}
	return mode, syms
}

func TestStreamRuleStatusShowsWhatEachComparisonSees(t *testing.T) {
	router := newRouter(t)
	id := create(t, router, "u", `{"symbols":["EVAL:I"],"condition":{"all":[{"left":{"price":{}},"op":"crosses_above","right":{"value":10}},{"left":{"price":{}},"op":"lt","right":{"value":20}}]}}`)

	// Before any tick: no price, no values, nothing holds.
	mode, syms := status(t, router, "u", id)
	if mode != string(rule.ModeStream) || len(syms) != 1 || syms[0].Symbol != "EVAL:I" || syms[0].Price != nil || syms[0].Active || syms[0].Fires != 0 {
		t.Fatalf("before ticks: %s %+v", mode, syms)
	}

	code, out := send(t, router, http.MethodPost, "/eval/ticks", `{"ticks":[
		{"symbol":"EVAL:I","price":9,"timestamp":"2026-12-12T15:00:00Z"},
		{"symbol":"EVAL:I","price":11,"timestamp":"2026-12-12T15:00:01Z"}]}`)
	if code != http.StatusOK {
		t.Fatalf("ticks: %d %v", code, out)
	}
	_, syms = status(t, router, "u", id)
	s := syms[0]
	if s.Price == nil || *s.Price != 11 || !s.Active || s.Fires != 1 || len(s.Checks) != 2 {
		t.Fatalf("after the crossing: %+v", s)
	}
	cross, below := s.Checks[0], s.Checks[1]
	// The crossing happened on the last tick; read now, with no new tick, it would not cross again.
	if cross.Left != "price" || cross.Op != "crosses_above" || cross.L == nil || *cross.L != 11 || cross.R == nil || *cross.R != 10 || cross.Holds {
		t.Fatalf("crossing check %+v", cross)
	}
	if below.Op != "lt" || !below.Holds {
		t.Fatalf("lt check %+v", below)
	}
}

func TestStatusOfOtherModesAndUnknownRules(t *testing.T) {
	router := newRouter(t)
	dailyID := create(t, router, "u", `{"symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}}`)
	newsID := create(t, router, "u", `{"symbols":["AAPL"],"condition":{"left":{"news":{}},"op":"gt","right":{"value":0}}}`)

	mode, syms := status(t, router, "u", dailyID)
	if mode != string(rule.ModeDaily) || len(syms) != 1 || syms[0].Symbol != "AAPL" || syms[0].Error == "" {
		t.Fatalf("daily rule on a symbol the API doesn't know: %s %+v", mode, syms)
	}
	if mode, syms := status(t, router, "u", newsID); mode != string(rule.ModeNews) || len(syms) != 0 {
		t.Fatalf("news rule: %s %+v", mode, syms)
	}

	for _, path := range []string{"/users/other/rules/" + dailyID + "/status", "/users/u/rules/r_nope/status"} {
		code, out := send(t, router, http.MethodGet, path, "")
		var msg string
		if code != http.StatusNotFound || len(out) != 1 || json.Unmarshal(out["error"], &msg) != nil || !strings.HasPrefix(msg, "rule ") {
			t.Fatalf("%s: %d %v, want 404 {\"error\": \"rule ...\"}", path, code, out)
		}
	}
}
