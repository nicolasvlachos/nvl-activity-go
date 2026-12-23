// Command orders records changes to a model, prints its timeline and shows a
// change being undone. See the README for how to run it.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/present"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/model"
)

type Order struct {
	laravelactivity.Hooks
	ID     int64
	Status string
}

var alice = activity.Actor{Type: "user", ID: "alice"}

// authorize lets Alice use her orders and the worker do maintenance.
func authorize(_ context.Context, actor activity.Actor, action activity.Action, target activity.Target) error {
	switch action {
	case activity.RecordAction, activity.TimelineAction:
		if actor == alice && target.Subject != nil && target.Subject.Type == "order" {
			return nil
		}
	case activity.PurgeAction, activity.DoctorAction:
		if actor.IsSystem() {
			return nil
		}
	}
	return activity.ErrForbidden
}

func order(name string) activity.Event {
	return activity.Event{Name: name, SubjectTypes: []string{"order"}, ChangeFields: []string{"status"},
		Retention: activity.KeepFor(365 * 24 * time.Hour)}
}

var events = []activity.Event{order("order.created"), order("order.updated")}

// userNames stands in for one query on your users table.
func userNames(context.Context, []string) (map[string]present.Name, error) {
	return map[string]present.Name{"alice": {Label: "Alice"}}, nil
}

func options(cfg *config.Config) laravel.Options {
	worker := activity.System("activity-worker")
	return laravel.Options{
		Config: cfg, Drivers: []db.Driver{postgres.Driver}, Commands: []laravel.Command{&demo{}},
		Migrations: []db.Migration{{Name: "2026_12_22_000001_create_orders", Run: func(ctx context.Context) error {
			return db.From(ctx).Schema().Create(ctx, "orders", func(t *db.Blueprint) {
				t.ID()
				t.String("status")
			})
		}}},
		Packages: []laravel.Package{laravelactivity.Configure(laravelactivity.Options{
			Events:     events,
			Authorizer: activity.AuthorizerFunc(authorize), Migrations: true, SystemActor: &worker, SchedulePurge: true,
			Captures: []laravelactivity.Capture{laravelactivity.CaptureModel(laravelactivity.ModelOptions[Order]{
				SubjectType: "order", Created: "order.created", Updated: "order.updated", Fields: []string{"status"},
			})},
		})},
	}
}

type demo struct{}

func (*demo) Name() string        { return "demo" }
func (*demo) Description() string { return "Record, read and undo changes to an order" }

func (*demo) Run(ctx context.Context, c *console.Console) error {
	asAlice := laravelactivity.WithActor(ctx, alice)
	o := Order{Status: "new"}
	if err := model.Create(asAlice, &o); err != nil {
		return err
	}
	if err := model.Update(asAlice, &o, db.Values{"status": "paid"}); err != nil {
		return err
	}
	// Mallory may not record activity, so the change is undone.
	asMallory := laravelactivity.WithActor(ctx, activity.Actor{Type: "user", ID: "mallory"})
	attempt := o
	if err := model.Update(asMallory, &attempt, db.Values{"status": "refunded"}); !errors.Is(err, activity.ErrForbidden) {
		return errors.New("the unrecorded change was not refused")
	}
	stored, err := model.Find[Order](ctx, o.ID)
	if err != nil {
		return err
	}
	c.Linef("The order is still %s", stored.Status)

	page, err := laravelactivity.From(ctx).Timeline(ctx, alice, activity.Subject{Type: "order", ID: strconv.FormatInt(o.ID, 10)}, activity.PageInput{})
	if err != nil {
		return err
	}
	text, err := present.New(present.Config{Events: events, Names: map[string]present.Names{"user": userNames}})
	if err != nil {
		return err
	}
	items, err := text.Timeline(ctx, page.Entries)
	if err != nil {
		return err
	}
	for _, item := range items {
		c.Line(item.Text)
	}
	return nil
}

func main() {
	cfg := config.FromEnv(config.NewEnv(map[string]string{"APP_NAME": "Orders", "APP_ENV": "local", "CACHE_STORE": "memory"}))
	cfg.Database.URL = os.Getenv("DATABASE_URL")
	if cfg.Database.URL == "" {
		log.Fatal("set DATABASE_URL to an empty PostgreSQL database")
	}
	app, err := laravel.New(options(cfg))
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	if err := app.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
