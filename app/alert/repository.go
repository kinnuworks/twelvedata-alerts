package alert

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"time"
)

// Repository reads and writes alerts.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// Execer is a *sql.DB or *sql.Tx.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// blocked counts firings that were already stored and so were not stored again.
var blocked atomic.Int64

// DuplicatesBlocked is how many repeated firings Insert has refused since start.
func DuplicatesBlocked() int64 { return blocked.Load() }

// Insert saves alerts in the caller's transaction. A firing already saved (same rule, symbol and
// sequence) is skipped, so a firing is stored exactly once whatever happens around it.
func Insert(ctx context.Context, ex Execer, alerts []Alert) error {
	for _, a := range alerts {
		vals, err := json.Marshal(a.Values)
		if err != nil {
			return err
		}
		dateOnly := 0
		if a.DateOnly {
			dateOnly = 1
		}
		res, err := ex.ExecContext(ctx, `INSERT OR IGNORE INTO alerts
			(id, user_id, rule_id, symbol, event_key, triggered_at, detected_at, vals) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			a.ID, a.UserID, a.RuleID, a.Symbol, eventKey(a.Seq, dateOnly), a.TriggeredAt.UnixMicro(), a.DetectedAt.UnixMicro(), string(vals))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			blocked.Add(1)
		}
	}
	return nil
}

func eventKey(seq int64, dateOnly int) string {
	b, _ := json.Marshal([]int64{seq, int64(dateOnly)})
	return string(b)
}

// List returns a user's alerts detected at or after since, oldest first.
func (r *Repository) List(ctx context.Context, userID string, since time.Time, limit int) ([]Alert, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, rule_id, symbol, event_key, triggered_at, detected_at, vals FROM alerts
		WHERE user_id = ? AND detected_at >= ? ORDER BY detected_at, id LIMIT ?`, userID, since.UnixMicro(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		var key, vals string
		var trig, det int64
		if err := rows.Scan(&a.ID, &a.RuleID, &a.Symbol, &key, &trig, &det, &vals); err != nil {
			return nil, err
		}
		var k []int64
		if json.Unmarshal([]byte(key), &k) == nil && len(k) == 2 {
			a.Seq, a.DateOnly = k[0], k[1] == 1
		}
		a.UserID = userID
		a.TriggeredAt, a.DetectedAt = time.UnixMicro(trig).UTC(), time.UnixMicro(det).UTC()
		if err := json.Unmarshal([]byte(vals), &a.Values); err != nil {
			a.Values = map[string]any{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Count returns how many alerts are stored.
func (r *Repository) Count(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alerts`).Scan(&n)
	return n, err
}
