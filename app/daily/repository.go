package daily

import (
	"context"
	"database/sql"
	"encoding/json"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// Repository stores live daily rules' states.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// dayState is a daily rule's state for one symbol: the rule's state and the last candle it saw.
type dayState struct {
	rule.State
	LastDate string `json:"last_date"`
}

// Load returns a daily rule's saved state for a symbol, if any.
func (r *Repository) Load(ctx context.Context, ruleID, symbol string) (*dayState, error) {
	var raw string
	err := r.db.QueryRowContext(ctx, `SELECT state FROM rule_state WHERE rule_id = ? AND symbol = ?`, ruleID, symbol).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st dayState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, nil
	}
	return &st, nil
}

// Save stores the state and its alerts in one transaction.
func (r *Repository) Save(ctx context.Context, ruleID, symbol string, st *dayState, alerts []alert.Alert) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := alert.Insert(ctx, tx, alerts); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rule_state (rule_id, symbol, state) VALUES (?, ?, ?)
		ON CONFLICT (rule_id, symbol) DO UPDATE SET state = excluded.state`, ruleID, symbol, string(b)); err != nil {
		// The rule was deleted meanwhile (foreign key): nothing to save.
		return nil
	}
	return tx.Commit()
}
