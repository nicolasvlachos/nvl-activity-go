package activity

import (
	"regexp"
	"slices"
	"time"
)

var (
	eventPattern = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,99}$`)
	fieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,99}$`)
)

// Retention says how long entries are kept. The zero value is not valid, so
// every event states its choice.
type Retention struct {
	keep    time.Duration
	forever bool
}

// Forever keeps entries until they are removed by hand.
func Forever() Retention { return Retention{forever: true} }

// KeepFor lets Purge delete entries this long after they were recorded.
func KeepFor(d time.Duration) Retention { return Retention{keep: d} }

// Event declares what one kind of entry may contain.
type Event struct {
	Name string
	// SubjectTypes lists the allowed subject types.
	SubjectTypes []string
	// NoSubject declares an event about no particular record.
	NoSubject bool
	// AllowSystem lets system actors record the event.
	AllowSystem   bool
	ChangeFields  []string
	ContextFields []string
	// Redact lists change or context fields whose values are never stored.
	Redact    []string
	Retention Retention
	// Restricted entries need ReadRestrictedAction to be read.
	Restricted bool
}

type expiry struct {
	event string
	keep  time.Duration
}

type catalog struct {
	events   map[string]Event
	open     []string // names of events that are not restricted
	expiring []expiry
}

func newCatalog(events []Event) (*catalog, error) {
	if len(events) == 0 {
		return nil, invalid("at least one event is required")
	}
	c := &catalog{events: make(map[string]Event, len(events)), open: []string{}}
	for _, e := range events {
		if err := e.validate(); err != nil {
			return nil, err
		}
		if _, ok := c.events[e.Name]; ok {
			return nil, invalid("event %s is declared twice", e.Name)
		}
		e.SubjectTypes = slices.Clone(e.SubjectTypes)
		e.ChangeFields = slices.Clone(e.ChangeFields)
		e.ContextFields = slices.Clone(e.ContextFields)
		e.Redact = slices.Clone(e.Redact)
		c.events[e.Name] = e
		if !e.Restricted {
			c.open = append(c.open, e.Name)
		}
		if !e.Retention.forever {
			c.expiring = append(c.expiring, expiry{e.Name, e.Retention.keep})
		}
	}
	return c, nil
}

func (e Event) validate() error {
	if !eventPattern.MatchString(e.Name) {
		return invalid("event name %q", e.Name)
	}
	if e.NoSubject == (len(e.SubjectTypes) > 0) {
		return invalid("event %s: set either SubjectTypes or NoSubject", e.Name)
	}
	for _, s := range e.SubjectTypes {
		if !validText(s, maxTypeLength) {
			return invalid("event %s: subject type %q", e.Name, s)
		}
	}
	for _, f := range slices.Concat(e.ChangeFields, e.ContextFields) {
		if !fieldPattern.MatchString(f) {
			return invalid("event %s: field name %q", e.Name, f)
		}
	}
	for _, f := range e.Redact {
		if !slices.Contains(e.ChangeFields, f) && !slices.Contains(e.ContextFields, f) {
			return invalid("event %s: redacted field %q is not declared", e.Name, f)
		}
	}
	if !e.Retention.forever && e.Retention.keep <= 0 {
		return invalid("event %s: set Retention to Forever() or a positive KeepFor", e.Name)
	}
	return nil
}

// restricted also covers stored events that have left the catalog.
func (c *catalog) restricted(name string) bool {
	e, ok := c.events[name]
	return !ok || e.Restricted
}
