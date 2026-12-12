package docs_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/alert"
	"tripwire/app/daily"
	"tripwire/app/docs"
	"tripwire/app/eval"
	"tripwire/app/inspect"
	"tripwire/app/market"
	"tripwire/app/news"
	"tripwire/app/rule"
	"tripwire/app/system"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
)

// newRouter registers every API controller the way cmd/serve.go does.
func newRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "docs.db"))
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
	newsRunner := news.NewRunner(log, news.PressReleases{Client: client}, data, news.NewRepository(database))
	rules := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{rule.ModeStream: engine, rule.ModeDaily: runner, rule.ModeNews: newsRunner})
	alertRepo := alert.NewRepository(database)

	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	rule.NewController(rules).Register(router)
	alert.NewController(alert.NewService(alertRepo)).Register(router)
	daily.NewController(daily.NewService(data), rules).Register(router)
	eval.NewController(engine, "").Register(router)
	inspect.NewController(rules, engine, runner).Register(router)
	docs.Controller{}.Register(router)
	system.NewController(system.Counters{Engine: engine, Stream: stream, Limiter: limiter, Daily: runner, News: newsRunner, Alerts: alertRepo, Started: time.Now()}).Register(router)
	return router
}

type doc = map[string]any

// fetch serves /openapi.json and decodes it as a client would.
func fetch(t *testing.T, router *gin.Engine) doc {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("GET /openapi.json: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	var d doc
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// at walks a decoded document by keys.
func at(t *testing.T, d any, path ...string) any {
	t.Helper()
	cur := d
	for i, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%s is not an object", strings.Join(path[:i], "."))
		}
		if cur, ok = m[k]; !ok {
			t.Fatalf("%s is missing", strings.Join(path[:i+1], "."))
		}
	}
	return cur
}

func strs(t *testing.T, v any) []string {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("want an array of strings, got %v", v)
	}
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, ok := x.(string)
		if !ok {
			t.Fatalf("want a string, got %v", x)
		}
		out = append(out, s)
	}
	return out
}

var param = regexp.MustCompile(`:([a-z_]+)`)

// Every route the server registers is described, so an agent can discover the whole API.
func TestEveryRouteIsDocumented(t *testing.T) {
	router := newRouter(t)
	d := fetch(t, router)
	if v := at(t, d, "openapi"); v != "3.1.0" {
		t.Fatalf("openapi %v", v)
	}
	paths := at(t, d, "paths").(map[string]any)
	for _, r := range router.Routes() {
		if r.Path == "/openapi.json" {
			continue // the document itself
		}
		p := param.ReplaceAllString(r.Path, "{$1}")
		ops, ok := paths[p].(map[string]any)
		if !ok {
			t.Errorf("%s %s is not in /openapi.json", r.Method, p)
			continue
		}
		op, ok := ops[strings.ToLower(r.Method)].(map[string]any)
		if !ok {
			t.Errorf("%s %s is not in /openapi.json", r.Method, p)
			continue
		}
		if id, _ := op["operationId"].(string); id == "" {
			t.Errorf("%s %s has no operationId", r.Method, p)
		}
		if _, ok := op["responses"].(map[string]any); !ok {
			t.Errorf("%s %s has no responses", r.Method, p)
		}
	}
}

// The rule schema is built from the same registries the parser uses, so it can't drift.
func TestRuleSchemaMatchesTheParser(t *testing.T) {
	d := fetch(t, newRouter(t))
	schemas := at(t, d, "components", "schemas")
	if got := strs(t, at(t, schemas, "Comparison", "properties", "op", "enum")); !reflect.DeepEqual(got, rule.OperatorNames()) {
		t.Fatalf("documented operators %v, parser %v", got, rule.OperatorNames())
	}
	var kinds []string
	for _, o := range at(t, schemas, "Operand", "oneOf").([]any) {
		kinds = append(kinds, strs(t, at(t, o, "required"))...)
	}
	sort.Strings(kinds)
	if !reflect.DeepEqual(kinds, rule.OperandKinds()) {
		t.Fatalf("documented operands %v, parser %v", kinds, rule.OperandKinds())
	}
	for _, o := range at(t, schemas, "Operand", "oneOf").([]any) {
		if strs(t, at(t, o, "required"))[0] != "indicator" {
			continue
		}
		if got := strs(t, at(t, o, "properties", "indicator", "properties", "interval", "enum")); !reflect.DeepEqual(got, rule.SupportedIntervals()) {
			t.Fatalf("documented intervals %v, parser %v", got, rule.SupportedIntervals())
		}
	}
	for _, name := range []string{"Error", "RuleSpec", "Rule", "Condition", "Comparison", "Operand", "Alert", "Backtest", "Ticks"} {
		at(t, schemas, name)
	}
}

// The documented request example is a rule the API accepts.
func TestDocumentedExampleIsAccepted(t *testing.T) {
	router := newRouter(t)
	d := fetch(t, router)
	example := at(t, d, "paths", "/users/{user_id}/rules", "post", "requestBody", "content", "application/json", "example")
	body, err := json.Marshal(example)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users/agent/rules", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("the documented example was refused: %d %s", rec.Code, rec.Body.String())
	}
}
