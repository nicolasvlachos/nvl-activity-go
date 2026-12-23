package laravelactivity_test

import (
	"context"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

func TestPurgeAndDoctorCommands(t *testing.T) {
	client, ctx := migrated(t, options())
	client.Command("nvl:activity:doctor").AssertSuccessful().AssertOutputContains("healthy")
	var last Order
	for range 3 {
		last = newOrder("new")
		if err := model.Create(ctx, &last); err != nil {
			t.Fatal(err)
		}
	}
	client.Command("nvl:activity:purge").AssertSuccessful().AssertOutputContains("Deleted 0 activity entries")
	client.Travel(73 * time.Hour)
	client.Command("nvl:activity:doctor").AssertFailed().AssertOutputContains("run nvl:activity:purge")
	client.Command("nvl:activity:purge --batch=1 --max-time=0s").AssertSuccessful().AssertOutputContains("Deleted 1 activity entries and stopped")
	client.Command("nvl:activity:purge --batch=1").AssertSuccessful().AssertOutputContains("Deleted 2 activity entries")
	client.Command("nvl:activity:doctor").AssertSuccessful()
	client.Command("nvl:activity:purge --batch=0").AssertSuccessful() // 0 means the default
	client.Command("nvl:activity:purge --batch=10001").AssertFailed()
	client.Command("schedule:list").AssertSuccessful().AssertOutputContains("nvl:activity:purge")

	if _, err := db.From(ctx).ExecContext(ctx, `INSERT INTO nvl_activity_entries (id, event, actor_type, actor_id, occurred_at, recorded_at)
VALUES ($1, 'order.retired', 'user', '1', now(), now())`, string(activity.NewEntryID())); err != nil {
		t.Fatal(err)
	}
	client.Command("nvl:activity:doctor").AssertSuccessful().AssertOutputContains("order.retired is not in the catalog")
	if _, err := db.From(ctx).ExecContext(ctx, "DROP INDEX nvl_activity_expiry"); err != nil {
		t.Fatal(err)
	}
	client.Command("nvl:activity:doctor").AssertFailed().AssertOutputContains("nvl_activity_expiry")
}

func TestCommandsUseTheAuthorizer(t *testing.T) {
	o := options()
	o.Authorizer = activity.AuthorizerFunc(deny)
	client, _ := migrated(t, o)
	client.Command("nvl:activity:purge").AssertFailed()
	client.Command("nvl:activity:doctor").AssertFailed()
}

func TestPurgeReportsProgressBeforeAnError(t *testing.T) {
	batches := 0
	o := options()
	o.Authorizer = activity.AuthorizerFunc(func(_ context.Context, _ activity.Actor, a activity.Action, _ activity.Target) error {
		if a == activity.PurgeAction {
			if batches++; batches > 2 {
				return activity.ErrForbidden
			}
		}
		return nil
	})
	client, ctx := migrated(t, o)
	for range 3 {
		order := newOrder("new")
		if err := model.Create(ctx, &order); err != nil {
			t.Fatal(err)
		}
	}
	client.Travel(73 * time.Hour)
	client.Command("nvl:activity:purge --batch=1").AssertFailed().AssertOutputContains("Deleted 2 activity entries before the error")
}
