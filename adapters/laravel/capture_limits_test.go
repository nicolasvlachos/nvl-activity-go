package laravelactivity_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	activitypostgres "github.com/nicolasvlachos/nvl-activity-go/activity/database/postgres"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
)

func events(kind string, redact []string, fields ...string) (out []activity.Event) {
	for _, name := range []string{"created", "updated", "deleted", "restored"} {
		out = append(out, activity.Event{Name: kind + "." + name, SubjectTypes: []string{kind}, ChangeFields: fields,
			Redact: redact, Retention: activity.KeepFor(time.Hour)})
	}
	return out
}

type (
	Details struct {
		Title     string
		DeletedAt *time.Time
	}
	Note struct {
		laravelactivity.Hooks
		ID int64
		*Details
	}
	Pin   struct{ Plain string }
	Vault struct {
		laravelactivity.Hooks
		ID  int64
		Pin Pin
		Key *crypt.Encrypted[string]
	}
	Ticket struct {
		laravelactivity.Hooks
		ID   *int64
		Name string
	}
)

func (p Pin) Encrypt(e *crypt.Encrypter) (string, error) { return e.EncryptString(p.Plain), nil }
func (p *Pin) Decrypt(e *crypt.Encrypter, s string) (err error) {
	p.Plain, err = e.DecryptString(s)
	return err
}

