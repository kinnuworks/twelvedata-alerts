// Package alert stores alerts and serves them to traders.
package alert

import (
	"encoding/json"
	"time"
)

// Alert is one firing of one rule for one symbol.
type Alert struct {
	ID          string
	UserID      string
	RuleID      string
	Symbol      string
	Seq         int64 // the rule's n-th firing for this symbol; with rule and symbol it makes a firing unique
	TriggeredAt time.Time
	DetectedAt  time.Time
	DateOnly    bool // daily alerts: triggered_at is a candle date
	Values      map[string]float64
}

// TimeLayout is RFC 3339 in UTC with milliseconds.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// MarshalJSON writes the shape the API documents.
func (a Alert) MarshalJSON() ([]byte, error) {
	vals := a.Values
	if vals == nil {
		vals = map[string]float64{}
	}
	return json.Marshal(struct {
		AlertID     string             `json:"alert_id"`
		RuleID      string             `json:"rule_id"`
		Symbol      string             `json:"symbol"`
		TriggeredAt string             `json:"triggered_at"`
		DetectedAt  string             `json:"detected_at"`
		Values      map[string]float64 `json:"values"`
	}{a.ID, a.RuleID, a.Symbol, a.TriggeredAt.UTC().Format(TimeLayout), a.DetectedAt.UTC().Format(TimeLayout), vals})
}
