package alert_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/alert"
	"tripwire/platform/db"
	"tripwire/platform/httpx"
)

var t0 = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

// setup wires the alerts API on a fresh database, as cmd/serve.go does.
func setup(t *testing.T) (*gin.Engine, *sql.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	database, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	log := slog.New(slog.DiscardHandler)
	router := gin.New()
	router.Use(httpx.Recovery(log), httpx.RequestID(), httpx.Logger(log), httpx.CORS())
	alert.NewController(alert.NewService(alert.NewRepository(database))).Register(router)
	return router, database
}

func insert(t *testing.T, ex alert.Execer, alerts ...alert.Alert) {
	t.Helper()
	if err := alert.Insert(context.Background(), ex, alerts); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, router *gin.Engine, path string) (int, map[string]json.RawMessage) {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("GET %s: Content-Type %q", path, ct)
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET %s: not a JSON object: %q", path, rec.Body.String())
	}
	return rec.Code, out
}

// listed is one alert exactly as the API writes it.
type listed struct {
	AlertID     string         `json:"alert_id"`
	RuleID      string         `json:"rule_id"`
	Symbol      string         `json:"symbol"`
	TriggeredAt string         `json:"triggered_at"`
	DetectedAt  string         `json:"detected_at"`
	Values      map[string]any `json:"values"`
}

// list calls GET /users/{user}/alerts and checks the response shape the organiser parses.
func list(t *testing.T, router *gin.Engine, user string, query url.Values) []listed {
	t.Helper()
	path := "/users/" + user + "/alerts"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	code, out := get(t, router, path)
	if code != http.StatusOK {
		t.Fatalf("GET %s: status %d (%s)", path, code, out["error"])
	}
	if len(out) != 1 || out["alerts"] == nil {
		t.Fatalf(`GET %s: want exactly {"alerts": [...]}, got keys %v`, path, keysOf(out))
	}
	var objs []map[string]json.RawMessage
	if err := json.Unmarshal(out["alerts"], &objs); err != nil || objs == nil {
		t.Fatalf(`GET %s: "alerts" must be an array, got %s`, path, out["alerts"])
	}
	res := make([]listed, 0, len(objs))
	for _, o := range objs {
		want := []string{"alert_id", "detected_at", "rule_id", "symbol", "triggered_at", "values"}
		if got := keysOf(o); !reflect.DeepEqual(got, want) {
			t.Fatalf("alert keys %v, want %v", got, want)
		}
		b, _ := json.Marshal(o)
		var a listed
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatalf("alert %s: %v", b, err)
		}
		for _, ts := range []string{a.TriggeredAt, a.DetectedAt} {
			if _, err := time.Parse(time.RFC3339Nano, ts); err != nil || !strings.HasSuffix(ts, "Z") {
				t.Fatalf("time %q is not RFC 3339 in UTC", ts)
			}
		}
		res = append(res, a)
	}
	return res
}

func keysOf(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func alertIDs(as []listed) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.AlertID)
	}
	return out
}

func TestAlertsShapeOrderAndIsolation(t *testing.T) {
	router, database := setup(t)
	// Stored out of order on purpose: the API returns them oldest detection first.
	insert(t, database,
		alert.Alert{ID: "a3", UserID: "u1", RuleID: "r1", Symbol: "EVAL:A", Seq: 3, TriggeredAt: t0.Add(1900 * time.Millisecond), DetectedAt: t0.Add(2 * time.Second), Values: map[string]any{"price": 1.09}},
		alert.Alert{ID: "a1", UserID: "u1", RuleID: "r1", Symbol: "EVAL:A", Seq: 1, TriggeredAt: t0.Add(480 * time.Millisecond), DetectedAt: t0.Add(4*time.Minute + 10*time.Second + 12*time.Millisecond), Values: map[string]any{"price": 1.0852}},
		alert.Alert{ID: "a0", UserID: "u1", RuleID: "r2", Symbol: "AAPL", Seq: 1, TriggeredAt: time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC), DetectedAt: t0, DateOnly: true},
		alert.Alert{ID: "b1", UserID: "u2", RuleID: "r9", Symbol: "BTC/USD", Seq: 1, TriggeredAt: t0, DetectedAt: t0.Add(time.Second), Values: map[string]any{"price": 90000.5}},
	)

	got := list(t, router, "u1", nil)
	if ids := alertIDs(got); !reflect.DeepEqual(ids, []string{"a0", "a3", "a1"}) {
		t.Fatalf("u1 alerts %v, want [a0 a3 a1] (oldest detected first)", ids)
	}
	// The spec's example alert, field for field.
	want := listed{AlertID: "a1", RuleID: "r1", Symbol: "EVAL:A", TriggeredAt: "2026-12-12T15:00:00.480Z", DetectedAt: "2026-12-12T15:04:10.012Z", Values: map[string]any{"price": 1.0852}}
	if !reflect.DeepEqual(got[2], want) {
		t.Fatalf("got %+v\nwant %+v", got[2], want)
	}
	// A daily alert carries its candle's date; an alert without values has an empty object, not null.
	if got[0].TriggeredAt != "2026-11-11T00:00:00.000Z" || got[0].Values == nil || len(got[0].Values) != 0 {
		t.Fatalf("daily alert %+v", got[0])
	}

	if ids := alertIDs(list(t, router, "u2", nil)); !reflect.DeepEqual(ids, []string{"b1"}) {
		t.Fatalf("u2 alerts %v, want [b1]", ids)
	}
	if n := len(list(t, router, "nobody", nil)); n != 0 {
		t.Fatalf("an unknown user has %d alerts", n)
	}
}

