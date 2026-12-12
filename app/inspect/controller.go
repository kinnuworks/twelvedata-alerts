// Package inspect serves a rule's live state: the values each comparison sees right now and
// whether it holds, so a trader (or an agent) can see how close a rule is to firing.
package inspect

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"tripwire/app/daily"
	"tripwire/app/market"
	"tripwire/app/rule"
	"tripwire/platform/httpx"
)

// StreamStatus reads stream rules (market.Service).
type StreamStatus interface {
	Status(ctx context.Context, r *rule.Rule) ([]market.SymbolStatus, error)
}

// DailyStatus reads daily rules (daily.Runner).
type DailyStatus interface {
	Status(ctx context.Context, r *rule.Rule) []daily.SymbolStatus
}

// Controller serves GET /users/{user_id}/rules/{rule_id}/status.
type Controller struct {
	rules  *rule.Service
	stream StreamStatus
	daily  DailyStatus
}

// NewController returns the status controller.
func NewController(rules *rule.Service, stream StreamStatus, daily DailyStatus) *Controller {
	return &Controller{rules: rules, stream: stream, daily: daily}
}

// Register adds the route.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/rules/:rule_id/status", ctl.status)
}

func (ctl *Controller) status(c *gin.Context) {
	ctx := c.Request.Context()
	r, err := ctl.rules.Get(ctx, c.Param("user_id"), c.Param("rule_id"))
	if errors.Is(err, rule.ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, "rule "+c.Param("rule_id")+" not found for this user")
		return
	}
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not read the rule")
		return
	}
	resp := gin.H{"rule_id": r.ID, "mode": r.Mode}
	switch r.Mode {
	case rule.ModeStream:
		st, err := ctl.stream.Status(ctx, r)
		if err != nil {
			httpx.Error(c, http.StatusServiceUnavailable, "engine busy: "+err.Error())
			return
		}
		resp["symbols"] = st
	case rule.ModeDaily:
		resp["symbols"] = ctl.daily.Status(ctx, r)
	default:
		resp["symbols"] = []any{}
	}
	c.JSON(http.StatusOK, resp)
}
