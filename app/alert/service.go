package alert

import (
	"context"
	"time"
)

// MaxList caps one page of alerts.
const MaxList = 10000

// Service serves alerts.
type Service struct{ repo *Repository }

// NewService returns the alert service.
func NewService(repo *Repository) *Service { return &Service{repo: repo} }

// List returns a user's alerts detected at or after since, oldest first.
func (s *Service) List(ctx context.Context, userID string, since time.Time, limit int) ([]Alert, error) {
	if limit <= 0 || limit > MaxList {
		limit = MaxList
	}
	return s.repo.List(ctx, userID, since, limit)
}
