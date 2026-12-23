package activity_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
)

var ada = activity.Actor{Type: "user", ID: "ada"}

func newService() *activity.Service {
	service, err := activity.New(activity.Config{
		Repository: memory.New(), // use postgres.New(db) in production
		Events: []activity.Event{{
			Name: "order.updated", SubjectTypes: []string{"order"},
			ChangeFields: []string{"status", "note"}, Redact: []string{"note"},
			Retention: activity.KeepFor(365 * 24 * time.Hour),
		}},
		Authorizer: activity.AuthorizerFunc(func(_ context.Context, actor activity.Actor, action activity.Action, target activity.Target) error {
			mayUseOrders := actor == ada && target.Subject != nil && target.Subject.Type == "order"
			if mayUseOrders && (action == activity.RecordAction || action == activity.TimelineAction) {
				return nil
			}
			return activity.ErrForbidden
		}),
	})
	if err != nil {
		log.Fatal(err)
	}
	return service
}

func Example() {
	ctx, service := context.Background(), newService()
	order := activity.Subject{Type: "order", ID: "42"}
	_, err := service.Record(ctx, ada, activity.RecordInput{
		Event: "order.updated", Subject: &order,
		Changes: []activity.Change{
			{Field: "status", Old: "new", New: "paid"},
			{Field: "note", New: "customer called"},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	page, err := service.Timeline(ctx, ada, order, activity.PageInput{})
	if err != nil {
		log.Fatal(err)
	}
	for _, entry := range page.Entries {
		fmt.Println(entry.Event, "by", entry.Actor.ID)
		for _, change := range entry.Changes {
			fmt.Printf("  %s: %s to %s\n", change.Field, change.Old, change.New)
		}
	}
	// Output:
	// order.updated by ada
	//   note: null to "[redacted]"
	//   status: "new" to "paid"
}

// A queue job that keeps its entry ID and time can run twice.
func ExampleService_Record_retry() {
	ctx, service := context.Background(), newService()
	in := activity.RecordInput{
		ID: activity.NewEntryID(), OccurredAt: time.Now(),
		Event: "order.updated", Subject: &activity.Subject{Type: "order", ID: "42"},
		Changes: []activity.Change{{Field: "status", Old: "new", New: "paid"}},
	}
	first, err := service.Record(ctx, ada, in)
	if err != nil {
		log.Fatal(err)
	}
	again, err := service.Record(ctx, ada, in)
	fmt.Println("same entry:", again.ID == first.ID, err)

	in.Changes[0].New = "refunded"
	_, err = service.Record(ctx, ada, in)
	fmt.Println("different content:", errors.Is(err, activity.ErrConflict))
	// Output:
	// same entry: true <nil>
	// different content: true
}
