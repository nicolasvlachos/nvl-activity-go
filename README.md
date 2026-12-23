# nvl-activity-go

[![Go Reference](https://pkg.go.dev/badge/github.com/nicolasvlachos/nvl-activity-go/activity.svg)](https://pkg.go.dev/github.com/nicolasvlachos/nvl-activity-go/activity)

Records who did what to which record in a Go application, reads it back safely, and deletes it when its retention ends. With Laravel Go, a model change and its activity entry are saved or undone together.

The timeline of an order, printed by the example:

```text
Alice changed the status from new to paid
Alice created this order
```

- **Nothing unexpected is stored.** Events and their fields are declared up front, and sensitive fields are redacted before they are stored.
- **Nothing is allowed by default.** Your own rules decide who may record, read and purge.
- **Entries read as sentences.** Names, prices and labels are filled in for the page, in any language.
- **Retries are safe.** Recording the same entry twice stores it once.

```sh
go get github.com/nicolasvlachos/nvl-activity-go@v0.3.0
go get github.com/nicolasvlachos/nvl-activity-go/adapters/laravel@v0.3.0 # with Laravel Go
```

```go
import (
	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
)
```

Versions before v1.0.0 may still change the API.

The core needs Go 1.25+ and only the standard library. The Laravel Go adapter needs Go 1.27+ and Laravel Go v0.4.0. Entries are stored in PostgreSQL.

## Laravel Go

```go
type Order struct {
	laravelactivity.Hooks // required: makes every write transactional
	ID     int64
	Status string
}

worker := activity.System("activity-worker")

laravelactivity.Configure(laravelactivity.Options{
	Events: []activity.Event{{
		Name: "order.updated", SubjectTypes: []string{"order"}, ChangeFields: []string{"status"},
		Retention: activity.KeepFor(365 * 24 * time.Hour),
	}},
	Authorizer:    activity.AuthorizerFunc(authorize), // your rules, see below
	Actor:         currentActor,                       // who is making this request
	Migrations:    true,
	SystemActor:   &worker,
	SchedulePurge: true,
	Captures: []laravelactivity.Capture{
		laravelactivity.CaptureModel(laravelactivity.ModelOptions[Order]{
			SubjectType: "order",
			Updated:     "order.updated",
			Fields:      []string{"status"},
		}),
	},
})
```

`model.Update` on an order now records an entry. If recording fails, the update is undone.

`authorize` decides on every operation, including the recording itself. Your handlers, the purge and the doctor all go through it:

```go
func authorize(ctx context.Context, actor activity.Actor, action activity.Action, target activity.Target) error {
	switch action {
	case activity.RecordAction, activity.TimelineAction:
		if mayUseOrder(ctx, actor, target.Subject) { // your own check
			return nil
		}
	case activity.PurgeAction, activity.DoctorAction:
		if actor.IsSystem() {
			return nil
		}
	}
	return activity.ErrForbidden
}
```

`Created`, `Deleted` and `Restored` work the same way. A model with a `deleted_at` column counts as deleted when that column is set, and as restored when it is cleared.

In queue jobs and commands, set the actor with `laravelactivity.WithActor(ctx, actor)`. Read entries with `laravelactivity.From(ctx).Timeline(...)`.

Try the [example](adapters/laravel/examples/orders/main.go) from `adapters/laravel`, with `DATABASE_URL` set to an empty database:

```sh
go run ./examples/orders migrate
go run ./examples/orders demo
```

## Other Go applications

```go
if err := postgres.Migrate(ctx, pool); err != nil { // any database/sql driver
	return err
}
service, err := activity.New(activity.Config{
	Repository: postgres.New(pool), Authorizer: activity.AuthorizerFunc(authorize), Events: events,
})
if err != nil {
	return err
}
entry, err := service.Record(ctx, actor, activity.RecordInput{
	Event: "order.updated", Subject: &activity.Subject{Type: "order", ID: "42"},
	Changes: []activity.Change{{Field: "status", Old: "new", New: "paid"}},
})
```

To record in your own transaction, build the service on `postgres.New(tx)`. [example_test.go](activity/example_test.go) is a complete program without a database.

## Showing entries to people

The `present` package turns a page of entries into sentences, and into JSON for a frontend:

```go
text, err := present.New(present.Config{
	Events: events,
	Fields: map[string]present.Field{
		"price":       {Format: present.Money("€", "")},
		"assignee_id": {Label: "assignee", Type: "user"}, // shows the user's name
	},
	Names: map[string]present.Names{"user": userNames, "order": orderNames},
})
// ...
items, err := text.Timeline(ctx, page.Entries) // Alice changed the price from €49.00 to €59.00
```

`userNames` is your function from IDs to names. It runs once per page, however many entries mention a user. See [Text for people](docs/api.md#text-for-people).

## Testing your application

Use `memory.New()` from `activity/database/memory` in place of PostgreSQL. It passes the same test suite, but has no transactions, so test rollbacks against PostgreSQL.

## Documentation

- [API](docs/api.md): events, recording, reading, text for people and errors
- [Security](docs/security.md): permissions, redaction and what capture misses
- [Operations](docs/operations.md): migration, purge, doctor and tests
- [Studio](examples/studio/README.md): a sample app that uses this package with [nvl-media](https://github.com/nicolasvlachos/nvl-media), under Laravel Herd

## Layout

| Folder | Contents |
|---|---|
| `activity/` | The library. `database/` holds the PostgreSQL and in-memory stores, `present/` the text for people |
| `adapters/laravel/` | The Laravel Go adapter, a separate module |
| `docs/`, `examples/` | Guides and the sample app |
| `test/` | Tests of the public API and of PostgreSQL |

See [contributing](.github/CONTRIBUTING.md), [security](.github/SECURITY.md) and the [changelog](CHANGELOG.md). Released under the [MIT license](LICENSE).
