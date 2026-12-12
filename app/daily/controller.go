package daily

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"tripwire/app/rule"
	"tripwire/platform/httpx"
)

// Controller serves GET /users/{user_id}/rules/{rule_id}/backtest, and POST
// /users/{user_id}/backtest for a rule that isn't saved yet.
type Controller struct {
	svc   *Service
	rules *rule.Service
}

// NewController returns the backtest controller.
func NewController(svc *Service, rules *rule.Service) *Controller {
	return &Controller{svc: svc, rules: rules}
}

// Register adds the route.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/rules/:rule_id/backtest", ctl.backtest)
	r.POST("/users/:user_id/backtest", ctl.draft)
}

// days reads ?days= (30 when absent); on a bad value it answers 400 itself.
func days(c *gin.Context) (int, bool) {
	s := c.Query("days")
	if s == "" {
		return 30, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxDays {
		httpx.Error(c, http.StatusBadRequest, "days: must be a whole number from 1 to "+strconv.Itoa(MaxDays))
		return 0, false
	}
	return n, true
}

// draft backtests a rule from the body without saving it: the builder shows what a rule would
// have fired before the trader saves it.
func (ctl *Controller) draft(c *gin.Context) {
	n, ok := days(c)
	if !ok {
		return
	}
	spec, ok := rule.ReadSpec(c)
	if !ok {
		return
	}
	r, err := rule.Compile(spec)
	if err != nil {
		httpx.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	r.UserID = c.Param("user_id")
	ctl.respond(c, r, n)
}

func (ctl *Controller) backtest(c *gin.Context) {
	n, ok := days(c)
	if !ok {
		return
	}
	r, err := ctl.rules.Get(c.Request.Context(), c.Param("user_id"), c.Param("rule_id"))
	if errors.Is(err, rule.ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, "rule "+c.Param("rule_id")+" not found for this user")
		return
	}
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not read the rule")
		return
	}
	ctl.respond(c, r, n)
}

func (ctl *Controller) respond(c *gin.Context, r *rule.Rule, days int) {
	res, err := ctl.svc.Backtest(c.Request.Context(), r, days)
	var intraday ErrIntraday
	switch {
	case errors.As(err, &intraday):
		httpx.Error(c, http.StatusBadRequest, err.Error())
	case err != nil:
		httpx.Error(c, http.StatusBadGateway, err.Error())
	default:
		c.JSON(http.StatusOK, res)
	}
}
