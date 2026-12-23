package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"html/template"
	"net/url"
	"strconv"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/present"
	laravelactivity "github.com/nicolasvlachos/nvl-activity-go/adapters/laravel"
	laravelmedia "github.com/nicolasvlachos/nvl-media/adapters/laravel"
	"github.com/nicolasvlachos/nvl-media/media"
	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))

type view struct {
	User, Error string
	Product     Product
	Images      []media.PlacedMedia
	Entries     []present.Item
	Older       string
}

// site holds what the pages need beyond the request.
type site struct{ text *present.Presenter }

func (s site) pages(r *routing.Router) {
	r.Get("/", func(req *web.Request) *web.Response { return s.show(req, 200, "") })
	r.Post("/login", func(req *web.Request) *web.Response {
		if auth.Attempt(req, req.PostFormValue("user"), req.PostFormValue("password"), false) != nil {
			return s.show(req, 403, "That account and password do not match.")
		}
		return web.Redirect("/")
	})
	r.Post("/logout", func(req *web.Request) *web.Response {
		if err := auth.Logout(req); err != nil {
			return web.Fail(err)
		}
		return web.Redirect("/")
	})
	s.change(r, "/product", func(ctx context.Context, req *web.Request, p *Product) error {
		price, err := strconv.ParseInt(req.PostFormValue("price"), 10, 64)
		if err != nil || price < 0 || req.PostFormValue("name") == "" {
			return errInput
		}
		// Save rereads the stored row, so the recorded old values are exact.
		p.Name, p.Price, p.Status = req.PostFormValue("name"), price, "draft"
		if note := req.PostFormValue("note"); note != "" {
			p.Note = crypt.NewEncrypted(note)
		}
		if p.ID == 0 {
			return model.Create(ctx, p)
		}
		return model.Save(ctx, p)
	})
	s.change(r, "/product/cover", func(ctx context.Context, req *web.Request, p *Product) error {
		asset, err := media.ParseAssetID(req.PostFormValue("asset"))
		if err != nil || p.ID == 0 {
			return errInput
		}
		return setCover(ctx, p.ID, asset)
	})
	s.change(r, "/product/announce", func(ctx context.Context, _ *web.Request, p *Product) error {
		if p.ID == 0 || auth.ID(ctx) != editor.ID {
			return activity.ErrForbidden
		}
		_, err := queue.Dispatch(ctx, AnnounceProduct{ProductID: p.ID, EntryID: activity.NewEntryID(), At: time.Now()})
		return err
	})
}

var errInput = errors.New("check the values and try again")

// change runs one form action on the product and goes back to the page.
func (s site) change(r *routing.Router, path string, action func(context.Context, *web.Request, *Product) error) {
	r.Post(path, func(req *web.Request) *web.Response {
		if !auth.Check(req.Context()) {
			return web.Redirect("/")
		}
		p, err := current(req.Context())
		if err == nil {
			err = action(req.Context(), req, &p)
		}
		switch {
		case err == nil:
			return web.Redirect("/")
		case errors.Is(err, activity.ErrForbidden), errors.Is(err, media.ErrForbidden):
			return s.show(req, 403, "You may look, but not change anything. Nothing was saved.")
		case errors.Is(err, errInput), errors.Is(err, media.ErrNotFound):
			return s.show(req, 422, "Check the values and try again. Nothing was saved.")
		}
		return web.Fail(err)
	})
}

// current returns the stored product, or an empty one before the first save.
func current(ctx context.Context) (Product, error) {
	p, err := model.Query[Product]().OrderBy("id").First(ctx)
	var missing *db.NotFoundError
	if errors.As(err, &missing) {
		return Product{}, nil
	}
	return p, err
}

func (s site) show(req *web.Request, status int, message string) *web.Response {
	ctx := req.Context()
	v := view{User: auth.ID(ctx), Error: message}
	if v.User != "" {
		if err := s.load(ctx, &v, req.URL.Query().Get("before")); err != nil {
			if errors.Is(err, activity.ErrInvalid) {
				return web.Redirect("/") // a broken or outdated cursor
			}
			return web.Fail(err)
		}
	}
	var out bytes.Buffer
	if err := page.Execute(&out, v); err != nil {
		return web.Fail(err)
	}
	return web.HTML(out.String()).WithStatus(status)
}

func (s site) load(ctx context.Context, v *view, cursor string) error {
	var err error
	if v.Product, err = current(ctx); err != nil || v.Product.ID == 0 {
		return err
	}
	service, err := laravelmedia.Resolve(ctx)
	if err != nil {
		return err
	}
	actor, err := currentActor(ctx)
	if err != nil {
		return err
	}
	v.Images, err = service.ListSlotMedia(ctx, media.Actor{Type: actor.Type, ID: actor.ID}, productOwner, "gallery")
	if err != nil {
		return err
	}
	entries, err := laravelactivity.From(ctx).Timeline(ctx, actor, v.Product.subject(), activity.PageInput{Limit: 10, Cursor: cursor})
	if err != nil {
		return err
	}
	if v.Entries, err = s.text.Timeline(ctx, entries.Entries); err != nil {
		return err
	}
	if entries.Next != "" {
		v.Older = "?before=" + url.QueryEscape(entries.Next)
	}
	return nil
}
