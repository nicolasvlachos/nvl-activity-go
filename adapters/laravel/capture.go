package laravelactivity

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	laravel "go.laravel.com"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

// Hooks makes Laravel Go write a model inside a transaction, so that a failed
// activity entry also undoes the change. Embed it in every captured model.
// A model may define its own version of any of the methods.
type Hooks struct{}

func (*Hooks) Creating(context.Context) error            { return nil }
func (*Hooks) Updating(context.Context, db.Values) error { return nil }
func (*Hooks) Deleting(context.Context) error            { return nil }

// ModelOptions says how changes to a model are recorded.
type ModelOptions[T any] struct {
	// SubjectType is stored in every entry. Keep it when you rename T.
	SubjectType string
	// SubjectID defaults to the model's id column.
	SubjectID func(T) string
	// Created, Updated, Deleted and Restored name catalog events. An empty
	// name turns off that operation. In a model with a deleted_at column,
	// setting it counts as Deleted and clearing it as Restored.
	Created, Updated, Deleted, Restored string
	// Fields lists the columns to record.
	Fields []string
	// Context adds values to every entry, such as the request ID. It is
	// optional, and the events must declare its fields in ContextFields.
	Context func(context.Context, T) map[string]any
}

// Capture is made by CaptureModel.
type Capture interface {
	check(events map[string]activity.Event) error
	model() reflect.Type
	listeners() []laravel.Listener
}

type hooked[T any] interface {
	*T
	model.CreatingHook
	model.UpdatingHook
	model.DeletingHook
}

// CaptureModel records single-model writes of T. T must embed Hooks or
// implement all three hooks itself.
func CaptureModel[T any, P hooked[T]](o ModelOptions[T]) Capture {
	o.Fields = slices.Clone(o.Fields)
	return capture[T]{o}
}

type capture[T any] struct{ ModelOptions[T] }

func (c capture[T]) model() reflect.Type { return reflect.TypeFor[T]() }

func (c capture[T]) check(events map[string]activity.Event) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("%w: capture of %s: %s", activity.ErrInvalid, c.model(), fmt.Sprintf(format, args...))
	}
	columns := db.Fields(c.model())
	has := func(name string) bool {
		return slices.ContainsFunc(columns, func(f db.Field) bool { return f.Column == name })
	}
	if c.SubjectType == "" {
		return fail("set SubjectType")
	}
	if c.SubjectID == nil && !has("id") {
		return fail("the model has no column id, so set SubjectID")
	}
	if c.Created+c.Updated+c.Deleted+c.Restored == "" {
		return fail("name at least one event")
	}
	if has(deletedAt) && c.Deleted != "" && c.Restored == "" {
		return fail("the model has a column deleted_at, so set Restored too")
	}
	if c.Restored != "" && !has(deletedAt) {
		return fail("Restored needs a column deleted_at")
	}
	if c.Updated != "" && len(c.Fields) == 0 {
		return fail("updates need Fields")
	}
	for i, name := range c.Fields {
		if slices.Contains(c.Fields[:i], name) {
			return fail("field %s is listed twice", name)
		}
		if !has(name) {
			return fail("the model has no column %s", name)
		}
	}
	// The old state is a shallow copy, so Laravel sees no change behind a pointer.
	for _, f := range columns {
		if (f.Column == deletedAt || slices.Contains(c.Fields, f.Column)) && behindPointer(c.model(), f.Index) {
			return fail("column %s is in a struct embedded by pointer, whose updates cannot be seen; embed the struct itself", f.Column)
		}
	}
	for _, name := range []string{c.Created, c.Updated, c.Deleted, c.Restored} {
		if name == "" {
			continue
		}
		event, ok := events[name]
		if !ok {
			return fail("event %s is not in the catalog", name)
		}
		if !slices.Contains(event.SubjectTypes, c.SubjectType) {
			return fail("event %s does not allow subject type %s", name, c.SubjectType)
		}
		if c.Context != nil && len(event.ContextFields) == 0 {
			return fail("event %s declares no ContextFields for Context", name)
		}
		for _, field := range c.Fields {
			if !slices.Contains(event.ChangeFields, field) {
				return fail("event %s does not declare field %s", name, field)
			}
			if c.encrypted(columns, field) && !slices.Contains(event.Redact, field) {
				return fail("event %s must redact encrypted column %s", name, field)
			}
		}
	}
	return nil
}

