package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"html"
	"image"
	"image/png"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelmedia "github.com/nicolasvlachos/nvl-media/adapters/laravel"
	"github.com/nicolasvlachos/nvl-media/media"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
)

const password = "studio-test-password"

func start(t *testing.T) *laraveltest.Client {
	t.Helper()
	dsn := os.Getenv("NVL_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set NVL_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	pg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NVL_TEST_POSTGRES_DSN is not a valid connection string")
	}
	admin, schema := stdlib.OpenDB(*pg), "nvl_studio_"+strings.ToLower(rand.Text())
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	digest, err := (hash.Hasher{Rounds: 4}).Make(password) // as in laraveltest.Config
	if err != nil {
		t.Fatal(err)
	}
	cfg := laraveltest.Config()
	cfg.Queue.Default = "database"
	cfg.Database.URL, cfg.Database.Init = dsn, []string{"SET search_path TO " + schema}
	options, closeDisks, err := studio(cfg, t.TempDir(), digest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeDisks)
	client := laraveltest.New(t, options)
	client.Command("migrate").AssertSuccessful()
	return client
}

func signIn(client *laraveltest.Client, name string) *laraveltest.Client {
	browser := client.NewBrowser().WithHeader("Sec-Fetch-Site", "same-origin").WithoutRedirects()
	browser.Post("/login", url.Values{"user": {name}, "password": {password}}).AssertRedirect("/")
	return browser
}

func product(name, price, note string) url.Values {
	return url.Values{"name": {name}, "price": {price}, "note": {note}}
}

