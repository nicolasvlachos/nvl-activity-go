// Package databasetest checks that a repository behaves as the service expects.
package databasetest

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

var start = time.Date(2026, 12, 22, 10, 0, 0, 123456000, time.UTC)

// Run calls open for a new, empty repository in every subtest.
func Run(t *testing.T, open func(*testing.T) activity.Repository) {
	t.Run("insert", func(t *testing.T) { insert(t, open(t)) })
	t.Run("order", func(t *testing.T) { order(t, open(t)) })
	t.Run("types", func(t *testing.T) { types(t, open(t)) })
	t.Run("filters", func(t *testing.T) { filters(t, open(t)) })
	t.Run("purge", func(t *testing.T) { purge(t, open(t)) })
}

func entry(n int, change func(*activity.Entry)) activity.Entry {
	e := activity.Entry{
		ID:    activity.EntryID(fmt.Sprintf("00000000-0000-4000-8000-%012x", n)),
		Event: "order.updated", Subject: &activity.Subject{Type: "order", ID: "1"},
		Actor:      activity.Actor{Type: "user", ID: "1"},
		Changes:    []activity.StoredChange{},
		Context:    map[string]json.RawMessage{},
		OccurredAt: start, RecordedAt: start,
	}
	if change != nil {
		change(&e)
	}
	return e
}

func add(t *testing.T, r activity.Repository, entries ...activity.Entry) {
	t.Helper()
	for _, e := range entries {
		if old, err := r.Insert(t.Context(), e); err != nil || old != nil {
			t.Fatalf("insert %s: existing %v, error %v", e.ID, old, err)
		}
	}
}

func insert(t *testing.T, r activity.Repository) {
	full := entry(1, func(e *activity.Entry) {
		e.BatchID = "00000000-0000-4000-9000-000000000001"
		e.RecordedAt = start.Add(time.Second)
		e.Changes = []activity.StoredChange{{Field: "status", Old: json.RawMessage(`null`), New: json.RawMessage(`{"a":[1,2.50],"long":"<я>"}`)}}
		e.Context = map[string]json.RawMessage{"reason": json.RawMessage(`"x"`)}
	})
	numbers, err := activity.Canonical(json.RawMessage(`[1e+21,1.50e1,1.5e-3,-0,-0.0,1.0,0e5,1E2,0.000e2,5e-324,1.7976931348623157e308]`))
	if err != nil {
		t.Fatal(err)
	}
	full.Context["numbers"] = numbers
	bare := entry(2, func(e *activity.Entry) { e.Subject = nil })
	add(t, r, full, bare)
	for _, want := range []activity.Entry{full, bare} {
		got, err := r.Find(t.Context(), want.ID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("found %+v, %v; want %+v", got, err, want)
		}
	}
	other := entry(1, func(e *activity.Entry) { e.Event = "order.created" })
	old, err := r.Insert(t.Context(), other)
	if err != nil || old == nil || !reflect.DeepEqual(*old, full) {
		t.Errorf("a taken ID returned %+v, %v; want the first entry", old, err)
	}
	if _, err := r.Find(t.Context(), entry(3, nil).ID); !errors.Is(err, activity.ErrNotFound) {
		t.Errorf("an unknown ID returned %v", err)
	}
}

func ids(entries []activity.Entry) []int {
	out := []int{}
	for _, e := range entries {
		var n int
		fmt.Sscanf(string(e.ID[24:]), "%x", &n)
		out = append(out, n)
	}
	return out
}

func order(t *testing.T, r activity.Repository) {
	at := func(n int, d time.Duration) activity.Entry {
		return entry(n, func(e *activity.Entry) { e.OccurredAt = start.Add(d) })
	}
	// Entries 2, 3 and 4 share a time; 5 is one microsecond newer.
	add(t, r, at(3, 0), at(1, time.Hour), at(4, 0), at(5, time.Microsecond), at(2, 0), at(6, -time.Hour))
	want := []int{1, 5, 4, 3, 2, 6}
	for limit := 1; limit <= len(want)+1; limit++ {
		got, q := []int{}, activity.Query{Limit: limit}
		for {
			page, err := r.Query(t.Context(), q)
			if err != nil || len(page) > limit {
				t.Fatalf("limit %d: %d entries, %v", limit, len(page), err)
			}
			if len(page) == 0 {
				break
			}
			got = append(got, ids(page)...)
			last := page[len(page)-1]
			q.After = &activity.Position{OccurredAt: last.OccurredAt, ID: last.ID}
		}
		if !slices.Equal(got, want) {
			t.Errorf("limit %d: got %v, want %v", limit, got, want)
		}
	}
}

