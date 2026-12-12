// Package eval serves POST /eval/ticks: the organiser's own ticks, fed into the same engine path
// as the WebSocket.
package eval

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"tripwire/app/market"
	"tripwire/platform/httpx"
)

// MaxTicks bounds one request.
const MaxTicks = 100000

// Controller serves POST /eval/ticks.
type Controller struct {
	engine *market.Service
	token  string
}

// NewController returns the eval controller. The endpoint is open, as the organiser decided on
// the day; a non-empty token (EVAL_TOKEN) makes it require Authorization: Bearer <token> again.
func NewController(engine *market.Service, token string) *Controller {
	return &Controller{engine: engine, token: token}
}

// Register adds the route.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/eval/ticks", ctl.ticks)
}

type tickIn struct {
	Symbol    string          `json:"symbol"`
	Price     *float64        `json:"price"`
	Timestamp json.RawMessage `json:"timestamp"`
}

func (ctl *Controller) authorized(c *gin.Context) bool {
	if ctl.token == "" {
		return true
	}
	got, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(ctl.token)) == 1
}

func (ctl *Controller) ticks(c *gin.Context) {
	if !ctl.authorized(c) {
		httpx.Error(c, http.StatusUnauthorized, "Authorization: Bearer <token> is missing or wrong")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 32<<20))
	if err != nil {
		httpx.Error(c, http.StatusBadRequest, "body: too large or unreadable (limit 32 MB)")
		return
	}
	var req struct {
		Ticks []tickIn `json:"ticks"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		httpx.Error(c, http.StatusBadRequest, `body: invalid JSON; send {"ticks": [{"symbol": "EVAL:A", "price": 1.0849, "timestamp": "2026-12-12T15:00:00.120Z"}]}`)
		return
	}
	if len(req.Ticks) > MaxTicks {
		httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("ticks: at most %d per request", MaxTicks))
		return
	}
	ticks := make([]market.Tick, 0, len(req.Ticks))
	for i, t := range req.Ticks {
		if t.Symbol == "" {
			httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("ticks[%d]: symbol is required", i))
			return
		}
		if t.Price == nil {
			httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("ticks[%d]: price is required", i))
			return
		}
		var ts string
		var num float64
		var tsStr string
		switch {
		case json.Unmarshal(t.Timestamp, &ts) == nil:
			tsStr = ts
		case json.Unmarshal(t.Timestamp, &num) == nil:
			tsStr = fmt.Sprintf("%f", num)
		default:
			httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("ticks[%d]: timestamp is required, RFC 3339 like 2026-12-12T15:00:00.120Z", i))
			return
		}
		at, err := httpx.ParseTime(tsStr)
		if err != nil {
			httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("ticks[%d]: timestamp %s", i, err.Error()))
			return
		}
		ticks = append(ticks, market.Tick{Symbol: t.Symbol, Price: *t.Price, Time: at})
	}
	n, err := ctl.engine.EvalTicks(c.Request.Context(), ticks)
	var ve *market.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.Error(c, http.StatusBadRequest, ve.Error())
	case err != nil:
		httpx.Error(c, http.StatusInternalServerError, "could not apply the ticks: "+err.Error())
	default:
		c.JSON(http.StatusOK, gin.H{"accepted": n})
	}
}
