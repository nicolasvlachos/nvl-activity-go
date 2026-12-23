package activity_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

func TestPurgeFollowsRetention(t *testing.T) {
	clock := now
	repo := memory.New()
	s := service(t, repo, policy{}, &clock)
	for range 3 {
		record(t, s, "order.updated", &order) // kept for 24 hours
	}
	record(t, s, "order.flagged", &order) // kept forever
	if _, err := repo.Insert(t.Context(), activity.Entry{ID: activity.NewEntryID(), Event: "order.retired",
		Actor: alice, OccurredAt: now, RecordedAt: now}); err != nil {
		t.Fatal(err)
	}
	purge := func(limit int, want activity.PurgeResult) {
		t.Helper()
		if got, err := s.Purge(t.Context(), alice, activity.PurgeInput{Limit: limit}); err != nil || got != want {
			t.Errorf("got %+v, %v; want %+v", got, err, want)
		}
	}
	clock = now.Add(24 * time.Hour)
	purge(0, activity.PurgeResult{})
	clock = clock.Add(time.Microsecond)
	purge(2, activity.PurgeResult{Deleted: 2, More: true})
	purge(2, activity.PurgeResult{Deleted: 1})
	clock = clock.AddDate(100, 0, 0)
	purge(0, activity.PurgeResult{})
	for _, limit := range []int{-1, 10_001} {
		if _, err := s.Purge(t.Context(), alice, activity.PurgeInput{Limit: limit}); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("limit %d: %v", limit, err)
		}
	}
	report, err := s.Doctor(t.Context(), alice)
	if err != nil || !slices.Equal(report.UnknownEvents, []string{"order.retired"}) || !report.Healthy() {
		t.Errorf("report %+v, %v", report, err)
	}
}

func TestDoctorNoticesAMissedPurge(t *testing.T) {
	clock := now
	s := service(t, memory.New(), policy{}, &clock)
	record(t, s, "order.updated", &order)
	for age, overdue := range map[time.Duration]bool{71 * time.Hour: false, 73 * time.Hour: true} {
		clock = now.Add(age)
		if r, err := s.Doctor(t.Context(), alice); err != nil || r.PurgeOverdue != overdue || r.Healthy() == overdue {
			t.Errorf("after %s: %+v, %v", age, r, err)
		}
	}
}
