package twelvedata

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Tick is one price from the stream.
type Tick struct {
	Symbol string
	Price  float64
	Time   time.Time // the minute the price belongs to, as the feed stamps it
	// Arrived is when the event was read from the socket: the moment of the price, so alerts are
	// triggered at it and latency is measured from it, however long the engine's queue was.
	Arrived time.Time
}

// Stream keeps one WebSocket subscribed to the symbols the engine needs, reconnecting on failure.
type Stream struct {
	url    string
	key    string
	log    *slog.Logger
	onTick func(Tick)

	mu        sync.Mutex
	want      map[string]bool
	order     []string // want in priority order: subscribed first
	changed   chan struct{}
	connected bool
	subbed    map[string]bool
	failed    map[string]string
	lastTick  time.Time
	ticks     int64
	reconnect int
}

// NewStream returns a stream that calls onTick for every price event.
func NewStream(url, key string, log *slog.Logger, onTick func(Tick)) *Stream {
	return &Stream{url: url, key: key, log: log, onTick: onTick, want: map[string]bool{}, subbed: map[string]bool{},
		failed: map[string]string{}, changed: make(chan struct{}, 1)}
}

// SetSymbols replaces the set of symbols to subscribe to.
func (s *Stream) SetSymbols(symbols []string) {
	s.mu.Lock()
	s.want = make(map[string]bool, len(symbols))
	s.order = append([]string(nil), symbols...)
	for _, sym := range symbols {
		s.want[sym] = true
	}
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Status is the stream's state for /stats.
type Status struct {
	Connected  bool              `json:"connected"`
	Wanted     int               `json:"symbols_wanted"`
	Subscribed int               `json:"symbols_subscribed"`
	Failed     map[string]string `json:"symbols_failed,omitempty"`
	LastTick   *time.Time        `json:"last_tick_at,omitempty"`
	Ticks      int64             `json:"ticks_received"`
	Reconnects int               `json:"reconnects"`
}

// Status reports the stream's state.
func (s *Stream) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Connected: s.connected, Wanted: len(s.want), Subscribed: len(s.subbed), Ticks: s.ticks, Reconnects: s.reconnect}
	if len(s.failed) > 0 {
		st.Failed = map[string]string{}
		for k, v := range s.failed {
			st.Failed[k] = v
		}
	}
	if !s.lastTick.IsZero() {
		t := s.lastTick
		st.LastTick = &t
	}
	return st
}

// Run keeps the stream connected until ctx ends.
func (s *Stream) Run(ctx context.Context) {
	if s.key == "" {
		s.log.Warn("stream disabled: TWELVEDATA_API_KEY is not set")
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		if !s.hasWanted() {
			select {
			case <-ctx.Done():
				return
			case <-s.changed:
				continue
			}
		}
		start := time.Now()
		err := s.session(ctx)
		s.mu.Lock()
		s.connected = false
		s.subbed = map[string]bool{}
		s.reconnect++
		s.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		s.log.Warn("stream disconnected, reconnecting", "err", err, "in", backoff)
		if sleep(ctx, backoff) != nil {
			return
		}
		backoff = time.Duration(math.Min(float64(backoff*2), float64(8*time.Second)))
	}
}

func (s *Stream) hasWanted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.want) > 0
}

func (s *Stream) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	dialCtx, dcancel := context.WithTimeout(ctx, 15*time.Second)
	defer dcancel()
	conn, _, err := websocket.Dial(dialCtx, s.url, &websocket.DialOptions{HTTPHeader: http.Header{"X-TD-APIKEY": []string{s.key}}})
	if err != nil {
		return err
	}
	conn.SetReadLimit(8 << 20)
	defer func() { _ = conn.CloseNow() }()
	s.mu.Lock()
	s.connected = true
	s.mu.Unlock()
	s.log.Info("stream connected")

	errc := make(chan error, 2)
	go func() { errc <- s.readLoop(ctx, conn) }()
	go func() { errc <- s.writeLoop(ctx, conn) }()
	return <-errc
}

