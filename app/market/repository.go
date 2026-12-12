package market

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"tripwire/app/alert"
	"tripwire/app/rule"
)

// Repository stores the engine's own data: eval ticks and rule states for live symbols.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// StateRow is a rule's state for one symbol, to save.
type StateRow struct {
	RuleID string
	Symbol string
	State  rule.State
}

// savedState is what survives a restart for a live symbol: whether the condition was true and how
// many times the rule fired. Previous values are not kept: after a restart a crossing needs a
// fresh previous tick, so a stale value can never fake one.
type savedState struct {
	Active bool  `json:"active"`
	Fires  int64 `json:"fires"`
}

// Commit saves, in one transaction, the eval ticks (returning the last seq), the alerts and the states.
func (r *Repository) Commit(ctx context.Context, ticks []Tick, alerts []alert.Alert, states []StateRow) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var last int64
	for _, t := range ticks {
		res, err := tx.ExecContext(ctx, `INSERT INTO eval_ticks (symbol, price, ts) VALUES (?, ?, ?)`, t.Symbol, t.Price, t.Time.UnixMicro())
		if err != nil {
			return 0, err
		}
		if last, err = res.LastInsertId(); err != nil {
			return 0, err
		}
	}
	if err := alert.Insert(ctx, tx, alerts); err != nil {
		return 0, err
	}
	for _, s := range states {
		b, err := json.Marshal(savedState{Active: s.State.Active, Fires: s.State.Fires})
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rule_state (rule_id, symbol, state) SELECT ?, ?, ?
			WHERE EXISTS (SELECT 1 FROM rules WHERE id = ?)
			ON CONFLICT (rule_id, symbol) DO UPDATE SET state = excluded.state`, s.RuleID, s.Symbol, string(b), s.RuleID); err != nil {
			return 0, err
		}
	}
	return last, tx.Commit()
}

// States loads every saved live state, keyed by rule id and symbol.
func (r *Repository) States(ctx context.Context) (map[string]rule.State, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT rule_id, symbol, state FROM rule_state`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]rule.State{}
	for rows.Next() {
		var id, sym, raw string
		if err := rows.Scan(&id, &sym, &raw); err != nil {
			return nil, err
		}
		var s savedState
		if json.Unmarshal([]byte(raw), &s) == nil {
			out[stateKey(id, sym)] = rule.State{Active: s.Active, Fires: s.Fires}
		}
	}
	return out, rows.Err()
}

// EvalTicks calls fn for every stored eval tick in order.
func (r *Repository) EvalTicks(ctx context.Context, fn func(seq int64, t Tick) error) error {
	rows, err := r.db.QueryContext(ctx, `SELECT seq, symbol, price, ts FROM eval_ticks ORDER BY seq`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seq, ts int64
		var t Tick
		if err := rows.Scan(&seq, &t.Symbol, &t.Price, &ts); err != nil {
			return err
		}
		t.Time = time.UnixMicro(ts).UTC()
		if err := fn(seq, t); err != nil {
			return err
		}
	}
	return rows.Err()
}

func stateKey(ruleID, symbol string) string { return ruleID + "\x00" + symbol }
