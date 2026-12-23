package activity

import (
	"context"
	"slices"
	"time"
)

const (
	defaultPurge = 1_000
	maxPurge     = 10_000
	// purgeGrace leaves room for a daily purge before Doctor complains.
	purgeGrace = 48 * time.Hour
)

// PurgeInput sets the size of one batch.
type PurgeInput struct {
	// Limit is 1 to 10,000, or 0 for 1,000.
	Limit int
}

// PurgeResult describes one batch.
type PurgeResult struct {
	Deleted int
	// More means the batch was full, so call Purge again.
	More bool
}

// Purge deletes one batch of entries that have outlived their retention.
func (s *Service) Purge(ctx context.Context, actor Actor, in PurgeInput) (PurgeResult, error) {
	if in.Limit == 0 {
		in.Limit = defaultPurge
	}
	if in.Limit < 1 || in.Limit > maxPurge {
		return PurgeResult{}, invalid("the purge limit must be 1 to %d", maxPurge)
	}
	if err := s.authorize(ctx, actor, PurgeAction, Target{}); err != nil {
		return PurgeResult{}, err
	}
	deleted, err := s.repo.Purge(ctx, s.expired(s.now(ctx)), in.Limit)
	if err != nil {
		return PurgeResult{}, err
	}
	return PurgeResult{Deleted: deleted, More: deleted == in.Limit}, nil
}

func (s *Service) expired(now time.Time) []Expiry {
	out := make([]Expiry, 0, len(s.catalog.expiring))
	for _, e := range s.catalog.expiring {
		out = append(out, Expiry{Event: e.event, Before: now.Add(-e.keep)})
	}
	return out
}

// Report is what Doctor found.
type Report struct {
	// Problems describes missing or unexpected storage.
	Problems []string
	// UnknownEvents are stored but no longer in the catalog. They are
	// restricted and never purged.
	UnknownEvents []string
	// PurgeOverdue means entries expired more than 48 hours ago.
	PurgeOverdue bool
}

// Healthy ignores UnknownEvents, which can be intended.
func (r Report) Healthy() bool { return len(r.Problems) == 0 && !r.PurgeOverdue }

// Doctor checks the storage without changing it.
func (s *Service) Doctor(ctx context.Context, actor Actor) (Report, error) {
	if err := s.authorize(ctx, actor, DoctorAction, Target{}); err != nil {
		return Report{}, err
	}
	found, err := s.repo.Inspect(ctx)
	if err != nil {
		return Report{}, err
	}
	report := Report{Problems: found.Problems}
	if len(found.Problems) > 0 {
		return report, nil // the storage may not be readable
	}
	report.UnknownEvents = slices.DeleteFunc(found.Events, func(name string) bool {
		_, known := s.catalog.events[name]
		return known
	})
	report.PurgeOverdue, err = s.repo.HasExpired(ctx, s.expired(s.now(ctx).Add(-purgeGrace)))
	return report, err
}