// types checks that a reference is always a type together with an ID.
func types(t *testing.T, r activity.Repository) {
	uuid := "018f3c1e-0000-7000-8000-000000000001"
	refs := [][2]string{{"order", "1"}, {"invoice", "1"}, {"order", "01"}, {"Order", "1"}, {"order1", "1"}, {"order", "11"}, {"user", uuid},
		{"user", "поръчка/7 %_'"}, {"order.line", "1:2"}}
	for i, x := range refs {
		add(t, r, entry(i+1, func(e *activity.Entry) {
			e.Subject = &activity.Subject{Type: x[0], ID: x[1]}
			e.Actor = activity.Actor{Type: refs[len(refs)-1-i][0], ID: refs[len(refs)-1-i][1]}
		}))
	}
	for i, x := range refs {
		subject, actor := activity.Subject{Type: x[0], ID: x[1]}, activity.Actor{Type: x[0], ID: x[1]}
		about, err := r.Query(t.Context(), activity.Query{Subject: &subject, Limit: 10})
		if err != nil || !slices.Equal(ids(about), []int{i + 1}) {
			t.Errorf("about %v: %v, %v", x, ids(about), err)
		}
		by, err := r.Query(t.Context(), activity.Query{Actor: &actor, Limit: 10})
		if err != nil || !slices.Equal(ids(by), []int{len(refs) - i}) {
			t.Errorf("by %v: %v, %v", x, ids(by), err)
		}
	}
}

func filters(t *testing.T, r activity.Repository) {
	batch := activity.BatchID("00000000-0000-4000-9000-000000000001")
	add(t, r,
		entry(1, nil),
		entry(2, func(e *activity.Entry) { e.Subject = &activity.Subject{Type: "order", ID: "2"} }),
		entry(3, func(e *activity.Entry) { e.Subject = &activity.Subject{Type: "invoice", ID: "1"} }),
		entry(4, func(e *activity.Entry) { e.Subject = nil; e.Event = "app.started" }),
		entry(5, func(e *activity.Entry) { e.Actor = activity.System("1") }),
		entry(6, func(e *activity.Entry) { e.BatchID = batch; e.OccurredAt = start.Add(time.Minute) }),
	)
	system := activity.System("1")
	for _, c := range []struct {
		name string
		q    activity.Query
		want []int
	}{
		{"none", activity.Query{}, []int{6, 5, 4, 3, 2, 1}},
		{"subject", activity.Query{Subject: &activity.Subject{Type: "order", ID: "1"}}, []int{6, 5, 1}},
		{"subject type", activity.Query{SubjectType: "invoice"}, []int{3}},
		{"events", activity.Query{Events: []string{"app.started", "missing"}}, []int{4}},
		{"actor", activity.Query{Actor: &system}, []int{5}},
		{"batch", activity.Query{BatchID: batch}, []int{6}},
		{"from is included", activity.Query{From: start.Add(time.Minute)}, []int{6}},
		{"until is excluded", activity.Query{Until: start.Add(time.Minute), SubjectType: "order"}, []int{5, 2, 1}},
		{"combined", activity.Query{SubjectType: "order", Actor: &system, Events: []string{"app.started"}}, []int{}},
	} {
		c.q.Limit = 10
		got, err := r.Query(t.Context(), c.q)
		if err != nil || !slices.Equal(ids(got), c.want) {
			t.Errorf("%s: got %v, %v; want %v", c.name, ids(got), err, c.want)
		}
	}
}

func purge(t *testing.T, r activity.Repository) {
	recorded := func(n int, event string, d time.Duration) activity.Entry {
		return entry(n, func(e *activity.Entry) { e.Event = event; e.RecordedAt = start.Add(d) })
	}
	add(t, r, recorded(1, "a", -time.Second), recorded(2, "a", -time.Second), recorded(3, "a", -time.Second),
		recorded(4, "a", 0), recorded(5, "b", -time.Hour))
	expired := []activity.Expiry{{Event: "a", Before: start}, {Event: "c", Before: start}}
	if got, err := r.Inspect(t.Context()); err != nil || len(got.Problems) > 0 || !slices.Equal(got.Events, []string{"a", "b"}) {
		t.Errorf("inspection: %+v, %v", got, err)
	}
	for _, want := range []int{2, 1, 0} {
		if has, err := r.HasExpired(t.Context(), expired); err != nil || has != (want > 0) {
			t.Errorf("before deleting %d: has expired %v, %v", want, has, err)
		}
		if got, err := r.Purge(t.Context(), expired, 2); err != nil || got != want {
			t.Fatalf("purged %d, %v; want %d", got, err, want)
		}
	}
	if n, err := r.Purge(t.Context(), nil, 2); err != nil || n != 0 {
		t.Errorf("nothing to expire: purged %d, %v", n, err)
	}
	if has, err := r.HasExpired(t.Context(), nil); err != nil || has {
		t.Errorf("nothing to expire: %v, %v", has, err)
	}
	left, err := r.Query(t.Context(), activity.Query{Limit: 10})
	if err != nil || !slices.Equal(ids(left), []int{5, 4}) {
		t.Errorf("left %v, %v", ids(left), err)
	}
}
