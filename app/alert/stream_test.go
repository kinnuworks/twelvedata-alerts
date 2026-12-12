package alert_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tripwire/app/alert"
)

// event is one server-sent event from GET /users/{user_id}/alerts/stream.
type event struct {
	id, name string
	alert    listed
}

// readEvents sends each "alert" event read from body until it ends.
func readEvents(t *testing.T, body *bufio.Scanner, out chan<- event) {
	defer close(out)
	var e event
	for body.Scan() {
		line := body.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			e.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			e.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e.alert); err != nil {
				t.Errorf("data %q: %v", line, err)
			}
		case line == "":
			if e.name == "alert" {
				out <- e
			}
			e = event{}
		}
	}
}

func next(t *testing.T, events <-chan event) event {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatal("the stream ended")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no alert event within 5 s")
	}
	return event{}
}

// The stream sends stored alerts from since, then each new alert once, and only the user's own.
func TestAlertStreamSendsEachAlertOnce(t *testing.T) {
	router, database := setup(t)
	insert(t, database, alert.Alert{ID: "a1", UserID: "u", RuleID: "r", Symbol: "EVAL:A", Seq: 1, TriggeredAt: t0, DetectedAt: t0, Values: map[string]any{"price": 1.5}})
	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/users/u/alerts/stream?since="+t0.Format(time.RFC3339), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d, Content-Type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	events := make(chan event, 16)
	go readEvents(t, bufio.NewScanner(resp.Body), events)

	first := next(t, events)
	if first.alert.AlertID != "a1" || first.alert.TriggeredAt != "2026-12-12T15:00:00.000Z" || first.alert.Values["price"] != 1.5 || first.id != t0.Format(time.RFC3339Nano) {
		t.Fatalf("first event %+v", first)
	}

	insert(t, database,
		alert.Alert{ID: "b1", UserID: "someone-else", RuleID: "r9", Symbol: "EVAL:A", Seq: 1, TriggeredAt: t0, DetectedAt: t0.Add(time.Second)},
		alert.Alert{ID: "a2", UserID: "u", RuleID: "r", Symbol: "EVAL:A", Seq: 2, TriggeredAt: t0.Add(time.Second), DetectedAt: t0.Add(2 * time.Second)},
	)
	if second := next(t, events); second.alert.AlertID != "a2" {
		t.Fatalf("second event %+v, want a2", second)
	}
	// Several polls later nothing is sent again.
	select {
	case e := <-events:
		t.Fatalf("unexpected event %+v", e)
	case <-time.After(5 * alert.StreamEvery):
	}
}

func TestAlertStreamRejectsABadSince(t *testing.T) {
	router, _ := setup(t)
	code, out := get(t, router, "/users/u/alerts/stream?since=soon")
	var msg string
	if code != http.StatusBadRequest || json.Unmarshal(out["error"], &msg) != nil || !strings.HasPrefix(msg, "since: ") {
		t.Fatalf("got %d %v, want 400 {\"error\": \"since: ...\"}", code, out)
	}
}

// An alert stored after a later-stamped one (two writers, a moment apart) is still sent.
func TestAlertStreamSendsAnAlertStoredLate(t *testing.T) {
	router, database := setup(t)
	insert(t, database, alert.Alert{ID: "a1", UserID: "u", RuleID: "r", Symbol: "EVAL:A", Seq: 1, TriggeredAt: t0, DetectedAt: t0.Add(2 * time.Second)})
	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/users/u/alerts/stream?since="+t0.Format(time.RFC3339), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	events := make(chan event, 16)
	go readEvents(t, bufio.NewScanner(resp.Body), events)
	if e := next(t, events); e.alert.AlertID != "a1" {
		t.Fatalf("first %+v", e)
	}
	insert(t, database, alert.Alert{ID: "late", UserID: "u", RuleID: "r2", Symbol: "AAPL", Seq: 1, TriggeredAt: t0, DetectedAt: t0.Add(time.Second)})
	if e := next(t, events); e.alert.AlertID != "late" {
		t.Fatalf("second %+v, want late", e)
	}
}
