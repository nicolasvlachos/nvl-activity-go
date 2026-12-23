package activity

import (
	"context"
	"errors"
	"slices"
	"time"
)

const (
	defaultPage = 50
	maxPage     = 100
	maxEvents   = 100
)

// Timeline returns a subject's entries, newest first.
func (s *Service) Timeline(ctx context.Context, actor Actor, subject Subject, page PageInput) (Page, error) {
	if !subject.Valid() {
		return Page{}, invalid(badSubject)
	}
	target := Target{Subject: &subject}
	if err := s.authorize(ctx, actor, TimelineAction, target); err != nil {
		return Page{}, err
	}
	return s.read(ctx, actor, target, Query{Subject: &subject}, page, filterKey(&subject, ListFilter{}))
}

// List returns entries across subjects, newest first.
func (s *Service) List(ctx context.Context, actor Actor, f ListFilter, page PageInput) (Page, error) {
	if err := f.validate(); err != nil {
		return Page{}, err
	}
	f.From, f.Until = roundUp(f.From), roundUp(f.Until)
	target := Target{Filter: &f}
	if err := s.authorize(ctx, actor, ListAction, target); err != nil {
		return Page{}, err
	}
	q := Query{SubjectType: f.SubjectType, Actor: f.Actor, BatchID: f.BatchID, From: f.From, Until: f.Until}
	if len(f.Events) > 0 {
		q.Events = f.Events
	}
	return s.read(ctx, actor, target, q, page, filterKey(nil, f))
}

// roundUp moves a bound to the next whole microsecond. Stored times have no
// finer part, so this selects the same entries and databases need not round.
func roundUp(t time.Time) time.Time {
	if whole := instant(t); whole.Before(t) {
		return whole.Add(time.Microsecond)
	}
	return t
}

func (f ListFilter) validate() error {
	switch {
	case len(f.Events) > maxEvents || slices.ContainsFunc(f.Events, func(e string) bool { return !eventPattern.MatchString(e) }):
		return invalid("the filter takes up to %d event names", maxEvents)
	case f.SubjectType != "" && !validText(f.SubjectType, maxTypeLength):
		return invalid("the filter's subject type needs 1 to 100 characters")
	case f.Actor != nil && !f.Actor.Valid():
		return invalid(badActor)
	case f.BatchID != "" && !f.BatchID.Valid():
		return invalid(badBatchID)
	case !validTime(f.From) || !validTime(f.Until):
		return invalid("the filter's times " + badTime)
	case !f.From.IsZero() && !f.Until.IsZero() && !f.From.Before(f.Until):
		return invalid("the filter's From must be before Until")
	}
	return nil
}

func (s *Service) read(ctx context.Context, actor Actor, target Target, q Query, page PageInput, key [16]byte) (Page, error) {
	if page.Limit == 0 {
		page.Limit = defaultPage
	}
	if page.Limit < 1 || page.Limit > maxPage {
		return Page{}, invalid("the page limit must be 1 to %d", maxPage)
	}
	if page.Cursor != "" {
		after, err := decodeCursor(page.Cursor, key)
		if err != nil {
			return Page{}, err
		}
		q.After = &after
	}
	err := s.auth.Authorize(ctx, actor, ReadRestrictedAction, target)
	switch {
	case errors.Is(err, ErrForbidden):
		q.Events = s.openOnly(q.Events)
		if len(q.Events) == 0 {
			return Page{Entries: []Entry{}}, nil
		}
	case err != nil:
		return Page{}, err
	}
	q.Limit = page.Limit + 1 // one more shows whether another page follows
	entries, err := s.repo.Query(ctx, q)
	if err != nil {
		return Page{}, err
	}
	if len(entries) <= page.Limit {
		return Page{Entries: append([]Entry{}, entries...)}, nil
	}
	entries = entries[:page.Limit]
	last := entries[len(entries)-1]
	return Page{Entries: entries, Next: encodeCursor(Position{last.OccurredAt, last.ID}, key)}, nil
}

func (s *Service) openOnly(wanted []string) []string {
	if wanted == nil {
		return s.catalog.open
	}
	return slices.DeleteFunc(slices.Clone(wanted), s.catalog.restricted)
}

// Find returns one entry. An entry the actor may not read is ErrNotFound.
func (s *Service) Find(ctx context.Context, actor Actor, id EntryID) (Entry, error) {
	if !actor.Valid() {
		return Entry{}, invalid(badActor)
	}
	if !id.Valid() {
		return Entry{}, invalid(badEntryID)
	}
	e, err := s.repo.Find(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	actions := []Action{FindAction}
	if s.catalog.restricted(e.Event) {
		actions = append(actions, ReadRestrictedAction)
	}
	for _, action := range actions {
		err := s.auth.Authorize(ctx, actor, action, Target{EntryID: id, Event: e.Event, Subject: e.Subject})
		if errors.Is(err, ErrForbidden) {
			return Entry{}, ErrNotFound
		}
		if err != nil {
			return Entry{}, err
		}
	}
	return e, nil
}
