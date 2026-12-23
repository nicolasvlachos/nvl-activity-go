package laravelactivity_test

import (
	"context"
	"crypto/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
)

type Order struct {
	laravelactivity.Hooks
	ID     int64
	Status string
	Total  int
	Token  crypt.Encrypted[string] `json:"-"`
}

var (
	alice  = activity.Actor{Type: "user", ID: "alice"}
	worker = activity.System("activity-worker")
)

func allow(context.Context, activity.Actor, activity.Action, activity.Target) error { return nil }

func deny(context.Context, activity.Actor, activity.Action, activity.Target) error {
	return activity.ErrForbidden
}

func orderEvent(name string) activity.Event {
	return activity.Event{Name: name, SubjectTypes: []string{"order"}, ChangeFields: []string{"status", "token"},
		Redact: []string{"token"}, Retention: activity.KeepFor(24 * time.Hour)}
}

func orderCapture() laravelactivity.ModelOptions[Order] {
	return laravelactivity.ModelOptions[Order]{
		SubjectType: "order", SubjectID: func(o Order) string { return strconv.FormatInt(o.ID, 10) },
		Created: "order.created", Updated: "order.updated", Deleted: "order.deleted", Fields: []string{"status", "token"},
	}
}

func options() laravelactivity.Options {
	return laravelactivity.Options{
		Events:     []activity.Event{orderEvent("order.created"), orderEvent("order.updated"), orderEvent("order.deleted")},
		Authorizer: activity.AuthorizerFunc(allow), Migrations: true, SystemActor: &worker, SchedulePurge: true,
		Captures: []laravelactivity.Capture{laravelactivity.CaptureModel(orderCapture())},
	}
}

var ordersTable = db.Migration{Name: "2026_12_22_000001_create_orders", Run: func(ctx context.Context) error {
	return db.From(ctx).Schema().Create(ctx, "orders", func(t *db.Blueprint) {
		t.ID()
		t.String("status")
		t.Integer("total")
		t.Text("token")
	})
}}

// database returns the settings of a connection to a new, empty PostgreSQL schema.
func database(t *testing.T) config.Connection {
	t.Helper()
	dsn := os.Getenv("NVL_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set NVL_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	pg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NVL_TEST_POSTGRES_DSN is not a valid connection string")
	}
	admin, schema := stdlib.OpenDB(*pg), "nvl_activity_"+strings.ToLower(rand.Text())
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	return config.Connection{URL: dsn, Init: []string{"SET search_path TO " + schema}}
}

// application starts an app on a new PostgreSQL schema without migrating it.
// It can also use the other named connections.
func application(t *testing.T, o laravelactivity.Options, others map[string]config.Connection) *laraveltest.Client {
	t.Helper()
	main := database(t)
	cfg := laraveltest.Config()
	cfg.Database.URL, cfg.Database.Init, cfg.Database.Connections = main.URL, main.Init, others
	return laraveltest.New(t, laravel.Options{Config: cfg, Drivers: []db.Driver{postgres.Driver, sqlite.Driver},
		Packages: []laravel.Package{laravelactivity.Configure(o)}, Migrations: []db.Migration{ordersTable}})
}

// migrated also returns a context for alice.
func migrated(t *testing.T, o laravelactivity.Options) (*laraveltest.Client, context.Context) {
	t.Helper()
	client := application(t, o, nil)
	client.Command("migrate").AssertSuccessful()
	return client, laravelactivity.WithActor(client.Context(), alice)
}

func timeline(t *testing.T, ctx context.Context, id int64) []activity.Entry {
	t.Helper()
	page, err := laravelactivity.From(ctx).Timeline(ctx, alice, activity.Subject{Type: "order", ID: strconv.FormatInt(id, 10)}, activity.PageInput{})
	if err != nil {
		t.Fatal(err)
	}
	return page.Entries
}
