package rule

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Runner watches the market for rules of one mode. Add must call persist exactly once, at the
// point in its own ordering where the rule starts to see data (the stream engine passes the last
// eval tick it has applied, so a replay after a restart shows the rule the same ticks).
type Runner interface {
	Add(ctx context.Context, r *Rule, persist func(tickSeq int64) error) error
	Remove(ctx context.Context, r *Rule) error
}

// Service creates, lists and deletes rules and hands them to the runner for their mode.
type Service struct {
	repo    *Repository
	runners map[Mode]Runner
	now     func() time.Time
}

// NewService returns the rule service.
func NewService(repo *Repository, runners map[Mode]Runner) *Service {
	return &Service{repo: repo, runners: runners, now: time.Now}
}

// Create validates a spec and starts watching it.
func (s *Service) Create(ctx context.Context, userID string, spec Spec) (*Rule, error) {
	r, err := Compile(spec)
	if err != nil {
		return nil, err
	}
	if n, err := s.repo.Count(ctx, userID); err != nil {
		return nil, err
	} else if n >= MaxUserRules {
		return nil, errAt("user_id", "already has %d rules, the most one trader can keep; delete some first", n)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	r.ID, r.UserID, r.CreatedAt = "r_"+id.String(), userID, s.now().UTC()
	runner, ok := s.runners[r.Mode]
	if !ok {
		return nil, fmt.Errorf("no runner for %s rules", r.Mode)
	}
	err = runner.Add(ctx, r, func(tickSeq int64) error {
		r.TickSeq = tickSeq
		return s.repo.Insert(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// List returns a user's rules.
func (s *Service) List(ctx context.Context, userID string) ([]*Rule, error) {
	return s.repo.List(ctx, userID)
}

// Get returns one rule.
func (s *Service) Get(ctx context.Context, userID, id string) (*Rule, error) {
	return s.repo.Get(ctx, userID, id)
}

// Delete stops watching a rule and removes it; its alerts stay.
func (s *Service) Delete(ctx context.Context, userID, id string) error {
	r, err := s.repo.Get(ctx, userID, id)
	if err != nil {
		return err
	}
	// Stop watching first, so no state is written for a rule that no longer exists.
	if runner, ok := s.runners[r.Mode]; ok {
		if err := runner.Remove(ctx, r); err != nil {
			return err
		}
	}
	return s.repo.Delete(ctx, userID, id)
}

// All returns every stored rule (for startup).
func (s *Service) All(ctx context.Context) ([]*Rule, error) { return s.repo.All(ctx) }
