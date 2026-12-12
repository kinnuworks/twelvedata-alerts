// Package docs serves the machine-readable description of the API, built from the same registries
// the engine validates with, so it can't drift from what the engine accepts.
package docs

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"tripwire/app/market/indicator"
	"tripwire/app/rule"
)

// Controller serves /openapi.json.
type Controller struct{}

// Register adds the route.
func (Controller) Register(r gin.IRouter) {
	r.GET("/openapi.json", func(c *gin.Context) { c.JSON(http.StatusOK, Spec()) })
}

type m = map[string]any

func ref(name string) m { return m{"$ref": "#/components/schemas/" + name} }

// Spec builds the OpenAPI 3.1 document.
func Spec() m {
	errResp := m{"description": "The request can't be served; error says exactly what to fix", "content": m{"application/json": m{"schema": ref("Error")}}}
	userParam := m{"name": "user_id", "in": "path", "required": true, "schema": m{"type": "string"}, "description": "Any string that identifies the trader or agent"}
	ruleParam := m{"name": "rule_id", "in": "path", "required": true, "schema": m{"type": "string"}}
	return m{
		"openapi": "3.1.0",
		"info": m{
			"title":   "Tripwire alert engine",
			"version": "1.0.0",
			"description": "Traders and agents describe market events as rules; the engine watches Twelve Data and stores each firing exactly once. " +
				"Stream rules (price and intraday indicators) are checked on every tick of their symbols; daily rules (1day indicators, fundamentals) on every closed daily candle. " +
				"A rule fires when its condition becomes true and fires again only after it has been false.",
		},
		"paths": m{
			"/users/{user_id}/rules": m{
				"post": m{
					"summary": "Create a rule", "operationId": "createRule", "parameters": []m{userParam},
					"requestBody": m{"required": true, "content": m{"application/json": m{"schema": ref("RuleSpec"), "example": m{
						"name": "EUR/USD above 1.085 with low RSI", "symbols": []string{"EUR/USD"},
						"condition": m{"all": []m{
							{"left": m{"price": m{}}, "op": "crosses_above", "right": m{"value": 1.085}},
							{"left": m{"indicator": m{"name": "rsi", "interval": "5min", "time_period": 14}}, "op": "lt", "right": m{"value": 40}},
						}},
					}}}},
					"responses": m{"201": m{"description": "Created", "content": m{"application/json": m{"schema": m{"type": "object", "required": []string{"rule_id"}, "properties": m{"rule_id": m{"type": "string"}, "rule": ref("Rule")}}}}}, "400": errResp},
				},
				"get": m{"summary": "List a user's rules", "operationId": "listRules", "parameters": []m{userParam},
					"responses": m{"200": m{"description": "Rules, oldest first", "content": m{"application/json": m{"schema": m{"type": "object", "properties": m{"rules": m{"type": "array", "items": ref("Rule")}}}}}}}},
			},
			"/users/{user_id}/rules/{rule_id}": m{
				"get":    m{"summary": "Get a rule", "operationId": "getRule", "parameters": []m{userParam, ruleParam}, "responses": m{"200": m{"description": "The rule", "content": m{"application/json": m{"schema": ref("Rule")}}}, "404": errResp}},
				"delete": m{"summary": "Delete a rule (its alerts stay)", "operationId": "deleteRule", "parameters": []m{userParam, ruleParam}, "responses": m{"200": m{"description": "Deleted"}, "404": errResp}},
			},
			"/users/{user_id}/rules/{rule_id}/backtest": m{"get": m{
				"summary": "What the rule would have fired over the last N trading days", "operationId": "backtestRule",
				"description": "Replays the rule on closed daily candles (a trading day is a day with a daily candle for that symbol). Price is the daily close; indicators are the API's own daily values; field is the current value.",
				"parameters":  []m{userParam, ruleParam, {"name": "days", "in": "query", "schema": m{"type": "integer", "minimum": 1, "default": 30}}},
				"responses":   m{"200": m{"description": "Firings", "content": m{"application/json": m{"schema": ref("Backtest")}}}, "400": errResp, "404": errResp},
			}},
			"/users/{user_id}/backtest": m{"post": m{
				"summary": "Backtest a rule before saving it", "operationId": "backtestDraft",
				"description": "Takes the same body as creating a rule, answers like the saved rule's backtest, and saves nothing.",
				"parameters":  []m{userParam, {"name": "days", "in": "query", "schema": m{"type": "integer", "minimum": 1, "default": 30}}},
				"requestBody": m{"required": true, "content": m{"application/json": m{"schema": ref("RuleSpec")}}},
				"responses":   m{"200": m{"description": "Firings", "content": m{"application/json": m{"schema": ref("Backtest")}}}, "400": errResp},
			}},
			"/users/{user_id}/rules/{rule_id}/status": m{"get": m{
				"summary": "The rule's live state: each comparison's current values and whether it holds", "operationId": "ruleStatus",
				"description": "Per symbol: price, whether the rule is active, its firing count, and every comparison with left_value, right_value and holds. Stream rules read the engine's live candles; daily rules read the latest closed daily candle.",
				"parameters":  []m{userParam, ruleParam},
				"responses":   m{"200": m{"description": "Live state"}, "404": errResp},
			}},
			"/users/{user_id}/alerts/stream": m{"get": m{
				"summary": "Server-sent events: each new alert the moment it is stored", "operationId": "streamAlerts",
				"description": "text/event-stream. Each event is one Alert as JSON (event: alert). Send since (RFC 3339) to replay alerts detected at or after it first. Reconnect with Last-Event-ID or since to resume without gaps.",
				"parameters":  []m{userParam, {"name": "since", "in": "query", "schema": m{"type": "string", "format": "date-time"}}},
				"responses":   m{"200": m{"description": "Event stream", "content": m{"text/event-stream": m{}}}},
			}},
			"/users/{user_id}/alerts": m{"get": m{
				"summary": "Alerts detected at or after since, oldest first", "operationId": "listAlerts",
				"parameters": []m{userParam, {"name": "since", "in": "query", "schema": m{"type": "string", "format": "date-time"}, "description": "RFC 3339; omit for all"}},
				"responses":  m{"200": m{"description": "Alerts", "content": m{"application/json": m{"schema": m{"type": "object", "properties": m{"alerts": m{"type": "array", "items": ref("Alert")}}}}}}, "400": errResp},
			}},
			"/eval/ticks": m{"post": m{
				"summary": "Feed ticks for EVAL: symbols through the same path as the stream", "operationId": "evalTicks",
				"description": "Open, no authorization (organiser decision). All or nothing. Ticks for one symbol must be in timestamp order. Responds after every tick is checked and its alerts are saved.",
				"requestBody": m{"required": true, "content": m{"application/json": m{"schema": ref("Ticks")}}},
				"responses":   m{"200": m{"description": "Applied", "content": m{"application/json": m{"schema": m{"type": "object", "properties": m{"accepted": m{"type": "integer"}}}}}}, "400": errResp},
			}},
			"/stats":  m{"get": m{"summary": "Engine counters: rules, ticks, latency, credits, stream state", "operationId": "stats", "responses": m{"200": m{"description": "Counters"}}}},
			"/health": m{"get": m{"summary": "Liveness", "operationId": "health", "responses": m{"200": m{"description": "Up"}}}},
		},
		"components": m{
			"securitySchemes": m{"bearer": m{"type": "http", "scheme": "bearer"}},
			"schemas":         schemas(),
		},
	}
}

