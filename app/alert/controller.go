package alert

import (
	"net/http"
	"strconv"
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