func TestAlertsSince(t *testing.T) {
	router, database := setup(t)
	for i := range 5 {
		at := t0.Add(time.Duration(i) * time.Second)
		insert(t, database, alert.Alert{ID: "a" + strconv.Itoa(i), UserID: "u", RuleID: "r", Symbol: "EVAL:A", Seq: int64(i + 1), TriggeredAt: at, DetectedAt: at})
	}
	cases := []struct {
		since string
		want  []string
	}{
		{"", []string{"a0", "a1", "a2", "a3", "a4"}},
		{"2026-12-12T15:00:02Z", []string{"a2", "a3", "a4"}}, // at or after: inclusive
		{"2026-12-12T15:00:02.001Z", []string{"a3", "a4"}},
		{"2026-12-12T19:00:03+04:00", []string{"a3", "a4"}}, // any offset, compared in UTC
		{strconv.FormatInt(t0.Add(4*time.Second).Unix(), 10), []string{"a4"}},
		{strconv.FormatInt(t0.Add(1*time.Second).UnixMilli(), 10), []string{"a1", "a2", "a3", "a4"}},
		{"2026-12-13T00:00:00Z", []string{}},
	}
	for _, c := range cases {
		t.Run(c.since, func(t *testing.T) {
			q := url.Values{}
			if c.since != "" {
				q.Set("since", c.since)
			}
			if got := alertIDs(list(t, router, "u", q)); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("since %q: %v, want %v", c.since, got, c.want)
			}
		})
	}

	if got := alertIDs(list(t, router, "u", url.Values{"since": {"2026-12-12T15:00:01Z"}, "limit": {"2"}})); !reflect.DeepEqual(got, []string{"a1", "a2"}) {
		t.Fatalf("limit 2: %v", got)
	}

	for _, bad := range []url.Values{
		{"since": {"yesterday"}},
		{"since": {"2026-13-40"}},
		{"limit": {"0"}},
		{"limit": {"-3"}},
		{"limit": {"ten"}},
	} {
		code, out := get(t, router, "/users/u/alerts?"+bad.Encode())
		if code != http.StatusBadRequest || len(out) != 1 {
			t.Fatalf("%s: status %d, body keys %v; want 400 {\"error\"}", bad.Encode(), code, keysOf(out))
		}
		var msg string
		_ = json.Unmarshal(out["error"], &msg)
		for k := range bad {
			if !strings.HasPrefix(msg, k+": ") {
				t.Fatalf("%s: error %q should start with %q", bad.Encode(), msg, k+": ")
			}
		}
	}
}

// A firing is stored once, however many times it is written: same rule, symbol and sequence.
func TestAFiringIsStoredOnce(t *testing.T) {
	router, database := setup(t)
	first := alert.Alert{ID: "a1", UserID: "u", RuleID: "r", Symbol: "EVAL:A", Seq: 1, TriggeredAt: t0, DetectedAt: t0}
	again := first
	again.ID, again.DetectedAt = "a1-retry", t0.Add(time.Second)
	insert(t, database, first)
	insert(t, database, again)
	// The same sequence number on a daily candle is a different event from a stream firing.
	daily := first
	daily.ID, daily.DateOnly = "a1-daily", true
	insert(t, database, daily)
	// Another symbol of the same rule fires on its own.
	other := first
	other.ID, other.Symbol = "a2", "EVAL:B"
	insert(t, database, other)

	if got := alertIDs(list(t, router, "u", nil)); !reflect.DeepEqual(got, []string{"a1", "a1-daily", "a2"}) {
		t.Fatalf("stored %v, want [a1 a1-daily a2]", got)
	}
}
