// Package system serves the engine's health and counters.
package system

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"tripwire/app/alert"
	"tripwire/app/market"
	"tripwire/platform/twelvedata"
)

// Version is the build's commit, set at build time with
// -ldflags "-X tripwire/app/system.Version=<commit>"; "dev" otherwise.
var Version = "dev"

// Counters is what /stats reads.
type Counters struct {
	Engine  *market.Service
	Stream  *twelvedata.Stream
	Limiter *twelvedata.Limiter
	Daily   interface{ Count() int }
	News    interface{ Count() int }
	Alerts  interface {
		Count(ctx context.Context) (int64, error)
	}
	Started time.Time
	Boots   int64 // engine starts recorded in the database, this one included
}

// Controller serves /health and /stats.
type Controller struct{ c Counters }

// NewController returns the system controller.
func NewController(c Counters) *Controller { return &Controller{c: c} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/health", ctl.health)
	r.GET("/stats", ctl.stats)
}

func (ctl *Controller) health(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "uptime_s": int(time.Since(ctl.c.Started).Seconds()), "version": Version})
}

func (ctl *Controller) stats(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	used, total, per := ctl.c.Limiter.Stats()
	alerts, _ := ctl.c.Alerts.Count(ctx)
	c.JSON(http.StatusOK, gin.H{
		"engine":             ctl.c.Engine.Snapshot(ctx),
		"stream":             ctl.c.Stream.Status(),
		"credits":            gin.H{"used_this_minute": used, "per_minute": per, "used_since_start": total},
		"daily_rules":        ctl.c.Daily.Count(),
		"news_rules":         ctl.c.News.Count(),
		"alerts":             alerts,
		"restarts":           max(ctl.c.Boots-1, 0),
		"duplicates_blocked": alert.DuplicatesBlocked(),
		"uptime_s":           int(time.Since(ctl.c.Started).Seconds()),
	})
}
