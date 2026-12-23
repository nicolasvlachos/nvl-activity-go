// Package laravelactivity adds the activity log to a Laravel Go application.
package laravelactivity

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/postgres"
	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schedule"
)

type Options struct {
	Events     []activity.Event
	Authorizer activity.Authorizer
	// Actor finds who is behind a request. It is optional when all writes
	// use WithActor.
	Actor func(context.Context) (activity.Actor, error)
	// Migrations adds the table to the application's migrations.
	Migrations bool
	Captures   []Capture
	// SystemActor runs the purge and doctor commands, which are registered
	// only when it is set.
	SystemActor *activity.Actor
	// Connections names the other database connections with activity entries.
	// The purge and doctor commands cover them too.
	Connections []string
	// SchedulePurge runs the purge command every day.
	SchedulePurge bool
}

type Package struct{ options Options }

var _ laravel.Package = (*Package)(nil)

func Configure(o Options) *Package {
	o.Events, o.Captures, o.Connections = slices.Clone(o.Events), slices.Clone(o.Captures), slices.Clone(o.Connections)
	if o.SystemActor != nil {
		actor := *o.SystemActor
		o.SystemActor = &actor
	}
	return &Package{o}
}

type runtime struct {
	service *activity.Service
	options Options
}

// From returns the application's activity service. Its calls join the
// transaction in ctx, and use ctx's database connection as models do.
func From(ctx context.Context) *activity.Service { return laravel.ServicesOf[*runtime](ctx).service }

func connection(ctx context.Context) (postgres.Conn, error) {
	conn := db.From(ctx)
	if conn.Dialect() != db.Postgres {
		return nil, errors.New("nvl activity: PostgreSQL is required")
	}
	return conn.Writer(), nil
}

func (p *Package) Register(app *laravel.Registrar) error {
	o := p.options
	service, err := activity.New(activity.Config{
		Repository: postgres.NewFunc(connection), Authorizer: o.Authorizer, Events: o.Events, Now: date.Now,
	})
	if err != nil {
		return err
	}
	if o.SystemActor != nil && (!o.SystemActor.Valid() || !o.SystemActor.IsSystem()) {
		return fmt.Errorf("%w: SystemActor must come from activity.System", activity.ErrInvalid)
	}
	if o.SchedulePurge && o.SystemActor == nil {
		return fmt.Errorf("%w: SchedulePurge needs SystemActor", activity.ErrInvalid)
	}
	for i, name := range o.Connections {
		if _, ok := app.Config().Database.Connections[name]; !ok || slices.Contains(o.Connections[:i], name) {
			return fmt.Errorf("%w: Connections: %q is not a configured connection or is listed twice", activity.ErrInvalid, name)
		}
	}
	events := map[string]activity.Event{}
	for _, e := range o.Events {
		events[e.Name] = e
	}
	seen := map[reflect.Type]bool{}
	for _, c := range o.Captures {
		if err := c.check(events); err != nil {
			return err
		}
		if seen[c.model()] {
			return fmt.Errorf("%w: %s is captured twice", activity.ErrInvalid, c.model())
		}
		seen[c.model()] = true
		app.Listeners(c.listeners()...)
	}
	app.Services(&runtime{service, o})
	if o.Migrations {
		app.Migrations(db.Migration{Name: "2026_12_22_000000_create_nvl_activity_entries", Run: func(ctx context.Context) error {
			conn, err := connection(ctx)
			if err != nil {
				return err
			}
			return postgres.Install(ctx, conn)
		}})
	}
	if o.SystemActor != nil {
		app.Commands(&purgeCommand{}, &doctorCommand{})
	}
	if o.SchedulePurge {
		app.Schedule(func(_ context.Context, s *schedule.Schedule) { s.Command("nvl:activity:purge").Daily() })
	}
	return nil
}
