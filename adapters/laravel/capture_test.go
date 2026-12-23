package laravelactivity_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/model"
)

func newOrder(status string) Order {
	return Order{Status: status, Total: 1, Token: crypt.NewEncrypted("hunter2")}
}

func statuses(t *testing.T, ctx context.Context) string {
	t.Helper()
	got, err := db.Table("orders").OrderBy("id").Pluck[string](ctx, "status")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(got, ",")
}

func TestCaptureRecordsChanges(t *testing.T) {
	_, ctx := migrated(t, options())
	o := newOrder("new")
	if err := model.Create(ctx, &o); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &o, db.Values{"status": "paid", "total": 2, "token": "hunter3"}); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &o, db.Values{"total": 3}); err != nil { // not a captured field
		t.Fatal(err)
	}
	if err := model.Delete(ctx, &o); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range timeline(t, ctx, o.ID) {
		line := e.Event + " by " + e.Actor.ID
		for _, c := range e.Changes {
			line += " " + c.Field + ":" + string(c.Old) + ">" + string(c.New)
		}
		got = append(got, line)
	}
	want := []string{
		`order.deleted by alice status:"paid">null token:"[redacted]">null`,
		`order.updated by alice status:"new">"paid" token:"[redacted]">"[redacted]"`,
		`order.created by alice status:null>"new" token:null>"[redacted]"`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFailedCaptureUndoesEveryWrite(t *testing.T) {
	denied := false
	o := options()
	o.Authorizer = activity.AuthorizerFunc(func(_ context.Context, _ activity.Actor, a activity.Action, _ activity.Target) error {
		if denied && a == activity.RecordAction {
			return activity.ErrForbidden
		}
		return nil
	})
	_, ctx := migrated(t, o)
	seed := newOrder("seed")
	if err := model.Create(ctx, &seed); err != nil {
		t.Fatal(err)
	}
	writes := map[string]func(context.Context, Order) error{
		"Create": func(ctx context.Context, _ Order) error { o := newOrder("new"); return model.Create(ctx, &o) },
		"CreateMany": func(ctx context.Context, _ Order) error {
			return model.CreateMany(ctx, []Order{newOrder("a"), newOrder("b")})
		},
		"FirstOrCreate": func(ctx context.Context, _ Order) error {
			_, _, err := model.FirstOrCreate[Order](ctx, db.Values{"status": "new"}, db.Values{"total": 1, "token": "x"})
			return err
		},
		"Update": func(ctx context.Context, o Order) error { return model.Update(ctx, &o, db.Values{"status": "changed"}) },
		"Save":   func(ctx context.Context, o Order) error { o.Status = "changed"; return model.Save(ctx, &o) },
		"UpdateOrCreate": func(ctx context.Context, o Order) error {
			_, _, err := model.UpdateOrCreate[Order](ctx, db.Values{"id": o.ID}, db.Values{"status": "changed"})
			return err
		},
		"Delete":  func(ctx context.Context, o Order) error { return model.Delete(ctx, &o) },
		"Destroy": func(ctx context.Context, o Order) error { _, err := model.Destroy[Order](ctx, o.ID); return err },
	}
	denied = true
	for name, write := range writes {
		if err := write(ctx, seed); !errors.Is(err, activity.ErrForbidden) {
			t.Errorf("%s returned %v", name, err)
		}
		// The outer transaction carries on after the inner write fails.
		if err := db.Transaction(ctx, func(ctx context.Context) error {
			if err := write(ctx, seed); !errors.Is(err, activity.ErrForbidden) {
				t.Errorf("nested %s returned %v", name, err)
			}
			return nil
		}); err != nil {
			t.Errorf("nested %s: %v", name, err)
		}
		if got := statuses(t, ctx); got != "seed" {
			t.Fatalf("%s left %q", name, got)
		}
	}
	denied = false
	if n := len(timeline(t, ctx, seed.ID)); n != 1 {
		t.Errorf("%d entries, want only the seed's", n)
	}
	for name, write := range writes { // the same writes work once allowed
		if err := db.Transaction(ctx, func(ctx context.Context) error {
			if err := write(ctx, seed); err != nil {
				t.Errorf("allowed %s: %v", name, err)
			}
			return errors.New("undo")
		}); err == nil {
			t.Error("the undo was lost")
		}
	}
}

func TestCaptureNeedsAnActorAndATransaction(t *testing.T) {
	client, ctx := migrated(t, options())
	o := newOrder("new")
	if err := model.Create(client.Context(), &o); !errors.Is(err, activity.ErrInvalid) || statuses(t, ctx) != "" {
		t.Errorf("without an actor: %v, orders %q", err, statuses(t, ctx))
	}
	if err := event.Dispatch(ctx, model.Created[Order]{Model: o}); err == nil || !strings.Contains(err.Error(), "transaction") {
		t.Errorf("outside a transaction: %v", err)
	}
}

func TestDocumentedCaptureGaps(t *testing.T) {
	_, ctx := migrated(t, options())
	o := newOrder("new")
	if err := model.Create(event.Muted(ctx), &o); err != nil {
		t.Fatal(err)
	}
	if err := model.InsertMany(ctx, []Order{newOrder("bulk")}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Query[Order]().Update(ctx, db.Values{"status": "bulk"}); err != nil {
		t.Fatal(err)
	}
	page, err := laravelactivity.From(ctx).List(ctx, alice, activity.ListFilter{}, activity.PageInput{})
	if err != nil || len(page.Entries) != 0 {
		t.Errorf("muted and bulk writes recorded %d entries, %v", len(page.Entries), err)
	}
	// Update trusts the loaded struct; Save rereads the row.
	if err := model.Update(ctx, &o, db.Values{"status": "paid"}); err != nil {
		t.Fatal(err)
	}
	o.Status = "sent"
	if err := model.Save(ctx, &o); err != nil {
		t.Fatal(err)
	}
	entries := timeline(t, ctx, o.ID)
	if len(entries) != 2 || string(entries[1].Changes[0].Old) != `"new"` || string(entries[0].Changes[0].Old) != `"paid"` {
		t.Errorf("old values: %+v", entries)
	}
}
