package rule_test

import (
	"bytes"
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

	"tripwire/app/daily"
	"tripwire/app/market"
	"tripwire/app/news"
	"tripwire/app/rule"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
	"tripwire/platform/twelvedata"
)

// api is the rules API wired as cmd/serve.go wires it: a real SQLite database, the stream engine
// running, and the daily and news runners registered but not started, so no data is fetched.
type api struct {
	t      *testing.T
	router *gin.Engine
}

func newAPI(t *testing.T) *api {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	// Nothing here should reach Twelve Data; a fake answers with an error if anything tries.
	td := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	client := twelvedata.NewClient(td.URL, "test", twelvedata.NewLimiter(610), log)
	engine := market.NewService(log, market.NewRepository(database), nil, nil)
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, nil) }()
	data := daily.NewData(client)
	svc := rule.NewService(rule.NewRepository(database), map[rule.Mode]rule.Runner{
		rule.ModeStream: engine,
		rule.ModeDaily:  daily.NewRunner(log, data, daily.NewRepository(database)),
		rule.ModeNews:   news.NewRunner(log, news.PressReleases{Client: client}, data, news.NewRepository(database)),
	})
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	rule.NewController(svc).Register(router)
	t.Cleanup(func() {
		cancel()
		// Cancelled while restoring is a clean stop too.
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("engine: %v", err)
		}
		td.Close()
		_ = database.Close()
	})
	return &api{t: t, router: router}
}

// call sends one request and returns the status and the decoded JSON object.
func (a *api) call(method, path, body string) (int, map[string]json.RawMessage) {
	a.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	a.router.ServeHTTP(rec, req)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		a.t.Fatalf("%s %s: Content-Type %q, want application/json", method, path, ct)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		a.t.Fatalf("%s %s: body is not a JSON object: %q", method, path, rec.Body.String())
	}
	return rec.Code, out
}

func (a *api) create(user, body string) string {
	a.t.Helper()
	code, out := a.call(http.MethodPost, "/users/"+user+"/rules", body)
	if code != http.StatusCreated {
		a.t.Fatalf("create: status %d, body %s", code, raw(out))
	}
	return str(a.t, out["rule_id"])
}

func (a *api) list(user string) []map[string]json.RawMessage {
	a.t.Helper()
	code, out := a.call(http.MethodGet, "/users/"+user+"/rules", "")
	if code != http.StatusOK {
		a.t.Fatalf("list: status %d", code)
	}
	assertKeys(a.t, out, "rules")
	var rules []map[string]json.RawMessage
	if err := json.Unmarshal(out["rules"], &rules); err != nil || rules == nil {
		a.t.Fatalf(`"rules" must be an array, got %s`, out["rules"])
	}
	return rules
}

func ids(t *testing.T, rules []map[string]json.RawMessage) []string {
	t.Helper()
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, str(t, r["rule_id"]))
	}
	return out
}

func str(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("want a JSON string, got %s", raw)
	}
	return s
}

func raw(m map[string]json.RawMessage) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func assertKeys(t *testing.T, m map[string]json.RawMessage, want ...string) {
	t.Helper()
	got := make([]string, 0, len(m))
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v, want %v (body %s)", got, want, raw(m))
	}
}

// assertError checks the spec's 400 shape: {"error": "<json path>: <what to fix>"}.
func assertError(t *testing.T, code int, out map[string]json.RawMessage, wantCode int, wantPrefix string) {
	t.Helper()
	if code != wantCode {
		t.Fatalf("status %d, want %d (body %s)", code, wantCode, raw(out))
	}
	assertKeys(t, out, "error")
	if msg := str(t, out["error"]); !strings.HasPrefix(msg, wantPrefix) {
		t.Fatalf("error %q, want it to start with %q", msg, wantPrefix)
	}
}

func jsonEqual(t *testing.T, a, b json.RawMessage) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatalf("%s: %v", a, err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return reflect.DeepEqual(x, y)
}

func nested(depth int) string {
	return strings.Repeat(`{"all":[`, depth) + `{"left":{"price":{}},"op":"gt","right":{"value":1}}` + strings.Repeat(`]}`, depth)
}

