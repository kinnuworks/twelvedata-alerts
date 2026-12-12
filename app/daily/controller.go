package daily

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"tripwire/app/rule"
	"tripwire/platform/httpx"
)

// Controller serves GET /users/{user_id}/rules/{rule_id}/backtest.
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
}

func (ctl *Controller) backtest(c *gin.Context) {
	days := 30
	if s := c.Query("days"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > MaxDays {
			httpx.Error(c, http.StatusBadRequest, "days: must be a whole number from 1 to "+strconv.Itoa(MaxDays))
			return
		}
		days = n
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
