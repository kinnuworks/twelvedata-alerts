package rule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// ErrNotFound means no such rule for this user.
var ErrNotFound = errors.New("rule not found")

// Repository stores rules.
type Repository struct{ db *sql.DB }

// NewRepository returns a repository on db.
func NewRepository(db *sql.DB) *Repository { return &Repository{db: db} }

// Insert saves a new rule.
func (r *Repository) Insert(ctx context.Context, x *Rule) error {
	syms, err := json.Marshal(x.Symbols)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO rules (id, user_id, name, symbols, condition, mode, created_at, tick_seq)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, x.ID, x.UserID, x.Name, string(syms), string(x.Condition), string(x.Mode), x.CreatedAt.UnixMicro(), x.TickSeq)
	return err
}

// Delete removes a user's rule (its alerts stay).
func (r *Repository) Delete(ctx context.Context, userID, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM rules WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Get returns one of a user's rules.
func (r *Repository) Get(ctx context.Context, userID, id string) (*Rule, error) {
	rules, err := r.query(ctx, `WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, ErrNotFound
	}
	return rules[0], nil
}

// List returns a user's rules, oldest first.
func (r *Repository) List(ctx context.Context, userID string) ([]*Rule, error) {
	return r.query(ctx, `WHERE user_id = ? ORDER BY created_at, id`, userID)
}

// All returns every rule, oldest first.
func (r *Repository) All(ctx context.Context) ([]*Rule, error) {
	return r.query(ctx, `ORDER BY created_at, id`)
}

func (r *Repository) query(ctx context.Context, where string, args ...any) ([]*Rule, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, user_id, name, symbols, condition, mode, created_at, tick_seq FROM rules `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Rule{}
	for rows.Next() {
		x := &Rule{}
		var syms, cond, mode string
		var created int64
		if err := rows.Scan(&x.ID, &x.UserID, &x.Name, &syms, &cond, &mode, &created, &x.TickSeq); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(syms), &x.Symbols); err != nil {
			return nil, err
		}
		x.Condition, x.Mode, x.CreatedAt = json.RawMessage(cond), Mode(mode), time.UnixMicro(created).UTC()
		if err := x.Restore(); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Count returns how many rules a user has.
func (r *Repository) Count(ctx context.Context, userID string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM rules WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}
