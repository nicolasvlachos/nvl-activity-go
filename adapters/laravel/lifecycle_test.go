package laravelactivity_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
)

// Page is soft deleted, by setting deleted_at.
type Page struct {
	laravelactivity.Hooks
	ID        int64
	Title     string
	DeletedAt *time.Time
}

func pages(t *testing.T, o laravelactivity.Options) context.Context {
	t.Helper()
	_, ctx := migrated(t, o)
	if err := db.From(ctx).Schema().Create(ctx, "pages", func(t *db.Blueprint) {
		t.ID()
		t.String("title")
		t.SoftDeletes()
	}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func pageOptions(capture laravelactivity.ModelOptions[Page]) laravelactivity.Options {
	o := options()
	for _, name := range []string{"created", "updated", "deleted", "restored"} {
		o.Events = append(o.Events, activity.Event{Name: "page." + name, SubjectTypes: []string{"page"},
			ChangeFields: []string{"title"}, ContextFields: []string{"request"}, Retention: activity.Forever()})
	}
	o.Captures = []laravelactivity.Capture{laravelactivity.CaptureModel(capture)}
	return o
}

func history(t *testing.T, ctx context.Context, kind string, id int64) string {
	t.Helper()
	page, err := laravelactivity.From(ctx).Timeline(ctx, alice, activity.Subject{Type: kind, ID: strconv.FormatInt(id, 10)}, activity.PageInput{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := len(page.Entries) - 1; i >= 0; i-- {
		line := strings.TrimPrefix(page.Entries[i].Event, kind+".")
		for _, c := range page.Entries[i].Changes {
			line += " " + c.Field + ":" + string(c.Old) + ">" + string(c.New)
		}
		out = append(out, line)
	}
	return strings.Join(out, ", ")
}

func TestSoftDeletesAndRestores(t *testing.T) {
	ctx := pages(t, pageOptions(laravelactivity.ModelOptions[Page]{
		SubjectType: "page", Updated: "page.updated", Deleted: "page.deleted", Restored: "page.restored", Fields: []string{"title"},
	}))
	p := Page{Title: "a"}
	if err := model.Create(ctx, &p); err != nil {
		t.Fatal(err)
	}
	now := date.Now(ctx)
	for _, values := range []db.Values{
		{"title": "b"}, {"deleted_at": now}, {"deleted_at": now.Add(time.Hour)}, // moving the time is not another delete
		{"deleted_at": nil, "title": "c"}, {"title": "d", "deleted_at": now},
	} {
		if err := model.Update(ctx, &p, values); err != nil {
			t.Fatal(err)
		}
	}
	if err := model.Delete(ctx, &p); err != nil { // for good
		t.Fatal(err)
	}
	want := `updated title:"a">"b", deleted, restored title:"b">"c", deleted title:"c">"d", deleted title:"d">null`
	if got := history(t, ctx, "page", p.ID); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestSoftDeleteWithoutItsOwnEvents(t *testing.T) {
	ctx := pages(t, pageOptions(laravelactivity.ModelOptions[Page]{SubjectType: "page", Updated: "page.updated", Fields: []string{"title"}}))
	p := Page{Title: "a"}
	if err := model.Create(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &p, db.Values{"deleted_at": date.Now(ctx), "title": "b"}); err != nil {
		t.Fatal(err)
	}
	if got := history(t, ctx, "page", p.ID); got != `updated title:"a">"b"` {
		t.Errorf("got %s", got)
	}
}

type keyless struct {
	laravelactivity.Hooks
	Code string
}

type requestKey struct{}

func TestCapturedEntriesCarryTheirBatchAndContext(t *testing.T) {
	ctx := pages(t, pageOptions(laravelactivity.ModelOptions[Page]{
		SubjectType: "page", Created: "page.created", Updated: "page.updated", Fields: []string{"title"},
		Context: func(ctx context.Context, p Page) map[string]any {
			return map[string]any{"request": ctx.Value(requestKey{})}
		},
	}))
	batch := activity.NewBatchID()
	request := laravelactivity.WithBatch(context.WithValue(ctx, requestKey{}, "r-1"), batch)
	first, second := Page{Title: "a"}, Page{Title: "b"}
	if err := model.Create(request, &first); err != nil {
		t.Fatal(err)
	}
	if err := model.Create(request, &second); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(ctx, &first, db.Values{"title": "later"}); err != nil {
		t.Fatal(err)
	}
	page, err := laravelactivity.From(ctx).List(ctx, alice, activity.ListFilter{BatchID: batch}, activity.PageInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || string(page.Entries[0].Context["request"]) != `"r-1"` {
		t.Errorf("got %+v", page.Entries)
	}
	// A broken batch ID must not lose the entry quietly.
	lost := Page{Title: "lost"}
	if err := model.Create(laravelactivity.WithBatch(ctx, "x"), &lost); err == nil {
		t.Error("an invalid batch ID was accepted")
	}
}

func TestLifecycleOptionsAreChecked(t *testing.T) {
	for want, capture := range map[string]laravelactivity.Capture{
		"so set Restored too":                   laravelactivity.CaptureModel(laravelactivity.ModelOptions[Page]{SubjectType: "page", Deleted: "page.deleted"}),
		"no column id, so set SubjectID":        laravelactivity.CaptureModel(laravelactivity.ModelOptions[keyless]{SubjectType: "page", Created: "page.created"}),
		"Restored needs a column deleted_at":    laravelactivity.CaptureModel(laravelactivity.ModelOptions[Order]{SubjectType: "order", Restored: "order.updated"}),
		"event page.created declares no Contex": laravelactivity.CaptureModel(laravelactivity.ModelOptions[Page]{SubjectType: "page", Created: "page.created", Context: func(context.Context, Page) map[string]any { return nil }}),
	} {
		o := pageOptions(laravelactivity.ModelOptions[Page]{})
		if strings.Contains(want, "Contex") {
			for i := range o.Events {
				o.Events[i].ContextFields = nil
			}
		}
		o.Captures = []laravelactivity.Capture{capture}
		_, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Packages: []laravel.Package{laravelactivity.Configure(o)}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}
