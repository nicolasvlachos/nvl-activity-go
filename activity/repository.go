package activity

import (
	"context"
	"time"
)

// Query selects entries, newest first. The service has already validated it.
type Query struct {
	Subject     *Subject
	SubjectType string
	// Events is nil for every event. The service never passes an empty list.
	Events      []string
	Actor       *Actor
	BatchID     BatchID
	From, Until time.Time
	// After continues behind a position, towards older entries.
	After *Position
	Limit int
}

// Expiry matches entries of Event recorded before Before.
type Expiry struct {
	Event  string
	Before time.Time
}

// Inspection is what a repository knows about its own storage.
type Inspection struct {
	// Problems describes missing or unexpected storage.
	Problems []string
	// Events lists the distinct stored event names. It is nil when Problems
	// prevent reading them.
	Events []string
}

// Repository stores entries. It has no way to change one.
type Repository interface {
	// Insert stores e and returns nil, or returns the entry already stored
	// under e.ID. It joins the caller's transaction, and returns
	// ErrRetryTransaction when that transaction cannot see the existing entry.
	Insert(ctx context.Context, e Entry) (*Entry, error)
	Query(ctx context.Context, q Query) ([]Entry, error)
	// Find returns ErrNotFound for an unknown ID.
	Find(ctx context.Context, id EntryID) (Entry, error)
	// Purge deletes at most limit matching entries and returns how many.
	Purge(ctx context.Context, expired []Expiry, limit int) (int, error)
	// HasExpired reports whether any entry matches.
	HasExpired(ctx context.Context, expired []Expiry) (bool, error)
	Inspect(ctx context.Context) (Inspection, error)
}
