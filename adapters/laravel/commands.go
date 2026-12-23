package laravelactivity

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/db"
)

func system(ctx context.Context) (*activity.Service, activity.Actor) {
	r := laravel.ServicesOf[*runtime](ctx)
	return r.service, *r.options.SystemActor
}

// everywhere runs f on the main connection and on those in Options.Connections.
// An error on one does not stop the others.
func everywhere(ctx context.Context, f func(ctx context.Context, where string) error) error {
	errs := []error{f(ctx, "")}
	for _, name := range laravel.ServicesOf[*runtime](ctx).options.Connections {
		where := " on connection " + name
		if err := f(db.Connection(ctx, name), where); err != nil {
			errs = append(errs, fmt.Errorf("nvl activity:%s: %w", where, err))
		}
	}
	return errors.Join(errs...)
}

type purgeCommand struct {
	limit time.Duration
	batch int
}

func (*purgeCommand) Name() string        { return "nvl:activity:purge" }
func (*purgeCommand) Description() string { return "Delete activity entries past their retention" }
func (p *purgeCommand) Flags(flags *flag.FlagSet) {
	flags.DurationVar(&p.limit, "max-time", 5*time.Minute, "Start no new batch after this `duration`")
	flags.IntVar(&p.batch, "batch", 1000, "Delete this `number` of entries at a time, up to 10000")
}

func (p *purgeCommand) Run(ctx context.Context, c *console.Console) error {
	deadline := time.Now().Add(p.limit)
	return everywhere(ctx, func(ctx context.Context, where string) error { return p.purge(ctx, c, where, deadline) })
}

func (p *purgeCommand) purge(ctx context.Context, c *console.Console, where string, deadline time.Time) error {
	service, actor := system(ctx)
	for total := 0; ; {
		result, err := service.Purge(ctx, actor, activity.PurgeInput{Limit: p.batch})
		if err != nil {
			if total > 0 {
				c.Linef("Deleted %d activity entries before the error%s", total, where)
			}
			return err
		}
		total += result.Deleted
		if !result.More {
			c.Linef("Deleted %d activity entries%s", total, where)
			return nil
		}
		if !time.Now().Before(deadline) {
			c.Linef("Deleted %d activity entries and stopped at the time limit%s; more may remain", total, where)
			return nil
		}
	}
}

type doctorCommand struct{}

func (*doctorCommand) Name() string        { return "nvl:activity:doctor" }
func (*doctorCommand) Description() string { return "Check the activity table, catalog and purge" }

func (*doctorCommand) Run(ctx context.Context, c *console.Console) error {
	err := everywhere(ctx, func(ctx context.Context, where string) error { return doctor(ctx, c, where) })
	if err == nil {
		c.Linef("The activity log is healthy")
	}
	return err
}

func doctor(ctx context.Context, c *console.Console, where string) error {
	service, actor := system(ctx)
	report, err := service.Doctor(ctx, actor)
	if err != nil {
		return err
	}
	for _, problem := range report.Problems {
		c.Linef("Problem%s: %s", where, problem)
	}
	for _, name := range report.UnknownEvents {
		c.Linef("Notice%s: stored event %s is not in the catalog, so it is restricted and never purged", where, name)
	}
	if report.PurgeOverdue {
		c.Linef("Problem%s: entries expired more than 48 hours ago; run nvl:activity:purge", where)
	}
	if !report.Healthy() {
		return errors.New("nvl activity: the checks found problems")
	}
	return nil
}
