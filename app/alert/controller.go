package alert

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/platform/httpx"
)

// Controller serves GET /users/{user_id}/alerts.
type Controller struct{ svc *Service }

// NewController returns the alert controller.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/alerts", ctl.list)
	r.GET("/users/:user_id/alerts/stream", ctl.stream)
}

// StreamEvery is how often the alert stream looks for new alerts; MaxStreams caps open streams,
// since each one reads the database on that beat.
const (
	StreamEvery    = 250 * time.Millisecond
	StreamLookback = 5 * time.Second
	MaxStreams     = 256
)

var open atomic.Int64

// stream sends each new alert as a server-sent event the moment it is stored: the same rows as
// GET /alerts, so a client that reconnects with since (or Last-Event-ID) misses nothing.
func (ctl *Controller) stream(c *gin.Context) {
	if open.Add(1) > MaxStreams {
		open.Add(-1)
		httpx.Error(c, http.StatusServiceUnavailable, "too many open alert streams; poll GET /users/{user_id}/alerts instead")
		return
	}
	defer open.Add(-1)
	ctx := c.Request.Context()
	user := c.Param("user_id")
	cursor := time.Now().UTC()
	if s := c.Query("since"); s != "" {
		t, err := httpx.ParseTime(s)
		if err != nil {
			httpx.Error(c, http.StatusBadRequest, "since: "+err.Error())
			return
		}
		cursor = t
	} else if id := c.GetHeader("Last-Event-ID"); id != "" {
		if t, err := httpx.ParseTime(id); err == nil {
			cursor = t
		}
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	// Alerts are stamped when detected and stored a moment later, by more than one writer, so an
	// alert can land with a stamp just before one already sent. Each read looks back a few
	// seconds and skips what was sent.
	from := cursor
	sent := map[string]time.Time{}
	tick := time.NewTicker(StreamEvery)
	defer tick.Stop()
	keepAlive := time.NewTicker(15 * time.Second)
	defer keepAlive.Stop()
	_, _ = io.WriteString(c.Writer, ": connected\n\n")
	c.Writer.Flush()
	for {
		alerts, err := ctl.svc.List(ctx, user, cursor.Add(-StreamLookback), 2000)
		if err != nil {
			return
		}
		for _, a := range alerts {
			if _, ok := sent[a.ID]; ok || a.DetectedAt.Before(from) {
				continue
			}
			if a.DetectedAt.After(cursor) {
				cursor = a.DetectedAt
			}
			sent[a.ID] = a.DetectedAt
			b, err := json.Marshal(a)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(c.Writer, "id: %s\nevent: alert\ndata: %s\n\n", a.DetectedAt.Format(time.RFC3339Nano), b); err != nil {
				return
			}
		}
		if len(alerts) > 0 {
			c.Writer.Flush()
		}
		for id, at := range sent {
			if at.Before(cursor.Add(-2 * StreamLookback)) {
				delete(sent, id)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-keepAlive.C:
			if _, err := io.WriteString(c.Writer, ": keep-alive\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		case <-tick.C:
		}
	}
}

func (ctl *Controller) list(c *gin.Context) {
	since := time.Unix(0, 0)
	if s := c.Query("since"); s != "" {
		t, err := httpx.ParseTime(s)
		if err != nil {
			httpx.Error(c, http.StatusBadRequest, "since: "+err.Error())
			return
		}
		since = t
	}
	limit := 0
	if s := c.Query("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			httpx.Error(c, http.StatusBadRequest, "limit: must be a positive whole number")
			return
		}
		limit = n
	}
	alerts, err := ctl.svc.List(c.Request.Context(), c.Param("user_id"), since, limit)
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not read alerts")
		return
	}
	c.JSON(http.StatusOK, gin.H{"alerts": alerts})
}
