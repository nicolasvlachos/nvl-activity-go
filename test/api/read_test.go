package activity_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

func record(t *testing.T, s *activity.Service, event string, subject *activity.Subject) activity.EntryID {
	t.Helper()
	e, err := s.Record(t.Context(), alice, activity.RecordInput{Event: event, Subject: subject})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func names(p activity.Page) []string {
	out := []string{}
	for _, e := range p.Entries {
		out = append(out, e.Event)
	}
	return out
}

func TestPages(t *testing.T) {
	clock := now
	s := service(t, memory.New(), policy{}, &clock)
	want := []activity.EntryID{}
	for range 5 {
		clock = clock.Add(time.Second)
		want = append([]activity.EntryID{record(t, s, "order.updated", &order)}, want...)
	}
	record(t, s, "order.updated", &activity.Subject{Type: "order", ID: "2"})
	got, in := []activity.EntryID{}, activity.PageInput{Limit: 2}
	for pages := 1; ; pages++ {
		p, err := s.Timeline(t.Context(), alice, order, in)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range p.Entries {
			got = append(got, e.ID)
		}
		if in.Cursor = p.Next; p.Next == "" {
			if pages != 3 {
				t.Errorf("read %d pages, want 3", pages)
			}
			break
		}
		if _, err := s.List(t.Context(), alice, activity.ListFilter{}, in); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("a timeline cursor worked for List: %v", err)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if p, err := s.Timeline(t.Context(), alice, order, activity.PageInput{Limit: 5}); err != nil || p.Next != "" {
		t.Errorf("an exactly full last page has a next cursor: %v", err)
	}
	for range 50 {
		record(t, s, "order.updated", &order)
	}
	if p, err := s.Timeline(t.Context(), alice, order, activity.PageInput{}); err != nil || len(p.Entries) != 50 || p.Next == "" {
		t.Errorf("a page has %d entries by default, %v; want 50", len(p.Entries), err)
	}
	if p, err := s.Timeline(t.Context(), alice, order, activity.PageInput{Limit: 100}); err != nil || len(p.Entries) != 55 {
		t.Errorf("a page of 100 has %d entries, %v; want all 55", len(p.Entries), err)
	}
	for _, limit := range []int{-1, 101} {
		if _, err := s.Timeline(t.Context(), alice, order, activity.PageInput{Limit: limit}); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("limit %d: %v", limit, err)
		}
	}
}

func TestRestrictedEntries(t *testing.T) {
	clock := now
	repo := memory.New()
	all := service(t, repo, policy{}, &clock)
	record(t, all, "order.updated", &order)
	secret := record(t, all, "order.flagged", &order)
	// An event that has left the catalog.
	if _, err := repo.Insert(t.Context(), activity.Entry{ID: activity.NewEntryID(), Event: "order.retired",
		Subject: &order, Actor: alice, OccurredAt: now, RecordedAt: now}); err != nil {
		t.Fatal(err)
	}
	some := service(t, repo, policy{activity.ReadRestrictedAction: activity.ErrForbidden}, &clock)
	broken := service(t, repo, policy{activity.ReadRestrictedAction: down}, &clock)

	for _, read := range []func(*activity.Service) (activity.Page, error){
		func(s *activity.Service) (activity.Page, error) {
			return s.Timeline(t.Context(), alice, order, activity.PageInput{Limit: 1})
		},
		func(s *activity.Service) (activity.Page, error) {
			return s.List(t.Context(), alice, activity.ListFilter{}, activity.PageInput{Limit: 1})
		},
	} {
		if p, err := read(all); err != nil || p.Next == "" {
			t.Errorf("full access: %v, %v", names(p), err)
		}
		if p, err := read(some); err != nil || !slices.Equal(names(p), []string{"order.updated"}) || p.Next != "" {
			t.Errorf("limited access: %v, next %q, %v", names(p), p.Next, err)
		}
		if _, err := read(broken); !errors.Is(err, down) {
			t.Errorf("a failing policy returned %v", err)
		}
	}
	p, err := some.List(t.Context(), alice, activity.ListFilter{Events: []string{"order.flagged", "order.retired"}}, activity.PageInput{})
	if err != nil || len(p.Entries) != 0 || p.Entries == nil {
		t.Errorf("asking for restricted events: %v, %v", names(p), err)
	}
	if _, err := all.Find(t.Context(), alice, secret); err != nil {
		t.Errorf("find with access: %v", err)
	}
	if _, err := some.Find(t.Context(), alice, secret); !errors.Is(err, activity.ErrNotFound) {
		t.Errorf("find without access: %v", err)
	}
	if _, err := broken.Find(t.Context(), alice, secret); !errors.Is(err, down) {
		t.Errorf("find with a failing policy: %v", err)
	}
	if _, err := all.Find(t.Context(), alice, activity.NewEntryID()); !errors.Is(err, activity.ErrNotFound) {
		t.Errorf("find an unknown ID: %v", err)
	}
}

// Entries are stored to the microsecond, but a bound can be finer.
func TestListBoundsFinerThanStoredTimes(t *testing.T) {
	clock := now
	s := service(t, memory.New(), policy{}, &clock)
	record(t, s, "order.flagged", &order)
	at := now.UTC().Truncate(time.Microsecond)
	for name, c := range map[string]struct {
		f    activity.ListFilter
		want int
	}{
		"until just after": {activity.ListFilter{Until: at.Add(1)}, 1}, "from just after": {activity.ListFilter{From: at.Add(1)}, 0},
		"around it":   {activity.ListFilter{From: at.Add(-1), Until: at.Add(1)}, 1},
		"between two": {activity.ListFilter{From: at.Add(1), Until: at.Add(2)}, 0},
	} {
		page, err := s.List(t.Context(), alice, c.f, activity.PageInput{})
		if err != nil || len(page.Entries) != c.want {
			t.Errorf("%s: %d entries, %v; want %d", name, len(page.Entries), err, c.want)
		}
	}
}

func TestListRejectsBadFilters(t *testing.T) {
	clock := now
	s := service(t, memory.New(), policy{}, &clock)
	for name, f := range map[string]activity.ListFilter{
		"event":        {Events: []string{"NOT VALID"}},
		"many events":  {Events: slices.Repeat([]string{"a"}, 101)},
		"subject type": {SubjectType: "\x00"},
		"actor":        {Actor: &activity.Actor{}},
		"batch":        {BatchID: "x"},
		"empty range":  {From: now, Until: now},
		"far future":   {Until: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		if _, err := s.List(t.Context(), alice, f, activity.PageInput{}); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := s.List(t.Context(), alice, activity.ListFilter{Events: slices.Repeat([]string{"order.updated"}, 100)}, activity.PageInput{}); err != nil {
		t.Errorf("100 event names are allowed: %v", err)
	}
	if _, err := s.Timeline(t.Context(), alice, activity.Subject{}, activity.PageInput{}); !errors.Is(err, activity.ErrInvalid) {
		t.Errorf("empty subject: %v", err)
	}
}
