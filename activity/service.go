package activity

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"
)

// Action is an operation the authorizer decides on.
type Action string

const (
	RecordAction   Action = "record"
	TimelineAction Action = "timeline"
	ListAction     Action = "list"
	FindAction     Action = "find"
	// ReadRestrictedAction is asked in addition to a read action.
	ReadRestrictedAction Action = "read_restricted"
	PurgeAction          Action = "purge"
	DoctorAction         Action = "doctor"
)

// Target describes what an action applies to. Unused fields are zero.
type Target struct {
	EntryID EntryID
	Event   string
	Subject *Subject
	Filter  *ListFilter
}

// Authorizer decides whether actor may perform action. Return an error
// matching ErrForbidden to deny it. Any other error also stops the operation.
type Authorizer interface {
	Authorize(ctx context.Context, actor Actor, action Action, target Target) error
}

// AuthorizerFunc makes an Authorizer from a function.
type AuthorizerFunc func(context.Context, Actor, Action, Target) error

func (f AuthorizerFunc) Authorize(ctx context.Context, actor Actor, action Action, target Target) error {
	return f(ctx, actor, action, target)
}

// Config sets up a Service. Only Now is optional.
type Config struct {
	Repository Repository
	Authorizer Authorizer
	Events     []Event
	// Now defaults to time.Now.
	Now func(context.Context) time.Time
}

// Service is safe for concurrent use.
type Service struct {
	repo    Repository
	auth    Authorizer
	catalog *catalog
	clock   func(context.Context) time.Time
}

// New checks the configuration and builds a service.
func New(c Config) (*Service, error) {
	if c.Repository == nil || c.Authorizer == nil {
		return nil, invalid("Repository and Authorizer are required")
	}
	events, err := newCatalog(c.Events)
	if err != nil {
		return nil, err
	}
	if c.Now == nil {
		c.Now = func(context.Context) time.Time { return time.Now() }
	}
	return &Service{repo: c.Repository, auth: c.Authorizer, catalog: events, clock: c.Now}, nil
}

func (s *Service) now(ctx context.Context) time.Time { return instant(s.clock(ctx)) }

func (s *Service) authorize(ctx context.Context, actor Actor, action Action, target Target) error {
	if !actor.Valid() {
		return invalid(badActor)
	}
	return s.auth.Authorize(ctx, actor, action, target)
}

// Record stores one entry, in the caller's transaction when the repository
// finds one in ctx. Recording the same ID and content again returns the
// stored entry; different content returns ErrConflict.
func (s *Service) Record(ctx context.Context, actor Actor, in RecordInput) (Entry, error) {
	event, ok := s.catalog.events[in.Event]
	if !ok {
		return Entry{}, invalid("the event is not in the catalog")
	}
	if err := checkInput(event, actor, in); err != nil {
		return Entry{}, err
	}
	var subject *Subject
	if in.Subject != nil {
		copied := *in.Subject
		subject = &copied
	}
	if err := s.authorize(ctx, actor, RecordAction, Target{EntryID: in.ID, Event: in.Event, Subject: subject}); err != nil {
		return Entry{}, err
	}
	changes, values, err := event.prepare(in.Changes, in.Context)
	if err != nil {
		return Entry{}, err
	}
	now := s.now(ctx)
	e := Entry{ID: in.ID, Event: in.Event, Subject: subject, Actor: actor, Changes: changes,
		Context: values, BatchID: in.BatchID, OccurredAt: instant(in.OccurredAt), RecordedAt: now}
	if e.ID == "" {
		e.ID = NewEntryID()
	}
	if in.OccurredAt.IsZero() {
		e.OccurredAt = now
	}
	existing, err := s.repo.Insert(ctx, e)
	if err != nil {
		return Entry{}, err
	}
	if existing == nil {
		return e, nil
	}
	if !sameContent(*existing, e) {
		return Entry{}, ErrConflict
	}
	return *existing, nil
}

// sameContent ignores RecordedAt. Stored values are canonical, so their bytes
// can be compared.
func sameContent(a, b Entry) bool {
	return a.ID == b.ID && a.Event == b.Event && a.Actor == b.Actor && a.BatchID == b.BatchID && a.OccurredAt.Equal(b.OccurredAt) &&
		(a.Subject == nil) == (b.Subject == nil) && (a.Subject == nil || *a.Subject == *b.Subject) &&
		slices.EqualFunc(a.Changes, b.Changes, func(x, y StoredChange) bool {
			return x.Field == y.Field && bytes.Equal(x.Old, y.Old) && bytes.Equal(x.New, y.New)
		}) &&
		maps.EqualFunc(a.Context, b.Context, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
}

func checkInput(event Event, actor Actor, in RecordInput) error {
	switch {
	case !actor.Valid():
		return invalid(badActor)
	case actor.IsSystem() && !event.AllowSystem:
		return invalid("event %s does not allow a system actor", event.Name)
	case event.NoSubject && in.Subject != nil:
		return invalid("event %s takes no subject", event.Name)
	case !event.NoSubject && in.Subject == nil:
		return invalid("event %s needs a subject", event.Name)
	case in.Subject != nil && !in.Subject.Valid():
		return invalid(badSubject)
	case !event.NoSubject && !slices.Contains(event.SubjectTypes, in.Subject.Type):
		return invalid("event %s accepts %s", event.Name, only("subject types", event.SubjectTypes))
	case in.ID != "" && !in.ID.Valid():
		return invalid(badEntryID)
	case in.ID != "" && in.OccurredAt.IsZero():
		return invalid("OccurredAt is required with an entry ID")
	case in.BatchID != "" && !in.BatchID.Valid():
		return invalid(badBatchID)
	case !validTime(in.OccurredAt):
		return invalid("OccurredAt " + badTime)
	}
	return nil
}