func column(t *testing.T, client *laraveltest.Client, query string) string {
	t.Helper()
	ctx := client.Context()
	rows, err := db.From(ctx).QueryContext(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

const events = "SELECT event || ' ' || actor_type || ' ' || actor_id FROM nvl_activity_entries ORDER BY recorded_at, occurred_at DESC"

func TestBothPackagesWorkTogether(t *testing.T) {
	client := start(t)
	client.Command("migrate").AssertSuccessful()
	client.Command("nvl:activity:doctor").AssertSuccessful()
	client.Command("nvl:media:doctor").AssertSuccessful()
	client.Command("schedule:list").AssertSuccessful().AssertOutputContains("nvl:activity:purge").AssertOutputContains("nvl:media:drain")
}

func TestEditingAProduct(t *testing.T) {
	client := start(t)
	client.Post("/product", product("Guest", "1", "")).AssertRedirect("/")
	editor := signIn(client, "editor")
	editor.Post("/product", product("Lamp", "1000", "supplier is hunter2")).AssertRedirect("/")
	editor.Post("/product", product("Desk lamp", "1000", "")).AssertRedirect("/")
	editor.Post("/product", product("Desk lamp", "free", "")).AssertStatus(422)
	editor.Post("/product", product("Desk lamp", "125000", "")).AssertRedirect("/")
	editor.Post("/product", product("Desk lamp", "125000", "new supplier is hunter2")).AssertRedirect("/")
	editor.Post("/product", product("<b>Lamp", "2", "")).AssertRedirect("/")
	body := editor.Get("/").AssertOK().AssertDontSee("hunter2").Body
	want := "Editor changed the name and price\nEditor changed the private note\nEditor changed the price from €10.00 to €1,250.00\n" +
		"Editor changed the name from Lamp to Desk lamp\nEditor created this product"
	if got := sentences(body); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(body, "<b>Lamp") || !strings.Contains(body, "&lt;b&gt;Lamp") {
		t.Error("a product name must be escaped")
	}

	viewer := signIn(client, "viewer")
	viewer.Get("/").AssertOK().AssertSee("changed the")
	viewer.Post("/product", product("Stolen", "0", "")).AssertForbidden()
	if got := column(t, client, "SELECT name || ' ' || price FROM products"); got != "<b>Lamp 2" {
		t.Errorf("products: %s", got)
	}
	if got := column(t, client, events); got != "product.created user editor"+strings.Repeat("\nproduct.updated user editor", 4) {
		t.Errorf("events:\n%s", got)
	}
	if got := column(t, client, "SELECT e::text FROM nvl_activity_entries e") + column(t, client, "SELECT p::text FROM products p"); strings.Contains(got, "hunter2") {
		t.Error("the private note is stored as plain text")
	}
}

func TestCoverAndActivityCommitTogether(t *testing.T) {
	client := start(t)
	browser := signIn(client, "editor")
	browser.Post("/product", product("Lamp", "1", "")).AssertRedirect("/")
	first, second := upload(t, client, "first.png", 1), upload(t, client, "second.png", 2)
	cover := func() string {
		return column(t, client, "SELECT cover FROM products") + " " + placed(t, client, "cover")
	}
	browser.Post("/product/cover", url.Values{"asset": {string(first)}}).AssertRedirect("/")
	if want := fmt.Sprintf("%s %s", first, first); cover() != want {
		t.Fatalf("cover %s, want %s", cover(), want)
	}
	// With the activity table refusing entries, media must stay as it was too.
	exec(t, client, "ALTER TABLE nvl_activity_entries ADD CONSTRAINT refuse CHECK (event <> 'product.updated') NOT VALID")
	browser.Post("/product/cover", url.Values{"asset": {string(second)}}).AssertInternalServerError()
	if want := fmt.Sprintf("%s %s", first, first); cover() != want {
		t.Errorf("after a refused entry the cover is %s, want %s", cover(), want)
	}
	exec(t, client, "ALTER TABLE nvl_activity_entries DROP CONSTRAINT refuse")
	signIn(client, "viewer").Post("/product/cover", url.Values{"asset": {string(second)}}).AssertForbidden()
	browser.Post("/product/cover", url.Values{"asset": {string(second)}}).AssertRedirect("/")
	if want := fmt.Sprintf("%s %s", second, second); cover() != want {
		t.Errorf("cover %s, want %s", cover(), want)
	}
	want := "Editor changed the cover from first.png to second.png\nEditor set the cover to first.png\n" +
		"Editor added the file second.png\nEditor added the file first.png\nEditor created this product"
	if got := sentences(browser.Get("/").Body); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestUploadAndActivityCommitTogether(t *testing.T) {
	client := start(t)
	signIn(client, "editor").Post("/product", product("Lamp", "1", "")).AssertRedirect("/")
	service, err := laravelmedia.Resolve(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	add := func(name string) error {
		var body bytes.Buffer
		if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
			t.Fatal(err)
		}
		_, err := service.Upload(client.Context(), editor, media.UploadInput{Owner: productOwner, Slot: "gallery", Filename: name, Body: &body})
		return err
	}
	if err := add("lamp.png"); err != nil {
		t.Fatal(err)
	}
	exec(t, client, "ALTER TABLE nvl_activity_entries ADD CONSTRAINT refuse CHECK (event <> 'product.file_added') NOT VALID")
	if err := add("lost.png"); err == nil {
		t.Error("the upload was kept without its entry")
	}
	if got := column(t, client, "SELECT filename FROM nvl_media_assets"); got != "lamp.png" {
		t.Errorf("files: %s", got)
	}
	if got := column(t, client, events); got != "product.created user editor\nproduct.file_added user editor" {
		t.Errorf("events:\n%s", got)
	}
	want := "Editor added the file lamp.png\nEditor created this product"
	if got := sentences(signIn(client, "viewer").Get("/").AssertOK().Body); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAnnouncementRunsInAWorker(t *testing.T) {
	client := start(t)
	browser := signIn(client, "editor")
	browser.Post("/product", product("Lamp", "1", "")).AssertRedirect("/")
	signIn(client, "viewer").Post("/product/announce", nil).AssertForbidden()
	browser.Post("/product/announce", nil).AssertRedirect("/")
	client.Command("queue:work --stop-when-empty").AssertSuccessful()
	want := "product.created user editor\nproduct.updated system announcer\nproduct.announced system announcer"
	if got := column(t, client, events); got != want {
		t.Errorf("events:\n%s\nwant\n%s", got, want)
	}
	wantText := "The announcement worker changed the status from Draft to Published\n" +
		"The announcement worker announced this product in the newsletter\nEditor created this product"
	if got := sentences(browser.Get("/").Body); got != wantText {
		t.Errorf("got\n%s\nwant\n%s", got, wantText)
	}
	// A queue may deliver a job twice.
	job := AnnounceProduct{ProductID: 1, EntryID: activity.NewEntryID(), At: time.Now()}
	client.Attempt(job).AssertSucceeded()
	client.Attempt(job).AssertSucceeded()
	if got := column(t, client, "SELECT count(*)::text FROM nvl_activity_entries WHERE event = 'product.announced'"); got != "2" {
		t.Errorf("%s announcements, want 2 for two different jobs", got)
	}
	// Nor does a late second delivery publish a draft saved since.
	browser.Post("/product", product("Lamp", "2", "")).AssertRedirect("/")
	client.Attempt(job).AssertSucceeded()
	if got := column(t, client, "SELECT status FROM products"); got != "draft" {
		t.Errorf("the product is %s after a repeated job, want draft", got)
	}
}

func TestOlderActivity(t *testing.T) {
	client := start(t)
	browser := signIn(client, "editor")
	for i := range 12 {
		browser.Post("/product", product(fmt.Sprintf("Lamp %02d", i), "1", "")).AssertRedirect("/")
	}
	link := regexp.MustCompile(`href="(\?before=[^"]+)"`).FindStringSubmatch(browser.Get("/").AssertOK().Body)
	if link == nil {
		t.Fatal("no link to older activity")
	}
	browser.Get("/" + link[1]).AssertOK().AssertSee("created").AssertDontSee(`<b class="value">Lamp 11</b>`)
	browser.Get("/?before=broken").AssertRedirect("/")
}

// sentences returns the activity on a page, one entry on a line.
func sentences(page string) string {
	var out []string
	for _, m := range regexp.MustCompile(`<li><p>(.*?)</p>`).FindAllStringSubmatch(page, -1) {
		out = append(out, html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(m[1], "")))
	}
	return strings.Join(out, "\n")
}

func exec(t *testing.T, client *laraveltest.Client, query string) {
	t.Helper()
	ctx := client.Context()
	if _, err := db.From(ctx).ExecContext(ctx, query); err != nil {
		t.Fatal(err)
	}
}

func upload(t *testing.T, client *laraveltest.Client, name string, size int) media.AssetID {
	t.Helper()
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, size, size))); err != nil {
		t.Fatal(err)
	}
	service, err := laravelmedia.Resolve(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.UploadAndAttach(client.Context(), editor, media.UploadInput{Owner: productOwner, Slot: "gallery", Filename: name, Body: &body}, media.Placement{})
	if err != nil {
		t.Fatal(err)
	}
	return result.Asset.ID
}

func placed(t *testing.T, client *laraveltest.Client, slot string) string {
	t.Helper()
	service, err := laravelmedia.Resolve(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	attachments, err := service.ListSlot(client.Context(), editor, productOwner, slot)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range attachments {
		ids = append(ids, string(a.AssetID))
	}
	return strings.Join(ids, ",")
}