func schemas() m {
	return m{
		"Error":    m{"type": "object", "required": []string{"error"}, "properties": m{"error": m{"type": "string", "description": "<json path>: <what to fix>"}}},
		"RuleSpec": m{"type": "object", "required": []string{"symbols", "condition"}, "properties": m{"name": m{"type": "string"}, "symbols": m{"type": "array", "minItems": 1, "items": m{"type": "string"}, "examples": []any{[]string{"EUR/USD", "BTC/USD", "AAPL"}}}, "condition": ref("Condition")}},
		"Rule": m{"type": "object", "properties": m{"rule_id": m{"type": "string"}, "name": m{"type": "string"}, "symbols": m{"type": "array", "items": m{"type": "string"}},
			"condition": ref("Condition"), "mode": m{"enum": []string{string(rule.ModeStream), string(rule.ModeDaily), string(rule.ModeNews)}}, "created_at": m{"type": "string", "format": "date-time"}}},
		"Condition": m{"oneOf": []m{
			{"type": "object", "required": []string{"all"}, "properties": m{"all": m{"type": "array", "minItems": 1, "items": ref("Condition")}}, "additionalProperties": false},
			{"type": "object", "required": []string{"any"}, "properties": m{"any": m{"type": "array", "minItems": 1, "items": ref("Condition")}}, "additionalProperties": false},
			ref("Comparison"),
		}},
		"Comparison": m{"type": "object", "required": []string{"left", "op", "right"}, "additionalProperties": false, "properties": m{
			"left": ref("Operand"), "right": ref("Operand"),
			"op": m{"enum": rule.OperatorNames(), "description": "gt/gte/lt/lte compare current values; crosses_above/crosses_below are true only at the moment of crossing (previous: left <= right, now: left > right, or the reverse)"},
		}},
		"Operand": m{"description": "Exactly one key, one of: " + joinKinds(), "oneOf": []m{
			{"type": "object", "required": []string{"value"}, "properties": m{"value": m{"type": "number"}}, "additionalProperties": false},
			{"type": "object", "required": []string{"price"}, "properties": m{"price": m{"type": "object", "maxProperties": 0}}, "additionalProperties": false, "description": "Stream: the latest tick. Daily: the close of the latest daily candle."},
			{"type": "object", "required": []string{"indicator"}, "additionalProperties": false, "properties": m{"indicator": m{
				"type": "object", "required": []string{"name", "interval"},
				"properties": m{
					"name":     m{"type": "string", "description": "Any Twelve Data indicator on 1day; on intraday intervals the engine computes " + join(indicator.Names())},
					"interval": m{"enum": rule.SupportedIntervals()},
					"output":   m{"type": "string", "description": "One line of a multi-line indicator: macd, macd_signal, macd_hist for macd; upper_band, middle_band, lower_band for bbands. Without it the first line is used (macd, upper_band); an unknown line is a 400."},
				},
				"additionalProperties": m{"type": []string{"number", "string"}, "description": "Indicator parameters, e.g. time_period"},
			}}},
			{"type": "object", "required": []string{"news"}, "additionalProperties": false, "description": "1 while a fresh news item (Twelve Data /press_releases) for the symbol is handled, else 0: {\"left\": {\"news\": {}}, \"op\": \"gt\", \"right\": {\"value\": 0}} fires once per item", "properties": m{"news": m{"type": "object", "properties": m{"contains": m{"type": "string", "description": "only headlines containing this text"}}}}},
			{"type": "object", "required": []string{"field"}, "additionalProperties": false, "properties": m{"field": m{"type": "string", "description": "<endpoint>.<path>, e.g. statistics.valuations_metrics.trailing_pe or earnings.earnings.0.surprise_prc; a number is an array index; a missing path makes the comparison false"}}},
		}},
		"Alert": m{"type": "object", "properties": m{"alert_id": m{"type": "string"}, "rule_id": m{"type": "string"}, "symbol": m{"type": "string"},
			"triggered_at": m{"type": "string", "format": "date-time", "description": "Time of the tick or candle that fired the rule"},
			"detected_at":  m{"type": "string", "format": "date-time"}, "values": m{"type": "object", "additionalProperties": m{"type": "number"}}}},
		"Backtest": m{"type": "object", "properties": m{"alerts": m{"type": "array", "items": m{"type": "object", "properties": m{"symbol": m{"type": "string"}, "triggered_at": m{"type": "string", "format": "date"}, "values": m{"type": "object"}}}}, "days": m{"type": "integer"}, "errors": m{"type": "array", "items": m{"type": "string"}}}},
		"Ticks": m{"type": "object", "required": []string{"ticks"}, "properties": m{"ticks": m{"type": "array", "items": m{"type": "object", "required": []string{"symbol", "price", "timestamp"},
			"properties": m{"symbol": m{"type": "string", "pattern": "^EVAL:"}, "price": m{"type": "number"}, "timestamp": m{"type": "string", "format": "date-time"}}}}}},
	}
}

func joinKinds() string { return join(rule.OperandKinds()) }

func join(xs []string) string {
	out := ""
	for i, x := range xs {
		if i > 0 {
			out += ", "
		}
		out += x
	}
	return out
}
