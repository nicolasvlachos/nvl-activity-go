package main

import (
	"context"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/present"
	laravelmedia "github.com/nicolasvlachos/nvl-media/adapters/laravel"
	"github.com/nicolasvlachos/nvl-media/media"
)

// newText turns activity entries into sentences for the page.
func newText(events []activity.Event) (*present.Presenter, error) {
	return present.New(present.Config{
		Events: events,
		Sentences: map[string]string{
			"product.announced":    "{actor} announced {subject}[ in the {channel}]",
			"product.file_added":   "{actor} added the file {file}",
			"product.file_deleted": "{actor} deleted the file {file}",
		},
		Fields: map[string]present.Field{
			"price":  {Format: present.Money("€", "")},
			"status": {Format: present.Choice(map[string]string{"draft": "Draft", "published": "Published"})},
			"note":   {Label: "private note"},
			"cover":  {Type: "image"},
		},
		Names: map[string]present.Names{
			"user":   fixedNames(map[string]string{"editor": "Editor", "viewer": "Viewer"}),
			"system": fixedNames(map[string]string{"announcer": "The announcement worker"}),
			"image":  imageNames,
		},
	})
}

func fixedNames(labels map[string]string) present.Names {
	return func(context.Context, []string) (map[string]present.Name, error) {
		out := map[string]present.Name{}
		for id, label := range labels {
			out[id] = present.Name{Label: label}
		}
		return out, nil
	}
}

// imageNames finds the file names of covers with one query.
func imageNames(ctx context.Context, ids []string) (map[string]present.Name, error) {
	service, err := laravelmedia.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	actor, err := currentActor(ctx)
	if err != nil {
		return nil, err
	}
	images, err := service.ListSlotMedia(ctx, media.Actor{Type: actor.Type, ID: actor.ID}, productOwner, "gallery")
	if err != nil {
		return nil, err
	}
	out := map[string]present.Name{}
	for _, id := range ids {
		out[id] = present.Name{Label: "a removed image"}
	}
	for _, image := range images {
		out[string(image.Asset.ID)] = present.Name{Label: image.Asset.Filename}
	}
	return out, nil
}