func TestCaptureRefusesWhatItCannotRecordSafely(t *testing.T) {
	for want, o := range map[string]laravelactivity.Options{
		"column title is in a struct embedded by pointer": {Events: events("note", nil, "title"), Captures: []laravelactivity.Capture{
			laravelactivity.CaptureModel(laravelactivity.ModelOptions[Note]{SubjectType: "note", Updated: "note.updated", Fields: []string{"title"}})}},
		"column deleted_at is in a struct embedded by pointer": {Events: events("note", nil, "id"), Captures: []laravelactivity.Capture{
			laravelactivity.CaptureModel(laravelactivity.ModelOptions[Note]{SubjectType: "note", Deleted: "note.deleted", Restored: "note.restored"})}},
		"must redact encrypted column pin": {Events: events("vault", nil, "pin"), Captures: []laravelactivity.Capture{
			laravelactivity.CaptureModel(laravelactivity.ModelOptions[Vault]{SubjectType: "vault", Created: "vault.created", Fields: []string{"pin"}})}},
		"must redact encrypted column key": {Events: events("vault", nil, "key"), Captures: []laravelactivity.Capture{
			laravelactivity.CaptureModel(laravelactivity.ModelOptions[Vault]{SubjectType: "vault", Created: "vault.created", Fields: []string{"key"}})}},
		`"reporting" is not a configured connection`: {Connections: []string{"reporting"}, Events: events("note", nil, "title")},
	} {
		o.Authorizer = activity.AuthorizerFunc(allow)
		_, err := laravel.New(laravel.Options{Config: laraveltest.Config(), Packages: []laravel.Package{laravelactivity.Configure(o)}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func TestPointerIDsAreFollowed(t *testing.T) {
	o := options()
	o.Events = events("ticket", nil, "name")
	o.Captures = []laravelactivity.Capture{laravelactivity.CaptureModel(laravelactivity.ModelOptions[Ticket]{SubjectType: "ticket",
		Created: "ticket.created", Fields: []string{"name"}})}
	_, ctx := migrated(t, o)
	if err := db.From(ctx).Schema().Create(ctx, "tickets", func(t *db.Blueprint) { t.ID(); t.String("name") }); err != nil {
		t.Fatal(err)
	}
	if err := model.Create(ctx, &Ticket{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	page, err := laravelactivity.From(ctx).Timeline(ctx, alice, activity.Subject{Type: "ticket", ID: "1"}, activity.PageInput{})
	if err != nil || len(page.Entries) != 1 {
		t.Errorf("ticket 1 has %d entries, %v", len(page.Entries), err)
	}
}

func TestANewKeyIsNotAChange(t *testing.T) {
	conn := database(t)
	start := func(key string, previous ...string) context.Context {
		cfg := laraveltest.Config()
		cfg.App.Key, cfg.App.PreviousKeys = key, previous
		cfg.Database.URL, cfg.Database.Init = conn.URL, conn.Init
		client := laraveltest.New(t, laravel.Options{Config: cfg, Drivers: []db.Driver{postgres.Driver},
			Packages: []laravel.Package{laravelactivity.Configure(options())}, Migrations: []db.Migration{ordersTable}})
		client.Command("migrate").AssertSuccessful()
		return laravelactivity.WithActor(client.Context(), alice)
	}
	const before, after = "base64:MTExMTExMTExMTExMTExMTExMTExMTExMTExMTExMTE=", "base64:MjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjIyMjI="
	created := newOrder("new")
	if err := model.Create(start(before), &created); err != nil {
		t.Fatal(err)
	}
	ctx := start(after, before)
	o, err := model.Find[Order](ctx, created.ID)
	if err != nil || !o.Token.UsesPreviousKey() {
		t.Fatalf("the token must still use the old key: %v", err)
	}
	if err := model.Save(ctx, &o); err != nil {
		t.Fatal(err)
	}
	if n := len(timeline(t, ctx, o.ID)); n != 1 {
		t.Errorf("%d entries after encrypting the same token again, want 1", n)
	}
	if o, err = model.Find[Order](ctx, o.ID); err != nil || o.Token.UsesPreviousKey() {
		t.Errorf("the token must use the new key now: %v", err)
	}
	o.Token = crypt.NewEncrypted("another")
	if err := model.Save(ctx, &o); err != nil {
		t.Fatal(err)
	}
	if n := len(timeline(t, ctx, o.ID)); n != 2 {
		t.Errorf("%d entries after a real change, want 2", n)
	}
}

func TestCommandsCoverOtherConnections(t *testing.T) {
	o := options()
	o.Connections = []string{"broken", "reporting"}
	client := application(t, o, map[string]config.Connection{"broken": database(t), "reporting": database(t)})
	client.Command("migrate").AssertSuccessful()
	ctx := db.Connection(laravelactivity.WithActor(client.Context(), alice), "reporting")
	if err := ordersTable.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if err := activitypostgres.Install(ctx, db.From(ctx)); err != nil {
		t.Fatal(err)
	}
	order := newOrder("new")
	if err := model.Create(ctx, &order); err != nil {
		t.Fatal(err)
	}
	client.Travel(73 * time.Hour)
	client.Command("nvl:activity:doctor").AssertFailed().AssertOutputContains("Problem on connection reporting: entries expired")
	// The broken connection fails the command, but does not stop the others.
	client.Command("nvl:activity:purge").AssertFailed().AssertOutputContains("Deleted 1 activity entries on connection reporting")
	broken := db.Connection(ctx, "broken")
	if err := activitypostgres.Install(broken, db.From(broken)); err != nil {
		t.Fatal(err)
	}
	client.Command("nvl:activity:purge").AssertSuccessful()
	client.Command("nvl:activity:doctor").AssertSuccessful().AssertOutputContains("healthy")
}

// These limits belong to the framework and are documented in docs/security.md.
func TestDocumentedLimitsOfLoadedStructs(t *testing.T) {
	_, ctx := migrated(t, options())
	o := newOrder("paid")
	if err := model.Create(ctx, &o); err != nil {
		t.Fatal(err)
	}
	err := db.Transaction(ctx, func(ctx context.Context) error {
		if err := model.Update(ctx, &o, db.Values{"status": "sent"}); err != nil {
			return err
		}
		return activity.ErrRetryTransaction
	})
	if err == nil || o.Status != "sent" || statuses(t, ctx) != "paid" {
		t.Errorf("a rollback now resets the struct (%q); update the docs", o.Status)
	}
	if err := model.Delete(ctx, &Order{ID: o.ID}); err != nil {
		t.Fatal(err)
	}
	if e := timeline(t, ctx, o.ID)[0]; string(e.Changes[0].Old) != `""` {
		t.Errorf("Delete now rereads the row (%s); update the docs", e.Changes[0].Old)
	}
	p := newOrder("paid")
	if err := model.Create(ctx, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Destroy[Order](ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if e := timeline(t, ctx, p.ID)[0]; string(e.Changes[0].Old) != `"paid"` {
		t.Errorf("Destroy recorded %s, want the stored value", e.Changes[0].Old)
	}
}