func (s *Stream) writeLoop(ctx context.Context, conn *websocket.Conn) error {
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	if err := s.sync(ctx, conn); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			if err := send(ctx, conn, map[string]any{"action": "heartbeat"}); err != nil {
				return err
			}
		case <-s.changed:
			// Coalesce bursts of rule changes into one subscribe message (the API allows ~100 events a minute).
			if sleep(ctx, 500*time.Millisecond) != nil {
				return ctx.Err()
			}
			select {
			case <-s.changed:
			default:
			}
			if err := s.sync(ctx, conn); err != nil {
				return err
			}
		}
	}
}

// sync subscribes to wanted symbols not yet subscribed and unsubscribes the rest.
func (s *Stream) sync(ctx context.Context, conn *websocket.Conn) error {
	s.mu.Lock()
	var add, drop []string
	for _, sym := range s.order {
		if s.want[sym] && !s.subbed[sym] {
			add = append(add, sym)
		}
	}
	for sym := range s.subbed {
		if !s.want[sym] {
			drop = append(drop, sym)
		}
	}
	for _, sym := range add {
		s.subbed[sym] = true
		delete(s.failed, sym)
	}
	for _, sym := range drop {
		delete(s.subbed, sym)
	}
	s.mu.Unlock()
	sort.Strings(drop)
	for _, batch := range chunk(drop, 1000) {
		if err := send(ctx, conn, map[string]any{"action": "unsubscribe", "params": map[string]string{"symbols": strings.Join(batch, ",")}}); err != nil {
			return err
		}
	}
	for _, batch := range chunk(add, 1000) {
		if err := send(ctx, conn, map[string]any{"action": "subscribe", "params": map[string]string{"symbols": strings.Join(batch, ",")}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Stream) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		readCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		_, data, err := conn.Read(readCtx)
		arrived := time.Now().UTC()
		cancel()
		if err != nil {
			return err
		}
		var ev struct {
			Event     string          `json:"event"`
			Symbol    string          `json:"symbol"`
			Price     json.Number     `json:"price"`
			Timestamp json.Number     `json:"timestamp"`
			Status    string          `json:"status"`
			Fails     []streamSymbol  `json:"fails"`
			Messages  json.RawMessage `json:"messages"`
		}
		dec := json.NewDecoder(strings.NewReader(string(data)))
		dec.UseNumber()
		if err := dec.Decode(&ev); err != nil {
			continue
		}
		switch ev.Event {
		case "price":
			p, err := ev.Price.Float64()
			if err != nil || p <= 0 {
				continue
			}
			t := arrived
			if ts, err := ev.Timestamp.Float64(); err == nil && ts > 0 {
				t = unixAny(ts)
			}
			s.mu.Lock()
			s.lastTick = arrived
			s.ticks++
			s.mu.Unlock()
			s.onTick(Tick{Symbol: ev.Symbol, Price: p, Time: t, Arrived: arrived})
		case "subscribe-status":
			if len(ev.Fails) > 0 {
				s.mu.Lock()
				for _, f := range ev.Fails {
					delete(s.subbed, f.Symbol)
					s.failed[f.Symbol] = "subscription refused by the API"
				}
				s.mu.Unlock()
				s.log.Warn("stream refused symbols", "count", len(ev.Fails))
			}
		}
	}
}

type streamSymbol struct {
	Symbol string `json:"symbol"`
}

// unixAny reads a unix time in seconds, milliseconds or microseconds.
func unixAny(v float64) time.Time {
	switch {
	case v > 1e15:
		return time.UnixMicro(int64(v)).UTC()
	case v > 1e12:
		return time.UnixMilli(int64(v)).UTC()
	default:
		sec, frac := math.Modf(v)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC()
	}
}

func send(ctx context.Context, conn *websocket.Conn, msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func chunk(xs []string, n int) [][]string {
	var out [][]string
	for len(xs) > 0 {
		k := min(n, len(xs))
		out = append(out, xs[:k])
		xs = xs[k:]
	}
	return out
}
