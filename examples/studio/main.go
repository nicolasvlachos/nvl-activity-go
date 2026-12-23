// Command studio is a small Laravel Go application that uses the activity and
// media packages together. It is for local use only. See README.md.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravelmedia "github.com/nicolasvlachos/nvl-media/adapters/laravel"
	"github.com/nicolasvlachos/nvl-media/media"
	"github.com/nicolasvlachos/nvl-media/media/httpmedia"
	"github.com/nicolasvlachos/nvl-media/media/processor"
	"github.com/nicolasvlachos/nvl-media/media/scanner"
	"github.com/nicolasvlachos/nvl-media/media/storage"
	mediaweb "github.com/nicolasvlachos/nvl-media/media/web"
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/hash"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
)

const (
	maxFile = 8 << 20
	apiBase = "/media/api"
)

func main() {
	digest, err := (hash.Hasher{}).Make(os.Getenv("STUDIO_PASSWORD"))
	if err != nil || len(os.Getenv("STUDIO_PASSWORD")) < 16 {
		log.Fatal("start the app with studio.sh")
	}
	cfg := config.FromEnv(config.NewEnv(map[string]string{
		"APP_NAME": "Studio", "APP_ENV": "local", "APP_KEY": os.Getenv("APP_KEY"), "APP_URL": os.Getenv("STUDIO_URL"),
		"SERVER_HOST": "127.0.0.1", "SERVER_PORT": os.Getenv("STUDIO_PORT"), "SESSION_COOKIE": "nvl_studio_session",
		"SESSION_DRIVER": "cookie", "SESSION_SECURE_COOKIE": "true", "CACHE_STORE": "memory", "FEATURE_STORE": "memory",
		"QUEUE_CONNECTION": "database",
	}))
	cfg.Database.URL = os.Getenv("DATABASE_URL")
	options, closeDisks, err := studio(cfg, os.Getenv("STUDIO_FILES"), digest)
	if err != nil {
		log.Fatal(err)
	}
	defer closeDisks()
	app, err := laravel.New(options)
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	if err := app.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// studio builds the application. files is an absolute folder for uploads.
func studio(cfg *config.Config, files, digest string) (laravel.Options, func(), error) {
	fail := func(err error) (laravel.Options, func(), error) { return laravel.Options{}, nil, err }
	if !filepath.IsAbs(files) {
		return fail(errors.New("the files folder must be absolute"))
	}
	temp := filepath.Join(files, "tmp")
	if err := os.MkdirAll(temp, 0o700); err != nil {
		return fail(err)
	}
	disks, err := storage.OpenLocalDisks(map[string]storage.LocalDiskConfig{
		"images": {Directory: filepath.Join(files, "images"), Visibility: media.Public},
	})
	if err != nil {
		return fail(err)
	}
	manager, err := mediaweb.Manager(mediaweb.Options{APIBase: apiBase, Owner: productOwner, Slot: "gallery",
		Authorize: func(r *http.Request) bool { return auth.ID(r.Context()) == editor.ID }})
	if err != nil {
		disks.Close()
		return fail(err)
	}
	records := activityOptions()
	text, err := newText(records.Events)
	if err != nil {
		disks.Close()
		return fail(err)
	}
	return laravel.Options{
		Config: cfg, Drivers: []db.Driver{postgres.Driver}, Jobs: []any{AnnounceProduct{}},
		Migrations: []db.Migration{
			{Name: "2026_12_22_000001_create_jobs", Run: queue.CreateTables},
			{Name: "2026_12_22_000002_create_products", Run: createProducts},
		},
		Packages:   []laravel.Package{laravelactivity.Configure(records), mediaPackage(disks.Disks, temp)},
		Users:      []laravel.UserProvider{laravel.Users[user](directory{digest})},
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[user]{}) },
		Routes: laravel.Routes{Web: func(r *routing.Router, _ *config.Config) {
			site{text}.pages(r)
			r.Handle("GET /manager/{file...}", http.StripPrefix("/manager", manager))
		}},
	}, func() { disks.Close() }, nil
}

func activityOptions() laravelactivity.Options {
	event := func(name string, fields ...string) activity.Event {
		return activity.Event{Name: name, SubjectTypes: []string{"product"}, AllowSystem: true, ChangeFields: fields,
			Retention: activity.KeepFor(365 * 24 * time.Hour)}
	}
	fields := []string{"name", "status", "price", "note", "cover"}
	created, updated, announced := event("product.created", fields...), event("product.updated", fields...), event("product.announced")
	added, deleted := event("product.file_added"), event("product.file_deleted")
	added.ContextFields, deleted.ContextFields = []string{"file"}, []string{"file"}
	created.Redact, updated.Redact = []string{"note"}, []string{"note"}
	announced.ContextFields = []string{"channel"}
	system := activity.System("studio")
	return laravelactivity.Options{
		Events:     []activity.Event{created, updated, announced, added, deleted},
		Authorizer: activity.AuthorizerFunc(activityPolicy), Actor: currentActor,
		Migrations: true, SystemActor: &system, SchedulePurge: true,
		Captures: []laravelactivity.Capture{laravelactivity.CaptureModel(laravelactivity.ModelOptions[Product]{
			SubjectType: "product", SubjectID: func(p Product) string { return p.subject().ID },
			Created: created.Name, Updated: updated.Name, Fields: fields,
		})},
	}
}

