package laravelactivity_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
)

// register starts an app without connecting to its database.
func register(o laravelactivity.Options) error {
	app, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Packages: []laravel.Package{laravelactivity.Configure(o)}})
	if err == nil {
		app.Close()
	}
	return err
}

func TestRegistrationRejectsMistakes(t *testing.T) {
	if err := register(options()); err != nil {
		t.Fatalf("the valid options failed: %v", err)
	}
	recapture := func(change func(*laravelactivity.ModelOptions[Order])) func(*laravelactivity.Options) {
		return func(o *laravelactivity.Options) {
			c := orderCapture()
			change(&c)
			o.Captures = []laravelactivity.Capture{laravelactivity.CaptureModel(c)}
		}
	}
	type model = laravelactivity.ModelOptions[Order]
	for want, change := range map[string]func(*laravelactivity.Options){
		"Authorizer":              func(o *laravelactivity.Options) { o.Authorizer = nil },
		"at least one event is":   func(o *laravelactivity.Options) { o.Events = nil },
		"activity.System":         func(o *laravelactivity.Options) { o.SystemActor = &alice },
		"needs SystemActor":       func(o *laravelactivity.Options) { o.SystemActor = nil },
		"captured twice":          func(o *laravelactivity.Options) { o.Captures = append(o.Captures, o.Captures[0]) },
		"must redact encrypted":   func(o *laravelactivity.Options) { o.Events[0].Redact = nil },
		"set SubjectType":         recapture(func(c *model) { c.SubjectType = "" }),
		"name at least one event": recapture(func(c *model) { c.Created, c.Updated, c.Deleted = "", "", "" }),
		"updates need Fields":     recapture(func(c *model) { c.Fields = nil }),
		"listed twice":            recapture(func(c *model) { c.Fields = []string{"status", "status"} }),
		"no column missing":       recapture(func(c *model) { c.Fields = []string{"missing"} }),
		"does not declare field":  recapture(func(c *model) { c.Fields = []string{"total"} }),
		"not in the catalog":      recapture(func(c *model) { c.Deleted = "order.missing" }),
		"does not allow subject":  recapture(func(c *model) { c.SubjectType = "invoice" }),
	} {
		o := options()
		change(&o)
		if err := register(o); err == nil || !errors.Is(err, activity.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error about %q, got %v", want, err)
		}
	}
}

func TestMigrationFailsCleanly(t *testing.T) {
	client := application(t, options(), nil)
	ctx := client.Context()
	if _, err := db.From(ctx).ExecContext(ctx, "CREATE TABLE taken (id int); CREATE INDEX nvl_activity_batch ON taken (id)"); err != nil {
		t.Fatal(err)
	}
	client.Command("migrate").AssertFailed()
	if exists, err := db.From(ctx).Schema().HasTable(ctx, "nvl_activity_entries"); err != nil || exists {
		t.Errorf("a failed migration left the table: %v, %v", exists, err)
	}
	if _, err := db.From(ctx).ExecContext(ctx, "DROP TABLE taken"); err != nil {
		t.Fatal(err)
	}
	client.Command("migrate").AssertSuccessful()
	client.Command("migrate").AssertSuccessful()
}

func TestActors(t *testing.T) {
	o := options()
	resolved := activity.Actor{Type: "user", ID: "from-request"}
	o.Actor = func(context.Context) (activity.Actor, error) { return resolved, nil }
	client := application(t, o, nil)
	if got, err := laravelactivity.ActorFrom(client.Context()); err != nil || got != resolved {
		t.Errorf("resolver: %+v, %v", got, err)
	}
	if got, err := laravelactivity.ActorFrom(laravelactivity.WithActor(client.Context(), alice)); err != nil || got != alice {
		t.Errorf("WithActor must win: %+v, %v", got, err)
	}
	if _, err := laravelactivity.ActorFrom(application(t, options(), nil).Context()); !errors.Is(err, activity.ErrInvalid) {
		t.Errorf("no actor: %v", err)
	}
}

func TestExplicitRecordJoinsTheTransaction(t *testing.T) {
	_, ctx := migrated(t, options())
	stop := errors.New("stop")
	for _, want := range []error{stop, nil} {
		err := db.Transaction(ctx, func(ctx context.Context) error {
			if _, err := laravelactivity.From(ctx).Record(ctx, alice, activity.RecordInput{Event: "order.updated",
				Subject: &activity.Subject{Type: "order", ID: "7"}}); err != nil {
				return err
			}
			if n := len(timeline(t, ctx, 7)); n != 1 {
				t.Errorf("inside the transaction: %d entries", n)
			}
			return want
		})
		if !errors.Is(err, want) {
			t.Fatal(err)
		}
		if got := len(timeline(t, ctx, 7)); (got == 1) != (want == nil) {
			t.Errorf("after returning %v: %d entries", want, got)
		}
	}
}
