package activity

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func validEvent() Event {
	return Event{
		Name: "order.updated", SubjectTypes: []string{"order"},
		ChangeFields: []string{"status", "note"}, ContextFields: []string{"reason"},
		Redact: []string{"note"}, Retention: KeepFor(time.Hour),
	}
}

func TestCatalogRejectsBadEvents(t *testing.T) {
	for name, change := range map[string]func(*Event){
		"empty name":           func(e *Event) { e.Name = "" },
		"uppercase name":       func(e *Event) { e.Name = "Order" },
		"long name":            func(e *Event) { e.Name = strings.Repeat("a", 101) },
		"no subject rule":      func(e *Event) { e.SubjectTypes = nil },
		"both subject rules":   func(e *Event) { e.NoSubject = true },
		"empty subject type":   func(e *Event) { e.SubjectTypes = []string{""} },
		"bad field name":       func(e *Event) { e.ChangeFields = []string{"a b"} },
		"undeclared redaction": func(e *Event) { e.Redact = []string{"other"} },
		"no retention":         func(e *Event) { e.Retention = Retention{} },
		"negative retention":   func(e *Event) { e.Retention = KeepFor(-time.Hour) },
	} {
		e := validEvent()
		change(&e)
		if _, err := newCatalog([]Event{e}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := newCatalog(nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty catalog: got %v", err)
	}
	if _, err := newCatalog([]Event{validEvent(), validEvent()}); !errors.Is(err, ErrInvalid) {
		t.Errorf("duplicate event: got %v", err)
	}
}

func TestCatalogIsFixedAfterConstruction(t *testing.T) {
	open, secret := validEvent(), validEvent()
	secret.Name, secret.Restricted, secret.Retention = "order.flagged", true, Forever()
	c, err := newCatalog([]Event{open, secret})
	if err != nil {
		t.Fatal(err)
	}
	open.ChangeFields[0] = "changed"
	if got := c.events["order.updated"].ChangeFields[0]; got != "status" {
		t.Errorf("the catalog shares the caller's slice: %q", got)
	}
	if c.restricted("order.updated") || !c.restricted("order.flagged") || !c.restricted("order.removed") {
		t.Error("only declared, unrestricted events are open")
	}
	if len(c.open) != 1 || len(c.expiring) != 1 || c.expiring[0].event != "order.updated" {
		t.Errorf("open %v, expiring %v", c.open, c.expiring)
	}
}
