// Package twelvedata is the engine's only door to the Twelve Data API: REST calls through one
// credit budget, and the WebSocket price stream.
package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Client calls the REST API. Every call costs credits from one shared Limiter.
type Client struct {
	base    string
	key     string
	http    *http.Client
	limiter *Limiter
	log     *slog.Logger
}

// NewClient returns a REST client.
func NewClient(base, key string, limiter *Limiter, log *slog.Logger) *Client {
	return &Client{base: strings.TrimRight(base, "/"), key: key, http: &http.Client{Timeout: 30 * time.Second}, limiter: limiter, log: log}
}

// Limiter is the client's credit budget.
func (c *Client) Limiter() *Limiter { return c.limiter }

// APIError is an error the API returned.
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("twelve data %d: %s", e.Code, e.Message) }

// ErrNoKey means no API key is configured.
var ErrNoKey = errors.New("TWELVEDATA_API_KEY is not set")

// Get calls GET /{path} with params and returns the raw JSON body. It spends one credit, waits for
// the next minute on 429 and tries again, and turns {"status":"error"} bodies into *APIError.
func (c *Client) Get(ctx context.Context, path string, params map[string]string) (json.RawMessage, error) {
	if c.key == "" {
		return nil, ErrNoKey
	}
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	q.Set("apikey", c.key)
	u := c.base + "/" + strings.TrimLeft(path, "/") + "?" + q.Encode()
	for attempt := 0; ; attempt++ {
		if err := c.limiter.Take(ctx, 1); err != nil {
			return nil, err
		}
		body, status, err := c.do(ctx, u)
		if err != nil {
			if attempt < 2 && ctx.Err() == nil {
				c.log.Warn("twelve data request failed, retrying", "path", path, "err", err)
				if err := sleep(ctx, time.Duration(attempt+1)*time.Second); err != nil {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		apiErr := parseError(body, status)
		if apiErr != nil && apiErr.Code == http.StatusTooManyRequests {
			// The minute's credits are used up: wait for the next minute, never retry at once.
			c.limiter.Exhaust()
			wait := c.limiter.UntilNextMinute()
			c.log.Warn("credits used up for this minute, waiting", "path", path, "wait", wait.Round(time.Millisecond))
			if err := sleep(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		if apiErr != nil {
			return nil, apiErr
		}
		return body, nil
	}
}

func (c *Client) do(ctx context.Context, u string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, redact(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, 0, redact(err)
	}
	if resp.StatusCode >= 500 {
		return nil, resp.StatusCode, fmt.Errorf("twelve data http %d", resp.StatusCode)
	}
	return body, resp.StatusCode, nil
}

// redact strips the URL (which carries the key) from transport errors.
func redact(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	return err
}

func parseError(body []byte, status int) *APIError {
	var e struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	}
	if json.Unmarshal(body, &e) == nil && e.Status == "error" {
		if e.Code == 0 {
			e.Code = status
		}
		return &APIError{Code: e.Code, Message: e.Message}
	}
	if status == http.StatusTooManyRequests {
		return &APIError{Code: status, Message: "too many requests"}
	}
	if status >= 400 {
		return &APIError{Code: status, Message: strings.TrimSpace(string(body))}
	}
	return nil
}

// Bar is one candle from /time_series.
type Bar struct {
	Time  time.Time // the bar's open time (UTC for intraday when asked so; the date for 1day)
	Date  string    // the datetime as the API wrote it
	Close float64
}

// Series is a /time_series answer: bars oldest first, and the exchange's time zone.
type Series struct {
	Bars     []Bar
	Timezone string
	Type     string
}

// TimeSeries returns bars oldest first.
func (c *Client) TimeSeries(ctx context.Context, symbol, interval string, outputsize int) ([]Bar, error) {
	s, err := c.Series(ctx, symbol, interval, outputsize)
	return s.Bars, err
}

// Series returns bars oldest first with the exchange's metadata.
func (c *Client) Series(ctx context.Context, symbol, interval string, outputsize int) (Series, error) {
	body, err := c.Get(ctx, "time_series", map[string]string{
		"symbol": symbol, "interval": interval, "outputsize": strconv.Itoa(outputsize), "timezone": "UTC", "order": "asc",
	})
	if err != nil {
		return Series{}, err
	}
	var r struct {
		Meta struct {
			Timezone string `json:"exchange_timezone"`
			Type     string `json:"type"`
		} `json:"meta"`
		Values []map[string]string `json:"values"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return Series{}, fmt.Errorf("time_series %s: %w", symbol, err)
	}
	bars := make([]Bar, 0, len(r.Values))
	for _, v := range r.Values {
		t, err := ParseTime(v["datetime"])
		if err != nil {
			continue
		}
		cl, err := strconv.ParseFloat(v["close"], 64)
		if err != nil {
			continue
		}
		bars = append(bars, Bar{Time: t, Date: v["datetime"], Close: cl})
	}
	sort.Slice(bars, func(i, j int) bool { return bars[i].Time.Before(bars[j].Time) })
	return Series{Bars: bars, Timezone: r.Meta.Timezone, Type: r.Meta.Type}, nil
}

// Point is one indicator value by date.
type Point struct {
	Date   string
	Time   time.Time
	Values map[string]float64
}

// Indicator calls an indicator endpoint and returns its points oldest first.
func (c *Client) Indicator(ctx context.Context, name, symbol, interval string, outputsize int, params map[string]string) ([]Point, error) {
	p := map[string]string{"symbol": symbol, "interval": interval, "outputsize": strconv.Itoa(outputsize), "timezone": "UTC", "order": "asc"}
	for k, v := range params {
		p[k] = v
	}
	body, err := c.Get(ctx, name, p)
	if err != nil {
		return nil, err
	}
	var r struct {
		Values []map[string]any `json:"values"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("%s %s: %w", name, symbol, err)
	}
	pts := make([]Point, 0, len(r.Values))
	for _, v := range r.Values {
		ds, _ := v["datetime"].(string)
		t, err := ParseTime(ds)
		if err != nil {
			continue
		}
		vals := map[string]float64{}
		for k, x := range v {
			if k == "datetime" {
				continue
			}
			switch n := x.(type) {
			case string:
				if f, err := strconv.ParseFloat(n, 64); err == nil {
					vals[k] = f
				}
			case float64:
				vals[k] = n
			}
		}
		pts = append(pts, Point{Date: ds, Time: t, Values: vals})
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Time.Before(pts[j].Time) })
	return pts, nil
}

// ParseTime reads the API's datetime formats as UTC.
func ParseTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("bad datetime %q", s)
}