func (c capture[T]) encrypted(columns []db.Field, name string) bool {
	i := slices.IndexFunc(columns, func(f db.Field) bool { return f.Column == name })
	t := c.model().FieldByIndex(columns[i].Index).Type
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	// Laravel decrypts every type with this method, not only crypt.Encrypted.
	return reflect.PointerTo(t).Implements(reflect.TypeFor[interface {
		Decrypt(*crypt.Encrypter, string) error
	}]())
}

func behindPointer(t reflect.Type, index []int) bool {
	for _, i := range index[:len(index)-1] {
		if t = t.Field(i).Type; t.Kind() == reflect.Pointer {
			return true
		}
	}
	return false
}

// onlyNewKey reports whether a crypt.Encrypted column holds the same value as
// before and was only encrypted again after a key rotation.
func onlyNewKey(before, after any) bool {
	a, b := reflect.Indirect(reflect.ValueOf(before)), reflect.Indirect(reflect.ValueOf(after))
	if !a.IsValid() || !b.IsValid() || a.Type() != b.Type() {
		return false
	}
	if _, ok := a.Interface().(interface{ UsesPreviousKey() bool }); !ok {
		return false
	}
	return reflect.DeepEqual(a.FieldByName("Value").Interface(), b.FieldByName("Value").Interface())
}

func (c capture[T]) listeners() []laravel.Listener {
	var out []laravel.Listener
	if c.Created != "" {
		out = append(out, laravel.ListenAtDispatch(func(ctx context.Context, e model.Created[T]) error {
			return c.record(ctx, c.Created, e.Model, c.snapshot(e.Model, func(v any) activity.Change { return activity.Change{New: v} }))
		}))
	}
	if c.Updated+c.Deleted+c.Restored != "" {
		out = append(out, laravel.ListenAtDispatch(func(ctx context.Context, e model.Updated[T]) error {
			event := c.Updated
			softly := ""
			if at, ok := e.Changed(deletedAt); ok {
				if was, is := !null(at.Old), !null(at.New); !was && is {
					softly = c.Deleted
				} else if was && !is {
					softly = c.Restored
				}
			}
			if softly != "" {
				event = softly
			}
			var changes []activity.Change
			for _, change := range e.Changes {
				if slices.Contains(c.Fields, change.Column) && !onlyNewKey(change.Old, change.New) {
					changes = append(changes, activity.Change{Field: change.Column, Old: change.Old, New: change.New})
				}
			}
			if event == "" || len(changes) == 0 && softly == "" {
				return nil
			}
			return c.record(ctx, event, e.Model, changes)
		}))
	}
	if c.Deleted != "" {
		out = append(out, laravel.ListenAtDispatch(func(ctx context.Context, e model.Deleted[T]) error {
			return c.record(ctx, c.Deleted, e.Model, c.snapshot(e.Model, func(v any) activity.Change { return activity.Change{Old: v} }))
		}))
	}
	return out
}

const deletedAt = "deleted_at"

func null(v any) bool {
	if v == nil {
		return true
	}
	if r := reflect.ValueOf(v); r.Kind() == reflect.Pointer && r.IsNil() {
		return true
	}
	if v, ok := v.(driver.Valuer); ok { // such as sql.NullTime
		value, err := v.Value()
		return err == nil && value == nil
	}
	return false
}

func (c capture[T]) id(m T) string {
	if c.SubjectID != nil {
		return c.SubjectID(m)
	}
	key := reflect.ValueOf(model.Keys([]T{m})[0])
	if key.Kind() == reflect.Pointer && !key.IsNil() {
		key = key.Elem()
	}
	return fmt.Sprint(key.Interface())
}

func (c capture[T]) snapshot(m T, side func(any) activity.Change) []activity.Change {
	v := reflect.ValueOf(&m).Elem()
	var out []activity.Change
	for _, f := range db.Fields(c.model()) {
		if slices.Contains(c.Fields, f.Column) {
			change := side(f.Value(v).Interface())
			change.Field = f.Column
			out = append(out, change)
		}
	}
	return out
}

func (c capture[T]) record(ctx context.Context, event string, m T, changes []activity.Change) error {
	if !db.InTransaction(ctx) {
		return errors.New("nvl activity: a captured write must run in a transaction")
	}
	actor, err := ActorFrom(ctx)
	if err != nil {
		return err
	}
	in := activity.RecordInput{Event: event, Subject: &activity.Subject{Type: c.SubjectType, ID: c.id(m)},
		Changes: changes, BatchID: batchFrom(ctx)}
	if c.Context != nil {
		in.Context = c.Context(ctx, m)
	}
	_, err = From(ctx).Record(ctx, actor, in)
	return err
}
