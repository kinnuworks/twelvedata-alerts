package news

import (
	"context"
	"database/sql"
	"encoding/json"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// Repository stores which news items each rule has handled and the news rules' states.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// baselineID marks a rule whose older items on a symbol were recorded without firing.
const baselineID = ""

// Seen returns, per rule, the item ids it has handled on a symbol (baselineID among them once
// the rule has its baseline).
func (r *Repository) Seen(ctx context.Context, symbol string) (map[string]map[string]bool, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT rule_id, item_id FROM news_handled WHERE symbol = ?`, symbol)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]map[string]bool{}
	for rows.Next() {
		var ruleID, id string
		if err := rows.Scan(&ruleID, &id); err != nil {
			return nil, err
		}
		if seen[ruleID] == nil {
			seen[ruleID] = map[string]bool{}
		}
		seen[ruleID][id] = true
	}
	return seen, rows.Err()
}

// Baseline records a rule's older items on a symbol without firing anything.
func (r *Repository) Baseline(ctx context.Context, ruleID, symbol string, ids []string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := markHandled(ctx, tx, []string{ruleID}, symbol, append(ids, baselineID)...); err != nil {
		return err
	}
	return tx.Commit()
}

// markHandled records items as handled by rules; rows of a rule deleted meanwhile are skipped.
func markHandled(ctx context.Context, tx *sql.Tx, ruleIDs []string, symbol string, itemIDs ...string) error {
	for _, ruleID := range ruleIDs {
		for _, id := range itemIDs {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO news_handled (rule_id, symbol, item_id)
				SELECT ?, ?, ? WHERE EXISTS (SELECT 1 FROM rules WHERE id = ?)`, ruleID, symbol, id, ruleID); err != nil {
				return err
			}
		}
	}
	return nil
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

// Handled saves, in one transaction, an item as handled by the rules that checked it, the alerts
// it fired and those rules' states. If the engine dies before this commits, the item is handled
// again with the same firing numbers, so its alerts are stored exactly once.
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
	ruleIDs := make([]string, 0, len(states))
	for id := range states {
		ruleIDs = append(ruleIDs, id)
	}
	if err := markHandled(ctx, tx, ruleIDs, symbol, itemID); err != nil {
		return err
	}
	return tx.Commit()
}
