package activity

import (
	"errors"
	"fmt"
)

// Match these with errors.Is. Messages name fields, never their values.
var (
	ErrInvalid          = errors.New("activity: invalid")
	ErrForbidden        = errors.New("activity: forbidden")
	ErrNotFound         = errors.New("activity: not found")
	ErrConflict         = errors.New("activity: entry ID already used for a different entry")
	ErrRetryTransaction = errors.New("activity: retry in a new transaction")
)

const (
	badActor   = "the actor needs a type of 1 to 100 characters and an ID of 1 to 191"
	badSubject = "the subject needs a type of 1 to 100 characters and an ID of 1 to 191"
	badEntryID = "the entry ID must be a lowercase UUID"
	badBatchID = "the batch ID must be a lowercase UUID"
	badTime    = "must be in the years 1 to 9999"
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}
