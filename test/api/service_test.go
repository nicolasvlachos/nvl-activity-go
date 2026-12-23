package activity_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

var (
	now   = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	alice = activity.Actor{Type: "user", ID: "alice"}
	order = activity.Subject{Type: "order", ID: "1"}
	down  = errors.New("policy store is down")
)

// policy denies or fails the actions it lists and allows the rest.
type policy map[activity.Action]error

func (p policy) Authorize(_ context.Context, _ activity.Actor, a activity.Action, _ activity.Target) error {
	return p[a]
}

func events() []activity.Event {
	return []activity.Event{
		{Name: "order.updated", SubjectTypes: []string{"order"}, ChangeFields: []string{"status", "note"},
			ContextFields: []string{"reason"}, Redact: []string{"note"}, Retention: activity.KeepFor(24 * time.Hour)},
		{Name: "order.flagged", SubjectTypes: []string{"order"}, Restricted: true, Retention: activity.Forever()},
		{Name: "app.started", NoSubject: true, AllowSystem: true, Retention: activity.Forever()},
	}
}

func service(t *testing.T, repo activity.Repository, p policy, clock *time.Time) *activity.Service {
	t.Helper()
	s, err := activity.New(activity.Config{Repository: repo, Authorizer: p, Events: events(),
		Now: func(context.Context) time.Time { return *clock }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewNeedsItsParts(t *testing.T) {
	for name, c := range map[string]activity.Config{
		"repository": {Authorizer: policy{}, Events: events()},
		"authorizer": {Repository: memory.New(), Events: events()},
		"events":     {Repository: memory.New(), Authorizer: policy{}},
	} {
		if _, err := activity.New(c); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("without %s: got %v", name, err)
		}
	}
}

func TestRecord(t *testing.T) {
	clock := now.Add(1500 * time.Nanosecond)
	repo := memory.New()
	s := service(t, repo, policy{}, &clock)
	e, err := s.Record(t.Context(), alice, activity.RecordInput{Event: "order.updated", Subject: &order,
		Changes: []activity.Change{{Field: "note", Old: "hunter2", New: "hunter3"}, {Field: "status", New: "paid"}},
		Context: map[string]any{"reason": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if !e.ID.Valid() || !e.OccurredAt.Equal(now.Add(time.Microsecond)) || e.OccurredAt != e.RecordedAt {
		t.Errorf("defaults: %+v", e)
	}
	stored, err := repo.Find(t.Context(), e.ID)
	if err != nil || !reflect.DeepEqual(stored, e) {
		t.Errorf("stored %+v, %v; want %+v", stored, err, e)
	}
	if string(e.Changes[0].Old) != `"[redacted]"` || string(e.Changes[1].New) != `"paid"` || string(e.Context["reason"]) != `"ok"` {
		t.Errorf("content: %+v", e)
	}
	if _, err := s.Record(t.Context(), activity.System("boot"), activity.RecordInput{Event: "app.started"}); err != nil {
		t.Errorf("system event: %v", err)
	}
}

func TestRecordRejects(t *testing.T) {
	clock := now
	repo := memory.New()
	s := service(t, repo, policy{}, &clock)
	for name, change := range map[string]func(*activity.Actor, *activity.RecordInput){
		"unknown event": func(_ *activity.Actor, in *activity.RecordInput) { in.Event = "hunter2" },
		"no actor":      func(a *activity.Actor, _ *activity.RecordInput) { *a = activity.Actor{} },
		"system actor":  func(a *activity.Actor, _ *activity.RecordInput) { *a = activity.System("x") },
		"no subject":    func(_ *activity.Actor, in *activity.RecordInput) { in.Subject = nil },
		"wrong subject type": func(_ *activity.Actor, in *activity.RecordInput) {
			in.Subject = &activity.Subject{Type: "hunter2", ID: "1"}
		},
		"unwanted subject": func(_ *activity.Actor, in *activity.RecordInput) { in.Event = "app.started" },
		"bad ID":           func(_ *activity.Actor, in *activity.RecordInput) { in.ID = "hunter2" },
		"ID without time":  func(_ *activity.Actor, in *activity.RecordInput) { in.ID = activity.NewEntryID() },
		"bad batch":        func(_ *activity.Actor, in *activity.RecordInput) { in.BatchID = "hunter2" },
		"bad time": func(_ *activity.Actor, in *activity.RecordInput) {
			in.OccurredAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		},
		"undeclared field": func(_ *activity.Actor, in *activity.RecordInput) { in.Context = map[string]any{"hunter2": 1} },
	} {
		actor, in := alice, activity.RecordInput{Event: "order.updated", Subject: &order}
		change(&actor, &in)
		_, err := s.Record(t.Context(), actor, in)
		if !errors.Is(err, activity.ErrInvalid) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if got, _ := repo.Query(t.Context(), activity.Query{Limit: 1}); len(got) != 0 {
		t.Errorf("rejected input was stored: %+v", got)
	}
}

func TestRecordRetries(t *testing.T) {
	clock := now
	s := service(t, memory.New(), policy{}, &clock)
	in := activity.RecordInput{ID: activity.NewEntryID(), Event: "order.updated", Subject: &order, OccurredAt: now,
		Changes: []activity.Change{{Field: "status", New: "paid"}, {Field: "note", New: "first"}}}
	first, err := s.Record(t.Context(), alice, in)
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	slices.Reverse(in.Changes)
	in.Changes[0].New = "second" // redacted, so it cannot be told apart
	if again, err := s.Record(t.Context(), alice, in); err != nil || !reflect.DeepEqual(again, first) {
		t.Errorf("a retry returned %+v, %v", again, err)
	}
	in.Changes[1].New = "refunded"
	if _, err := s.Record(t.Context(), alice, in); !errors.Is(err, activity.ErrConflict) {
		t.Errorf("different content returned %v", err)
	}
}
