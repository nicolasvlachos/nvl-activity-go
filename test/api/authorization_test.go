package activity_test

import (
	"errors"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

func TestEveryActionCanBeDenied(t *testing.T) {
	clock := now
	repo := memory.New()
	e, err := service(t, repo, policy{}, &clock).Record(t.Context(), alice, activity.RecordInput{Event: "order.updated", Subject: &order})
	if err != nil {
		t.Fatal(err)
	}
	calls := map[activity.Action]func(*activity.Service, activity.Actor) error{
		activity.RecordAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.Record(t.Context(), a, activity.RecordInput{Event: "order.updated", Subject: &order})
			return err
		},
		activity.TimelineAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.Timeline(t.Context(), a, order, activity.PageInput{})
			return err
		},
		activity.ListAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.List(t.Context(), a, activity.ListFilter{}, activity.PageInput{})
			return err
		},
		activity.FindAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.Find(t.Context(), a, e.ID)
			return err
		},
		activity.PurgeAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.Purge(t.Context(), a, activity.PurgeInput{})
			return err
		},
		activity.DoctorAction: func(s *activity.Service, a activity.Actor) error {
			_, err := s.Doctor(t.Context(), a)
			return err
		},
	}
	for action, call := range calls {
		want := activity.ErrForbidden
		if action == activity.FindAction {
			want = activity.ErrNotFound
		}
		if err := call(service(t, repo, policy{action: activity.ErrForbidden}, &clock), alice); !errors.Is(err, want) {
			t.Errorf("%s denied: got %v, want %v", action, err, want)
		}
		if err := call(service(t, repo, policy{action: down}, &clock), alice); !errors.Is(err, down) {
			t.Errorf("%s failing: got %v", action, err)
		}
		if err := call(service(t, repo, policy{}, &clock), activity.Actor{}); !errors.Is(err, activity.ErrInvalid) {
			t.Errorf("%s without an actor: got %v", action, err)
		}
		if err := call(service(t, repo, policy{}, &clock), alice); err != nil {
			t.Errorf("%s allowed: got %v", action, err)
		}
	}
}
