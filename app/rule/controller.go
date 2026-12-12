package rule

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"tripwire/platform/httpx"
)

// Controller serves the rules API.
type Controller struct{ svc *Service }

// NewController returns the rule controller.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user_id/rules", ctl.create)
	r.GET("/users/:user_id/rules", ctl.list)
	r.GET("/users/:user_id/rules/:rule_id", ctl.get)
	r.DELETE("/users/:user_id/rules/:rule_id", ctl.remove)
}

// view is a rule as the API returns it.
type view struct {
	RuleID    string          `json:"rule_id"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
	Mode      Mode            `json:"mode"`
	CreatedAt string          `json:"created_at"`
}

func toView(r *Rule) view {
	return view{r.ID, r.Name, r.Symbols, r.Condition, r.Mode, r.CreatedAt.Format("2006-01-02T15:04:05.000Z07:00")}
}

// ReadSpec reads a rule body, as POST /users/{user_id}/rules and POST /users/{user_id}/backtest
// take it. On a bad body it answers 400 itself and returns false.
func ReadSpec(c *gin.Context) (Spec, bool) {
	var spec Spec
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		httpx.Error(c, http.StatusBadRequest, "body: too large or unreadable (limit 1 MB)")
		return spec, false
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	if err := dec.Decode(&spec); err != nil {
		httpx.Error(c, http.StatusBadRequest, "body: invalid JSON: "+err.Error()+`; send {"name": "...", "symbols": ["EUR/USD"], "condition": {...}}`)
		return spec, false
	}
	if dec.More() {
		httpx.Error(c, http.StatusBadRequest, "body: one JSON object expected")
		return spec, false
	}
	return spec, true
}

func (ctl *Controller) create(c *gin.Context) {
	spec, ok := ReadSpec(c)
	if !ok {
		return
	}
	r, err := ctl.svc.Create(c.Request.Context(), c.Param("user_id"), spec)
	var pe *ParseError
	switch {
	case errors.As(err, &pe):
		httpx.Error(c, http.StatusBadRequest, pe.Error())
		return
	case err != nil:
		httpx.Error(c, http.StatusInternalServerError, "could not save the rule")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"rule_id": r.ID, "rule": toView(r)})
}

func (ctl *Controller) list(c *gin.Context) {
	rules, err := ctl.svc.List(c.Request.Context(), c.Param("user_id"))
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not read rules")
		return
	}
	out := make([]view, 0, len(rules))
	for _, r := range rules {
		out = append(out, toView(r))
	}
	c.JSON(http.StatusOK, gin.H{"rules": out})
}

func (ctl *Controller) get(c *gin.Context) {
	r, err := ctl.svc.Get(c.Request.Context(), c.Param("user_id"), c.Param("rule_id"))
	if errors.Is(err, ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, "rule "+c.Param("rule_id")+" not found for this user")
		return
	}
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not read the rule")
		return
	}
	c.JSON(http.StatusOK, toView(r))
}

func (ctl *Controller) remove(c *gin.Context) {
	err := ctl.svc.Delete(c.Request.Context(), c.Param("user_id"), c.Param("rule_id"))
	if errors.Is(err, ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, "rule "+c.Param("rule_id")+" not found for this user")
		return
	}
	if err != nil {
		httpx.Error(c, http.StatusInternalServerError, "could not delete the rule")
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": c.Param("rule_id")})
}
