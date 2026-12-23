package activity

import (
	"errors"
	"testing"
	"time"
)

func TestCursorRoundTrip(t *testing.T) {
	p := Position{OccurredAt: time.Date(2026, 12, 22, 10, 0, 0, 123456000, time.UTC), ID: NewEntryID()}
	key := filterKey(nil, ListFilter{Events: []string{"b", "a", "a"}})
	got, err := decodeCursor(encodeCursor(p, key), filterKey(nil, ListFilter{Events: []string{"a", "b"}}))
	if err != nil || got != p {
		t.Fatalf("got %+v, %v; want %+v", got, err, p)
	}
}

func TestCursorBelongsToItsFilter(t *testing.T) {
	now := time.Now()
	filters := map[string][16]byte{
		"none":         filterKey(nil, ListFilter{}),
		"timeline":     filterKey(&Subject{"order", "1"}, ListFilter{}),
		"other type":   filterKey(&Subject{"invoice", "1"}, ListFilter{}),
		"other ID":     filterKey(&Subject{"order", "2"}, ListFilter{}),
		"event":        filterKey(nil, ListFilter{Events: []string{"a"}}),
		"subject type": filterKey(nil, ListFilter{SubjectType: "a"}),
		"actor":        filterKey(nil, ListFilter{Actor: &Actor{"user", "1"}}),
		"batch":        filterKey(nil, ListFilter{BatchID: NewBatchID()}),
		"from":         filterKey(nil, ListFilter{From: now}),
		"until":        filterKey(nil, ListFilter{Until: now}),
		// The same letters, split differently.
		"events a, bc": filterKey(nil, ListFilter{Events: []string{"a", "bc"}}),
		"events ab, c": filterKey(nil, ListFilter{Events: []string{"ab", "c"}}),
		"actor a, bc":  filterKey(nil, ListFilter{Actor: &Actor{"a", "bc"}}),
		"actor ab, c":  filterKey(nil, ListFilter{Actor: &Actor{"ab", "c"}}),
		"events a, b":  filterKey(nil, ListFilter{Events: []string{"a", "b"}}),
		"event, type":  filterKey(nil, ListFilter{Events: []string{"a"}, SubjectType: "b"}),
	}
	for made, a := range filters {
		cursor := encodeCursor(Position{now, NewEntryID()}, a)
		for used, b := range filters {
			if _, err := decodeCursor(cursor, b); (err == nil) != (made == used) {
				t.Errorf("cursor made for %s and used for %s: %v", made, used, err)
			}
		}
	}
	for _, s := range []string{"", "!", "AQ", encodeCursor(Position{time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), NewEntryID()}, filters["none"]), encodeCursor(Position{now, NewEntryID()}, filters["none"]) + "A"} {
		if _, err := decodeCursor(s, filters["none"]); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: got %v", s, err)
		}
	}
}

func FuzzCursor(f *testing.F) {
	key := filterKey(nil, ListFilter{})
	f.Add(encodeCursor(Position{time.Now(), NewEntryID()}, key))
	f.Add("AAAA")
	f.Fuzz(func(t *testing.T, s string) {
		p, err := decodeCursor(s, key)
		if err == nil && (encodeCursor(p, key) != s || !p.ID.Valid()) {
			t.Fatalf("%q decodes to %+v, which encodes differently", s, p)
		}
	})
}
