package twelvedata

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A fake Twelve Data WebSocket: records subscribe messages, sends one price per subscription, and
// drops the first connection to prove the stream reconnects and resubscribes.
func TestStreamSubscribesParsesAndReconnects(t *testing.T) {
	var mu sync.Mutex
	var subs []string
	var keys []string
	conns := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		mu.Lock()
		conns++
		n := conns
		keys = append(keys, r.Header.Get("X-TD-APIKEY"))
		mu.Unlock()
		ctx := r.Context()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg struct {
				Action string `json:"action"`
				Params struct {
					Symbols string `json:"symbols"`
				} `json:"params"`
			}
			_ = json.Unmarshal(data, &msg)
			if msg.Action != "subscribe" {
				continue
			}
			mu.Lock()
			subs = append(subs, msg.Params.Symbols)
			mu.Unlock()
			if n == 1 {
				return // drop the first connection right after subscribing
			}
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"event":"subscribe-status","status":"ok","success":[{"symbol":"EUR/USD"}],"fails":[{"symbol":"NOPE"}]}`))
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"event":"price","symbol":"EUR/USD","currency_base":"Euro","exchange":"PHYSICAL CURRENCY","type":"Physical Currency","timestamp":1765551600,"price":1.0852}`))
		}
	}))
	defer srv.Close()

	got := make(chan Tick, 4)
	s := NewStream("ws"+strings.TrimPrefix(srv.URL, "http"), "secret", slog.New(slog.NewTextHandler(io.Discard, nil)), func(t Tick) { got <- t })
	s.SetSymbols([]string{"EUR/USD", "NOPE"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go s.Run(ctx)

	select {
	case tk := <-got:
		if tk.Symbol != "EUR/USD" || tk.Price != 1.0852 || !tk.Time.Equal(time.Unix(1765551600, 0)) ||
			tk.Arrived.IsZero() || time.Since(tk.Arrived) > 10*time.Second {
			t.Fatalf("tick %+v", tk)
		}
	case <-ctx.Done():
		t.Fatal("no tick after reconnect")
	}
	mu.Lock()
	defer mu.Unlock()
	if conns < 2 || len(subs) < 2 || subs[1] != "EUR/USD,NOPE" {
		t.Fatalf("conns %d, subscriptions %v", conns, subs)
	}
	if keys[0] != "secret" {
		t.Fatalf("api key header %q", keys[0])
	}
	time.Sleep(50 * time.Millisecond)
	if st := s.Status(); st.Failed["NOPE"] == "" || st.Reconnects < 1 {
		t.Fatalf("status %+v", st)
	}
}

func TestLimiterWaitsForTheNextMinute(t *testing.T) {
	l := NewLimiter(3)
	now := time.Date(2026, 12, 12, 10, 0, 59, 900_000_000, time.UTC)
	l.now = func() time.Time { return now }
	ctx := WithPriority(context.Background())
	for range 3 {
		if err := l.Take(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	done := make(chan struct{})
	go func() {
		_ = l.Take(ctx, 1)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("a fourth credit was granted inside the same minute")
	default:
	}
	l.mu.Lock()
	now = now.Add(200 * time.Millisecond) // the next minute
	l.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("still waiting after the minute turned (%s)", time.Since(start))
	}
}