func currentActor(ctx context.Context) (activity.Actor, error) {
	if id := auth.ID(ctx); id != "" {
		return activity.Actor{Type: "user", ID: id}, nil
	}
	return activity.Actor{}, activity.ErrForbidden
}

// activityPolicy lets the editor change products and both users read about them.
func activityPolicy(_ context.Context, actor activity.Actor, action activity.Action, target activity.Target) error {
	product := target.Subject != nil && target.Subject.Type == "product"
	allowed := false
	switch action {
	case activity.RecordAction:
		allowed = product && (actor.IsSystem() || actor.ID == editor.ID)
	case activity.TimelineAction:
		allowed = product && !actor.IsSystem()
	case activity.FindAction, activity.PurgeAction, activity.DoctorAction:
		allowed = actor.IsSystem()
	}
	if !allowed {
		return activity.ErrForbidden
	}
	return nil
}

func mediaPackage(disks map[string]media.Disk, temp string) *laravelmedia.Package {
	slot := media.Slot{Name: "gallery", Disk: "images", Visibility: media.Public, Reusable: true, MaxFiles: 12, MaxBytes: maxFile,
		MIMEs:       []string{"image/jpeg", "image/png"},
		Conversions: []media.Conversion{{Label: "preview", MaxWidth: 640, MaxHeight: 420, Format: media.JPEG, Quality: 85}}}
	cover := slot
	cover.Name, cover.MaxFiles = "cover", 1
	worker := media.Actor{Type: "system", ID: "image-worker"}
	return laravelmedia.Configure(laravelmedia.Options{
		Factory: laravelmedia.PostgreSQLWithWriterLimit(media.Config{
			BeforeCommit: recordFile,
			Disks:        disks, TempDir: temp, Processor: processor.Image{}, Scanner: fileScanner(),
			Slots: map[string][]media.Slot{productOwner.Type: {slot, cover}},
			Auth: media.AuthorizerFunc(func(_ context.Context, a media.Actor, action media.Action, t media.Target) error {
				return mediaPolicy(worker, a, action, t)
			}),
			Owners: media.OwnerResolverFunc(func(_ context.Context, o media.OwnerRef) error {
				if o != productOwner {
					return media.ErrNotFound
				}
				return nil
			}),
		}, 1),
		Migrations: true, WorkerActor: &worker, ScheduleWorker: true,
		APIBase: apiBase, DownloadRoute: "/media/download", InlineImages: true, FormTempDir: temp, MaxUploadBytes: maxFile,
		Mutation: func(r *http.Request) error {
			if r.Header.Get("Sec-Fetch-Site") != "same-origin" || auth.ID(r.Context()) != editor.ID {
				return media.ErrForbidden
			}
			return nil
		},
	}).WithClientAPI(httpmedia.ClientOptions{ScannerBytes: maxFile, Origins: func(_ context.Context, a media.Actor) ([]media.OwnerRef, error) {
		if a != editor {
			return nil, media.ErrForbidden
		}
		return []media.OwnerRef{productOwner}, nil
	}})
}

func mediaPolicy(worker, a media.Actor, action media.Action, t media.Target) error {
	ours := t.Owner == productOwner && (t.Asset == nil || t.Asset.Origin == productOwner)
	switch action {
	case media.WorkerAction, media.ReconcileAction:
		if a == worker {
			return nil
		}
	case media.ConvertAction:
		if a == worker || a == editor && ours {
			return nil
		}
	case media.ViewAction, media.DownloadAction:
		if ours && a.Type == "user" {
			return nil
		}
	case media.LibraryAction, media.UploadAction, media.AttachAction, media.DetachAction, media.ReuseAction, media.UsagesAction:
		if ours && a == editor {
			return nil
		}
	}
	return media.ErrForbidden
}

// fileScanner accepts everything unless ClamAV is running. That is only
// acceptable because the app is local.
func fileScanner() media.Scanner {
	if address := os.Getenv("CLAMD_ADDRESS"); address != "" {
		return scanner.ClamAV{Network: "tcp", Address: address, MaxBytes: maxFile}
	}
	return media.ScannerFunc(func(_ context.Context, r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	})
}
