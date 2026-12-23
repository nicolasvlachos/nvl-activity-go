package laravelactivity_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	activitypostgres "github.com/nicolasvlachos/nvl-activity-go/activity/database/postgres"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

func TestCaptureOnOtherConnections(t *testing.T) {
	client := application(t, options(), map[string]config.Connection{
		"with_table":    database(t),
		"without_table": database(t),
		"sqlite":        {URL: "sqlite://" + filepath.Join(t.TempDir(), "orders.db")},
	})
	client.Command("migrate").AssertSuccessful()
	main := laravelactivity.WithActor(client.Context(), alice)
	for _, name := range []string{"with_table", "without_table", "sqlite"} {
		if err := ordersTable.Run(db.Connection(main, name)); err != nil {
			t.Fatal(name, err)
		}
	}

	// The entry is stored next to its change, not on the main connection.
	other := db.Connection(main, "with_table")
	if err := activitypostgres.Install(other, db.From(other)); err != nil {
		t.Fatal(err)
	}
	o := newOrder("new")
	if err := model.Create(other, &o); err != nil {
		t.Fatal(err)
	}
	if n := len(timeline(t, other, o.ID)); n != 1 {
		t.Errorf("the other database has %d entries, want 1", n)
	}

	// Elsewhere the entry cannot be stored, so the change is undone.
	for name, want := range map[string]string{"without_table": "nvl_activity_entries", "sqlite": "PostgreSQL is required"} {
		ctx := db.Connection(main, name)
		o := newOrder("new")
		if err := model.Create(ctx, &o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s returned %v, want an error about %q", name, err, want)
		}
		if got := statuses(t, ctx); got != "" {
			t.Errorf("%s kept the order: %q", name, got)
		}
	}
	page, err := laravelactivity.From(main).List(main, alice, activity.ListFilter{}, activity.PageInput{})
	if err != nil || len(page.Entries) != 0 {
		t.Errorf("the main database has %d entries, %v", len(page.Entries), err)
	}
}
