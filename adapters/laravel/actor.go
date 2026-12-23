package laravelactivity

import (
	"context"
	"fmt"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravel "go.laravel.com"
)

type actorKey struct{}

// WithActor sets the actor for the work done with the returned context, such
// as a queue job or command. It takes precedence over Options.Actor.
func WithActor(ctx context.Context, actor activity.Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor from WithActor or Options.Actor. Having none
// is an error.
func ActorFrom(ctx context.Context) (activity.Actor, error) {
	if actor, ok := ctx.Value(actorKey{}).(activity.Actor); ok {
		return actor, nil
	}
	resolve := laravel.ServicesOf[*runtime](ctx).options.Actor
	if resolve == nil {
		return activity.Actor{}, fmt.Errorf("%w: the context has no actor", activity.ErrInvalid)
	}
	return resolve(ctx)
}

type batchKey struct{}

// WithBatch groups all captured entries written with the returned context, such
// as those of one request or import. List can then filter by the batch. Pass
// the same ID to Record for entries of your own.
func WithBatch(ctx context.Context, batch activity.BatchID) context.Context {
	return context.WithValue(ctx, batchKey{}, batch)
}

func batchFrom(ctx context.Context) activity.BatchID {
	batch, _ := ctx.Value(batchKey{}).(activity.BatchID)
	return batch
}