func comparisons(n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"left":{"price":{}},"op":"gt","right":{"value":%d}}`, i)
	}
	return `{"all":[` + strings.Join(parts, ",") + `]}`
}

func spec(cond string) string {
	return `{"name":"t","symbols":["EUR/USD"],"condition":` + cond + `}`
}

func TestCreateRejectsInvalidRulesWithAPath(t *testing.T) {
	a := newAPI(t)
	cases := []struct {
		name, body, prefix string
	}{
		// The organiser's public validation cases V01..V06, verbatim.
		{"V01 unsupported interval", `{"name":"bad interval","symbols":["EUR/USD"],"condition":{"left":{"indicator":{"name":"rsi","interval":"13min","time_period":14}},"op":"lt","right":{"value":30}}}`, "condition.left.indicator.interval: "},
		{"V02 unknown operator", `{"name":"bad op","symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"between","right":{"value":1}}}`, "condition.op: "},
		{"V03 unknown operand", `{"name":"bad operand","symbols":["EUR/USD"],"condition":{"left":{"vibes":{}},"op":"gt","right":{"value":1}}}`, "condition.left: "},
		{"V04 missing right", `{"name":"no right","symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"gt"}}`, "condition: "},
		{"V05 empty symbols", `{"name":"no symbols","symbols":[],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "symbols: "},
		{"V06 malformed JSON", `{"name": `, "body: "},

		// Body problems.
		{"empty body", ``, "body: "},
		{"two objects", spec(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`) + `{}`, "body: one JSON object expected"},
		{"symbols is a string", `{"symbols":"EUR/USD","condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "body: "},

		// Rule-level fields.
		{"symbols missing", `{"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "symbols: "},
		{"symbol with a space", `{"symbols":["EUR/USD","EUR USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "symbols[1]: "},
		{"blank symbol", `{"symbols":["  "],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, "symbols[0]: "},
		{"too many symbols", fmt.Sprintf(`{"symbols":[%s"X"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, strings.Repeat(`"X",`, rule.MaxSymbols)), "symbols: "},
		{"name too long", fmt.Sprintf(`{"name":%q,"symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`, strings.Repeat("n", rule.MaxNameLen+1)), "name: "},
		{"condition missing", `{"symbols":["EUR/USD"]}`, "condition: "},
		{"condition null", spec(`null`), "condition: "},
		{"condition is an array", spec(`[{"left":{"price":{}},"op":"gt","right":{"value":1}}]`), "condition: "},

		// Condition structure, with the path down to the offending node.
		{"mixed node", spec(`{"all":[{"left":{"price":{}},"op":"gt","right":{"value":1}}],"left":{"price":{}}}`), "condition: "},
		{"all and any", spec(`{"all":[],"any":[]}`), "condition: "},
		{"empty any", spec(`{"any":[]}`), "condition.any: "},
		{"all is not an array", spec(`{"all":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`), "condition.all: "},
		{"unknown key next to all", spec(`{"all":[{"left":{"price":{}},"op":"gt","right":{"value":1}}],"note":"x"}`), "condition: "},
		{"unknown key in comparison", spec(`{"left":{"price":{}},"op":"gt","right":{"value":1},"window":3}`), "condition: "},
		{"deep bad value", spec(`{"all":[{"any":[{"all":[{"left":{"price":{}},"op":"gt","right":{"value":"x"}}]}]}]}`), "condition.all[0].any[0].all[0].right.value: "},
		{"deep unknown operator", spec(`{"any":[{"left":{"price":{}},"op":"gt","right":{"value":1}},{"left":{"price":{}},"op":"above","right":{"value":1}}]}`), "condition.any[1].op: "},
		{"op not a string", spec(`{"left":{"price":{}},"op":1,"right":{"value":1}}`), "condition.op: "},
		{"too deep", spec(nested(rule.MaxDepth + 5)), "condition" + strings.Repeat(".all[0]", rule.MaxDepth+1) + ": "},
		{"too many comparisons", spec(comparisons(rule.MaxComparisons + 1)), "condition: "},

		// Operands.
		{"operand with two keys", spec(`{"left":{"price":{}},"op":"gt","right":{"value":1,"price":{}}}`), "condition.right: "},
		{"operand not an object", spec(`{"left":"price","op":"gt","right":{"value":1}}`), "condition.left: "},
		{"price with parameters", spec(`{"left":{"price":{"symbol":"AAPL"}},"op":"gt","right":{"value":1}}`), "condition.left.price: "},
		{"value not finite", spec(`{"left":{"price":{}},"op":"gt","right":{"value":1e999}}`), "condition.right.value: "},
		{"indicator without name", spec(`{"left":{"indicator":{"interval":"5min"}},"op":"gt","right":{"value":1}}`), "condition.left.indicator: "},
		{"indicator without interval", spec(`{"left":{"indicator":{"name":"rsi"}},"op":"gt","right":{"value":1}}`), "condition.left.indicator: "},
		{"stream indicator the engine can't compute", spec(`{"left":{"indicator":{"name":"obv","interval":"5min"}},"op":"gt","right":{"value":1}}`), "condition.left.indicator.name: "},
		{"stream indicator unknown output", spec(`{"left":{"indicator":{"name":"macd","interval":"1h","output":"macd_line"}},"op":"gt","right":{"value":0}}`), "condition.left.indicator.output: "},
		{"stream indicator unknown parameter", spec(`{"left":{"indicator":{"name":"rsi","interval":"1min","time_period":14,"window":3}},"op":"gt","right":{"value":0}}`), "condition.left.indicator.window: "},
		{"stream indicator string parameter", spec(`{"left":{"indicator":{"name":"sma","interval":"1min","time_period":3,"series_type":"open"}},"op":"gt","right":{"value":0}}`), "condition.left.indicator.series_type: "},
		{"fractional time_period", spec(`{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14.5}},"op":"lt","right":{"value":30}}`), "condition.left.indicator.time_period: "},
		{"field without a path", spec(`{"left":{"field":"earnings"},"op":"gt","right":{"value":0}}`), "condition.left.field: "},
		{"field not a string", spec(`{"left":{"field":{"endpoint":"earnings"}},"op":"gt","right":{"value":0}}`), "condition.left.field: "},
		{"news with unknown key", spec(`{"left":{"news":{"title":"x"}},"op":"gt","right":{"value":0}}`), "condition.left.news: "},
		{"news empty filter", spec(`{"left":{"news":{"contains":" "}},"op":"gt","right":{"value":0}}`), "condition.left.news.contains: "},

		// Modes that can't be combined in one rule.
		{"daily mixed with intraday", spec(`{"all":[{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}},{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":30}}]}`), "condition: "},
		{"news mixed with intraday", spec(`{"all":[{"left":{"news":{}},"op":"gt","right":{"value":0}},{"left":{"indicator":{"name":"ema","interval":"1min","time_period":9}},"op":"gt","right":{"value":0}}]}`), "condition: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out := a.call(http.MethodPost, "/users/alice/rules", c.body)
			assertError(t, code, out, http.StatusBadRequest, c.prefix)
		})
	}
	// None of the rejected rules was stored.
	if n := len(a.list("alice")); n != 0 {
		t.Fatalf("%d rejected rules were stored", n)
	}
}

func TestCreateRejectsBodiesOverOneMegabyte(t *testing.T) {
	a := newAPI(t)
	body := `{"name":"` + strings.Repeat("x", 1<<20) + `","symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`
	code, out := a.call(http.MethodPost, "/users/alice/rules", body)
	assertError(t, code, out, http.StatusBadRequest, "body: ")
}

func TestCreateAcceptsValidRules(t *testing.T) {
	a := newAPI(t)
	cases := []struct {
		name, symbols, cond string
		mode                rule.Mode
	}{
		{"V07 daily rule", `["AAPL"]`, `{"left":{"indicator":{"name":"rsi","interval":"1day","time_period":14}},"op":"lt","right":{"value":30}}`, rule.ModeDaily},
		{"V08 stream rule", `["EUR/USD"]`, `{"left":{"price":{}},"op":"crosses_above","right":{"value":1.085}}`, rule.ModeStream},
		{"spec example", `["EUR/USD"]`, `{"all":[{"left":{"price":{}},"op":"crosses_above","right":{"value":1.085}},{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"lt","right":{"value":40}}]}`, rule.ModeStream},
		{"every stream indicator", `["BTC/USD","ETH/USD"]`, `{"any":[
			{"left":{"indicator":{"name":"sma","interval":"1min","time_period":20}},"op":"gt","right":{"indicator":{"name":"ema","interval":"1min","time_period":9}}},
			{"left":{"indicator":{"name":"rsi","interval":"5min","time_period":14}},"op":"crosses_below","right":{"value":30}},
			{"left":{"indicator":{"name":"macd","interval":"1h","output":"macd_signal"}},"op":"lte","right":{"indicator":{"name":"macd","interval":"1h"}}},
			{"left":{"price":{}},"op":"gte","right":{"indicator":{"name":"bbands","interval":"15min","time_period":20,"sd":2,"output":"upper_band"}}},
			{"left":{"indicator":{"name":"roc","interval":"4h","time_period":10,"series_type":"close"}},"op":"gt","right":{"value":2.5}}]}`, rule.ModeStream},
		{"deep nesting", `["EVAL:A"]`, nested(rule.MaxDepth), rule.ModeStream},
		{"most comparisons", `["EVAL:A"]`, comparisons(rule.MaxComparisons), rule.ModeStream},
		{"fundamentals", `["AAPL","MSFT"]`, `{"all":[{"left":{"field":"earnings.earnings.0.surprise_prc"},"op":"lt","right":{"value":5}},{"left":{"price":{}},"op":"crosses_below","right":{"indicator":{"name":"sma","interval":"1day","time_period":20}}}]}`, rule.ModeDaily},
		{"any API indicator on 1day", `["SPY"]`, `{"left":{"indicator":{"name":"adx","interval":"1day","time_period":14}},"op":"gt","right":{"value":25}}`, rule.ModeDaily},
		{"news", `["AAPL"]`, `{"left":{"news":{"contains":"dividend"}},"op":"gt","right":{"value":0}}`, rule.ModeNews},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := `{"name":"` + c.name + `","symbols":` + c.symbols + `,"condition":` + c.cond + `}`
			code, out := a.call(http.MethodPost, "/users/bob/rules", body)
			if code != http.StatusCreated {
				t.Fatalf("status %d, want 201 (body %s)", code, raw(out))
			}
			assertKeys(t, out, "rule_id", "rule")
			id := str(t, out["rule_id"])
			if id == "" {
				t.Fatal("empty rule_id")
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(out["rule"], &got); err != nil {
				t.Fatal(err)
			}
			assertKeys(t, got, "rule_id", "name", "symbols", "condition", "mode", "created_at")
			if str(t, got["rule_id"]) != id || str(t, got["name"]) != c.name || rule.Mode(str(t, got["mode"])) != c.mode {
				t.Fatalf("rule %s", raw(got))
			}
			if !jsonEqual(t, got["symbols"], json.RawMessage(c.symbols)) || !jsonEqual(t, got["condition"], json.RawMessage(c.cond)) {
				t.Fatalf("rule echoes symbols %s and condition %s, want %s and %s", got["symbols"], got["condition"], c.symbols, c.cond)
			}
			created := str(t, got["created_at"])
			if ts, err := time.Parse(time.RFC3339Nano, created); err != nil || !strings.HasSuffix(created, "Z") || time.Since(ts) > time.Minute {
				t.Fatalf("created_at %q is not a recent RFC 3339 UTC time", created)
			}
		})
	}
	if n := len(a.list("bob")); n != len(cases) {
		t.Fatalf("listed %d rules, want %d", n, len(cases))
	}
}

func TestRuleCRUDAndUserIsolation(t *testing.T) {
	a := newAPI(t)
	first := a.create("alice", `{"name":"crud","symbols":["EUR/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1e9}}}`)
	second := a.create("alice", `{"name":"second","symbols":["AAPL"],"condition":{"left":{"indicator":{"name":"sma","interval":"1day","time_period":20}},"op":"lt","right":{"price":{}}}}`)

	// C02: the new rules are listed, oldest first, with the documented fields.
	rules := a.list("alice")
	if got := ids(t, rules); !reflect.DeepEqual(got, []string{first, second}) {
		t.Fatalf("listed %v, want [%s %s]", got, first, second)
	}
	for _, r := range rules {
		assertKeys(t, r, "rule_id", "name", "symbols", "condition", "mode", "created_at")
	}

	// GET one rule returns the same view.
	code, one := a.call(http.MethodGet, "/users/alice/rules/"+second, "")
	if code != http.StatusOK || str(t, one["rule_id"]) != second || str(t, one["mode"]) != string(rule.ModeDaily) {
		t.Fatalf("get: %d %s", code, raw(one))
	}

	// C05: another user sees none of them and can neither read nor delete them.
	if got := a.list("mallory"); len(got) != 0 {
		t.Fatalf("another user sees %d rules", len(got))
	}
	code, out := a.call(http.MethodGet, "/users/mallory/rules/"+first, "")
	assertError(t, code, out, http.StatusNotFound, "rule "+first)
	code, out = a.call(http.MethodDelete, "/users/mallory/rules/"+first, "")
	assertError(t, code, out, http.StatusNotFound, "rule "+first)

	// C03: delete returns 200 and names the deleted rule.
	code, out = a.call(http.MethodDelete, "/users/alice/rules/"+first, "")
	if code != http.StatusOK {
		t.Fatalf("delete: status %d (%s)", code, raw(out))
	}
	assertKeys(t, out, "deleted")
	if str(t, out["deleted"]) != first {
		t.Fatalf("deleted %s, want %s", out["deleted"], first)
	}

	// C04: the deleted rule is gone; the other one stays.
	if got := ids(t, a.list("alice")); !reflect.DeepEqual(got, []string{second}) {
		t.Fatalf("after delete: %v, want [%s]", got, second)
	}
	code, out = a.call(http.MethodGet, "/users/alice/rules/"+first, "")
	assertError(t, code, out, http.StatusNotFound, "rule "+first)
	code, out = a.call(http.MethodDelete, "/users/alice/rules/"+first, "")
	assertError(t, code, out, http.StatusNotFound, "rule "+first)
	code, out = a.call(http.MethodDelete, "/users/alice/rules/r_does_not_exist", "")
	assertError(t, code, out, http.StatusNotFound, "rule r_does_not_exist")
}

func TestUserIDsAreOpaqueStrings(t *testing.T) {
	a := newAPI(t)
	// Agents pick their own ids; an escaped space or unicode is just part of the id.
	for _, user := range []string{"eval-1a2b", "trader%20one", "%C3%A9lodie", "u.42_x"} {
		id := a.create(user, `{"symbols":["BTC/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":0}}}`)
		if got := ids(t, a.list(user)); !reflect.DeepEqual(got, []string{id}) {
			t.Fatalf("user %s lists %v, want [%s]", user, got, id)
		}
	}
}

// Many users creating rules at once each get back exactly their own rules (run with -race).
func TestConcurrentCreatesStayPerUser(t *testing.T) {
	a := newAPI(t)
	const users, perUser = 8, 25
	var mu sync.Mutex
	created := map[string][]string{}
	var wg sync.WaitGroup
	for u := range users {
		for i := range perUser {
			wg.Add(1)
			go func() {
				defer wg.Done()
				user := fmt.Sprintf("user-%d", u)
				body := fmt.Sprintf(`{"name":"r%d","symbols":["EVAL:S%d","BTC/USD"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":%d}}}`, i, i%5, i)
				req := httptest.NewRequest(http.MethodPost, "/users/"+user+"/rules", bytes.NewBufferString(body))
				rec := httptest.NewRecorder()
				a.router.ServeHTTP(rec, req)
				var out struct {
					RuleID string `json:"rule_id"`
				}
				if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.RuleID == "" {
					t.Errorf("create: %d %s", rec.Code, rec.Body.String())
					return
				}
				mu.Lock()
				created[user] = append(created[user], out.RuleID)
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	seen := map[string]bool{}
	for u := range users {
		user := fmt.Sprintf("user-%d", u)
		got := ids(t, a.list(user))
		want := created[user]
		sort.Strings(got)
		sort.Strings(want)
		if len(got) != perUser || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s lists %d rules %v, created %v", user, len(got), got, want)
		}
		for _, id := range got {
			if seen[id] {
				t.Fatalf("rule id %s issued twice", id)
			}
			seen[id] = true
		}
	}
}
