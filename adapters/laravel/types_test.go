package laravelactivity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

// Invoice shares its IDs and one event with Order, and is named by its code.
type Invoice struct {
	laravelactivity.Hooks
	ID     int64
	Code   string
	Status string
}

func TestSeveralModelsShareTheLog(t *testing.T) {
	o := options()
	paid := activity.Event{Name: "document.paid", SubjectTypes: []string{"order", "invoice"}, ChangeFields: []string{"status"}, Retention: activity.Forever()}
	o.Events = append(o.Events, paid)
	orders := orderCapture()
	orders.Updated, orders.Fields = paid.Name, []string{"status"}
	o.Captures = []laravelactivity.Capture{laravelactivity.CaptureModel(orders), laravelactivity.CaptureModel(laravelactivity.ModelOptions[Invoice]{
		SubjectType: "invoice", SubjectID: func(i Invoice) string { return i.Code }, Updated: paid.Name, Fields: []string{"status"},
	})}
	_, ctx := migrated(t, o)
	if err := db.From(ctx).Schema().Create(ctx, "invoices", func(t *db.Blueprint) {
		t.ID()
		t.String("code")
		t.String("status")
	}); err != nil {
		t.Fatal(err)
	}
	// The invoice's code is the order's ID, so only the type tells them apart.
	order, invoice := newOrder("new"), Invoice{Code: "1", Status: "new"}
	batch := activity.NewBatchID()
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Create(ctx, &order); err != nil {
			return err
		}
		if err := model.Create(ctx, &invoice); err != nil {
			return err
		}
		if err := model.Update(ctx, &order, db.Values{"status": "order paid"}); err != nil {
			return err
		}
		if err := model.Update(ctx, &invoice, db.Values{"status": "invoice paid"}); err != nil {
			return err
		}
		_, err := laravelactivity.From(ctx).Record(ctx, alice, activity.RecordInput{
			Event: paid.Name, Subject: &activity.Subject{Type: "invoice", ID: "1"}, BatchID: batch,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{"order": `document.paid "order paid", order.created "new"`, "invoice": `document.paid, document.paid "invoice paid"`} {
		page, err := laravelactivity.From(ctx).Timeline(ctx, alice, activity.Subject{Type: kind, ID: "1"}, activity.PageInput{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range page.Entries {
			line := e.Event
			for _, c := range e.Changes {
				line += " " + string(c.New)
			}
			got = append(got, line)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%s: got %s, want %s", kind, strings.Join(got, ", "), want)
		}
	}
	if order.ID != 1 {
		t.Errorf("the order has ID %d, so the IDs do not clash", order.ID)
	}
}
