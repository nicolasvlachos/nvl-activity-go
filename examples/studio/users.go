package main

import (
	"context"
	"errors"
)

// user is one of two sample accounts, which share a generated password.
type user struct{ id, digest string }

func (u user) AuthIdentifier() string  { return u.id }
func (u user) AuthPassword() string    { return u.digest }
func (user) AuthRememberToken() string { return "" }

type directory struct{ digest string }

func (d directory) Find(_ context.Context, id string) (*user, error) {
	if id == "editor" || id == "viewer" {
		return &user{id, d.digest}, nil
	}
	return nil, nil
}
func (d directory) FindForLogin(ctx context.Context, id string) (*user, error) {
	return d.Find(ctx, id)
}
func (d directory) FindByEmail(ctx context.Context, id string) (*user, error) { return d.Find(ctx, id) }

var errFixed = errors.New("the sample accounts cannot change")

func (directory) UpdatePassword(context.Context, *user, string) error      { return errFixed }
func (directory) UpdateRememberToken(context.Context, *user, string) error { return errFixed }
