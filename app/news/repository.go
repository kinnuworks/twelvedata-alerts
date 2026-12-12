package news

import (
	"context"
	"database/sql"
	"encoding/json"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// Repository stores which news items the engine has seen and the news rules' states.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// baselineID marks a symbol whose existing items were recorded without firing.
const baselineID = ""

// Seen returns the item ids recorded for a symbol, and whether the symbol has a baseline.
func (r *Repository) Seen(ctx context.Context, symbol string) (map[string]bool, bool, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT item_id FROM news_seen WHERE symbol = ?`, symbol)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	seen, base := map[string]bool{}, false
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		if id == baselineID {
			base = true
		}
		seen[id] = true
	}
	return seen, base, rows.Err()
}

// Baseline records a symbol's current items without firing anything.
func (r *Repository) Baseline(ctx context.Context, symbol string, ids []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range append(ids, baselineID) {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO news_seen (symbol, item_id) VALUES (?, ?)`, symbol, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// State loads a news rule's state for a symbol.
func (r *Repository) State(ctx context.Context, ruleID, symbol string) (rule.State, error) {
	var raw string
	err := r.db.QueryRowContext(ctx, `SELECT state FROM rule_state WHERE rule_id = ? AND symbol = ?`, ruleID, symbol).Scan(&raw)
	if err == sql.ErrNoRows {
		return rule.State{}, nil
	}
	if err != nil {
		return rule.State{}, err
	}
	var st rule.State
	_ = json.Unmarshal([]byte(raw), &st)
	return st, nil
}

// Handled saves, in one transaction, an item as seen, the alerts it fired and the rules' states.
// If the engine dies before this commits, the item is handled again with the same firing numbers,
// so its alerts are stored exactly once.
func (r *Repository) Handled(ctx context.Context, symbol, itemID string, alerts []alert.Alert, states map[string]rule.State) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := alert.Insert(ctx, tx, alerts); err != nil {
		return err
	}
	for ruleID, st := range states {
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_state (rule_id, symbol, state) SELECT ?, ?, ?
			WHERE EXISTS (SELECT 1 FROM rules WHERE id = ?)
			ON CONFLICT (rule_id, symbol) DO UPDATE SET state = excluded.state`, ruleID, symbol, string(b), ruleID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO news_seen (symbol, item_id) VALUES (?, ?)`, symbol, itemID); err != nil {
		return err
	}
	return tx.Commit()
}
