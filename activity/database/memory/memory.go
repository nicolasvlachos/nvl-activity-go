// Package memory keeps entries in memory, for tests. It has no transactions.
package memory

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

type Repository struct {
	mu      sync.Mutex
	entries map[activity.EntryID]activity.Entry
}

var _ activity.Repository = (*Repository)(nil)

func New() *Repository {
	return &Repository{entries: map[activity.EntryID]activity.Entry{}}
}

func (r *Repository) Insert(ctx context.Context, e activity.Entry) (*activity.Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if old, ok := r.entries[e.ID]; ok {
		old = clone(old)
		return &old, nil
	}
	r.entries[e.ID] = clone(e)
	return nil, nil
}

func (r *Repository) Query(ctx context.Context, q activity.Query) ([]activity.Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var found []activity.Entry
	for _, e := range r.entries {
		if matches(e, q) {
			found = append(found, clone(e))
		}
	}
	slices.SortFunc(found, func(a, b activity.Entry) int { return compare(position(b), position(a)) })
	return found[:min(len(found), q.Limit)], nil
}

func matches(e activity.Entry, q activity.Query) bool {
	return (q.Subject == nil || e.Subject != nil && *e.Subject == *q.Subject) &&
		(q.SubjectType == "" || e.Subject != nil && e.Subject.Type == q.SubjectType) &&
		(q.Events == nil || slices.Contains(q.Events, e.Event)) &&
		(q.Actor == nil || e.Actor == *q.Actor) &&
		(q.BatchID == "" || e.BatchID == q.BatchID) &&
		(q.From.IsZero() || !e.OccurredAt.Before(q.From)) &&
		(q.Until.IsZero() || e.OccurredAt.Before(q.Until)) &&
		(q.After == nil || compare(position(e), *q.After) < 0)
}

func position(e activity.Entry) activity.Position {
	return activity.Position{OccurredAt: e.OccurredAt, ID: e.ID}
}

func compare(a, b activity.Position) int {
	return cmp.Or(a.OccurredAt.Compare(b.OccurredAt), cmp.Compare(a.ID, b.ID))
}

func (r *Repository) Find(ctx context.Context, id activity.EntryID) (activity.Entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return activity.Entry{}, err
	}
	e, ok := r.entries[id]
	if !ok {
		return activity.Entry{}, activity.ErrNotFound
	}
	return clone(e), nil
}

func (r *Repository) Purge(ctx context.Context, expired []activity.Expiry, limit int) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	deleted := 0
	for id, e := range r.entries {
		if deleted < limit && isExpired(e, expired) {
			delete(r.entries, id)
			deleted++
		}
	}
	return deleted, nil
}

func (r *Repository) HasExpired(ctx context.Context, expired []activity.Expiry) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if isExpired(e, expired) {
			return true, ctx.Err()
		}
	}
	return false, ctx.Err()
}

func isExpired(e activity.Entry, expired []activity.Expiry) bool {
	return slices.ContainsFunc(expired, func(x activity.Expiry) bool {
		return x.Event == e.Event && e.RecordedAt.Before(x.Before)
	})
}

func (r *Repository) Inspect(ctx context.Context) (activity.Inspection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := map[string]bool{}
	for _, e := range r.entries {
		names[e.Event] = true
	}
	return activity.Inspection{Events: slices.Sorted(maps.Keys(names))}, ctx.Err()
}

// clone keeps callers from changing stored entries.
func clone(e activity.Entry) activity.Entry {
	if e.Subject != nil {
		s := *e.Subject
		e.Subject = &s
	}
	e.Changes = slices.Clone(e.Changes)
	for i, c := range e.Changes {
		e.Changes[i].Old, e.Changes[i].New = slices.Clone(c.Old), slices.Clone(c.New)
	}
	e.Context = maps.Clone(e.Context)
	for k, v := range e.Context {
		e.Context[k] = slices.Clone(v)
	}
	return e
}
