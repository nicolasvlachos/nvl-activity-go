package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravelmedia "github.com/nicolasvlachos/nvl-media/adapters/laravel"
	"github.com/nicolasvlachos/nvl-media/media"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"
)

// Product is the one record this app manages.
type Product struct {
	laravelactivity.Hooks
	ID     int64
	Name   string
	Status string
	Price  int64
	// Note is private, so it is encrypted here and redacted in the activity.
	Note  crypt.Encrypted[string] `json:"-"`
	Cover string
}

var (
	productOwner = media.OwnerRef{Type: "product", ID: "studio"}
	editor       = media.Actor{Type: "user", ID: "editor"}
)

func (p Product) subject() activity.Subject {
	return activity.Subject{Type: "product", ID: strconv.FormatInt(p.ID, 10)}
}

func createProducts(ctx context.Context) error {
	return db.From(ctx).Schema().Create(ctx, "products", func(t *db.Blueprint) {
		t.ID()
		t.String("name")
		t.String("status")
		t.BigInteger("price")
		t.Text("note")
		t.String("cover")
	})
}

// setCover changes the media attachment and the product together, so the
// activity entry for the product covers both.
func setCover(ctx context.Context, product int64, asset media.AssetID) error {
	service, err := laravelmedia.Resolve(ctx)
	if err != nil {
		return err
	}
	actor, err := currentActor(ctx)
	if err != nil {
		return err
	}
	return db.Transaction(ctx, func(ctx context.Context) error {
		p, err := lockProduct(ctx, product)
		if err != nil {
			return err
		}
		_, err = service.ReplaceSingle(ctx, media.Actor{Type: actor.Type, ID: actor.ID},
			media.AttachInput{Owner: productOwner, Slot: "cover", AssetID: asset})
		if err != nil {
			return err
		}
		return model.Update(ctx, &p, db.Values{"cover": string(asset)})
	})
}

// lockProduct loads the stored row and keeps others from changing it until the
// transaction ends, so the recorded old values are exact.
func lockProduct(ctx context.Context, id int64) (Product, error) {
	return model.Query[Product]().Where("id", "=", id).LockForUpdate().First(ctx)
}

// recordFile runs inside media's transaction, so a file and its entry are saved
// together or not at all. Placing a cover is covered by the product's entry.
func recordFile(ctx context.Context, e media.Event) error {
	if e.Kind != media.EventAdded && e.Kind != media.EventDeleted {
		return nil
	}
	p, err := current(ctx)
	if err != nil {
		return err
	}
	if p.ID == 0 {
		return fmt.Errorf("%w: save the product first", media.ErrNotFound)
	}
	name, subject := "product.file_added", p.subject()
	if e.Kind == media.EventDeleted {
		name = "product.file_deleted"
	}
	_, err = laravelactivity.From(ctx).Record(ctx, activity.Actor{Type: e.Actor.Type, ID: e.Actor.ID}, activity.RecordInput{
		Event: name, Subject: &subject, Context: map[string]any{"file": e.Asset.Filename},
	})
	return err
}

// AnnounceProduct publishes a product in a worker. EntryID and At are part of
// the job, so a second delivery finds the announcement and does nothing.
type AnnounceProduct struct {
	ProductID int64
	EntryID   activity.EntryID
	At        time.Time
}

func (AnnounceProduct) JobOptions() queue.Options { return queue.Options{Tries: 3} }

func (j AnnounceProduct) Handle(ctx context.Context) error {
	worker := activity.System("announcer")
	ctx = laravelactivity.WithActor(ctx, worker)
	return db.Transaction(ctx, func(ctx context.Context) error {
		p, err := lockProduct(ctx, j.ProductID)
		if err != nil {
			return err
		}
		if _, err := laravelactivity.From(ctx).Find(ctx, worker, j.EntryID); !errors.Is(err, activity.ErrNotFound) {
			return err
		}
		if err := model.Update(ctx, &p, db.Values{"status": "published"}); err != nil {
			return err
		}
		subject := p.subject()
		_, err = laravelactivity.From(ctx).Record(ctx, worker, activity.RecordInput{
			ID: j.EntryID, OccurredAt: j.At, Event: "product.announced", Subject: &subject,
			Context: map[string]any{"channel": "newsletter"},
		})
		return err
	})
}
