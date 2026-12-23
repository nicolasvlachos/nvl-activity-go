// Package present turns entries into sentences and labels for people. The
// result encodes as JSON for a frontend, and holds plain text, never HTML.
package present

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

// Name is how a subject or an actor is shown.
type Name struct {
	Label string
	// URL is optional.
	URL string
}

// Names finds the names for the IDs of one type. It is called at most once per
// page and type, however many entries share it. Leave out what does not exist,
// and what the reader may not see: it is shown as its type and ID.
type Names func(ctx context.Context, ids []string) (map[string]Name, error)

// Field says how to show a change or context field. Every part is optional.
type Field struct {
	// Label defaults to the field name in words.
	Label string
	// Type is for a field that holds the ID of another record, such as "user"
	// for assignee_id. The value is then shown as the name from Names.
	Type string
	// Format gets any value except null, "" and a redacted one.
	Format Format
}

// Config sets up a Presenter. Only Events is required.
type Config struct {
	// Events is the catalog that the service uses.
	Events []activity.Event
	// Sentences replaces the sentence for an event, such as
	// "order.shipped": "{actor} shipped {subject}[ with {carrier}]".
	// See Phrases for the syntax. Fields of the event can be used too. A change
	// shows its new value, or in an event ending in ".deleted" its last one.
	Sentences map[string]string
	Fields    map[string]Field
	// Names is keyed by type: of a subject, an actor or a Field. Actors made with
	// activity.System have the type "system".
	Names map[string]Names
	// Types gives a word for a type, such as "team_member": "colleague". It
	// defaults to the type in words.
	Types map[string]string
	// Phrases defaults to English().
	Phrases *Phrases
}

// Ref is a named subject or actor.
type Ref struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

// Part is a piece of the sentence. Kind is "actor", "subject", "field" or
// "value", or empty for the words between them.
type Part struct {
	Kind string `json:"kind,omitempty"`
	Text string `json:"text"`
}

// Change is one changed field. Old and New are blank when nothing was stored,
// and both are when Hidden.
type Change struct {
	Field  string `json:"field"`
	Label  string `json:"label"`
	Old    string `json:"old"`
	New    string `json:"new"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Detail is one context field. Value is blank when nothing was stored, or when
// Hidden.
type Detail struct {
	Field  string `json:"field"`
	Label  string `json:"label"`
	Value  string `json:"value"`
	Hidden bool   `json:"hidden,omitempty"`
}

// Item is an entry for people. The texts of Parts add up to Text.
type Item struct {
	ID      activity.EntryID `json:"id"`
	Event   string           `json:"event"`
	At      time.Time        `json:"at"`
	Text    string           `json:"text"`
	Parts   []Part           `json:"parts"`
	Actor   Ref              `json:"actor"`
	Subject *Ref             `json:"subject,omitempty"`
	Changes []Change         `json:"changes"`
	Details []Detail         `json:"details"`
}

// Presenter is safe for concurrent use. Make one for each language.
type Presenter struct {
	c         Config
	phrases   phrases
	sentences map[string]sentence
}

// New checks the configuration, so a mistyped name is found at startup.
func New(c Config) (*Presenter, error) {
	if c.Phrases == nil {
		english := English()
		c.Phrases = &english
	} else {
		own := *c.Phrases
		c.Phrases = &own
	}
	c.Fields, c.Names, c.Types = maps.Clone(c.Fields), maps.Clone(c.Names), maps.Clone(c.Types)
	p := &Presenter{c: c, sentences: map[string]sentence{}}
	var err error
	if p.phrases, err = c.Phrases.parse(); err != nil {
		return nil, err
	}
	declared := map[string]bool{}
	events := map[string]activity.Event{}
	for _, e := range c.Events {
		events[e.Name] = e
		for _, f := range slices.Concat(e.ChangeFields, e.ContextFields) {
			declared[f] = true
		}
	}
	for name, text := range c.Sentences {
		e, ok := events[name]
		if !ok {
			return nil, invalid("a sentence is given for event %q, which is not in Events", name)
		}
		usable := []string{"actor", "subject", "event"}
		for _, f := range slices.Concat(e.ChangeFields, e.ContextFields) {
			if !slices.Contains(e.Redact, f) {
				usable = append(usable, f)
			}
		}
		if p.sentences[name], err = parse(text, usable); err != nil {
			return nil, invalid("the sentence for %s: %v", name, err)
		}
	}
	for name, f := range c.Fields {
		if !declared[name] {
			return nil, invalid("field %q is not declared by any event", name)
		}
		if f.Type != "" && c.Names[f.Type] == nil {
			return nil, invalid("field %q has the type %q, which is not in Names", name, f.Type)
		}
	}
	for kind, names := range c.Names {
		if names == nil {
			return nil, invalid("Names has no function for %q", kind)
		}
	}
	return p, nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{activity.ErrInvalid}, args...)...)
}

// List presents entries about different subjects: "Ana renamed Desk lamp".
func (p *Presenter) List(ctx context.Context, entries []activity.Entry) ([]Item, error) {
	return p.present(ctx, entries, false)
}

// Timeline presents entries for the page of their subject, whose name the
// sentences leave out where they can.
func (p *Presenter) Timeline(ctx context.Context, entries []activity.Entry) ([]Item, error) {
	return p.present(ctx, entries, true)
}

func (p *Presenter) present(ctx context.Context, entries []activity.Entry, implied bool) ([]Item, error) {
	names, err := p.names(ctx, entries)
	if err != nil {
		return nil, err
	}
	out := make([]Item, len(entries))
	for i, e := range entries {
		out[i] = p.item(e, names, implied)
	}
	return out, nil
}

type key struct{ kind, id string }

func (p *Presenter) names(ctx context.Context, entries []activity.Entry) (map[key]Name, error) {
	wanted := map[string]map[string]bool{}
	add := func(kind, id string) {
		if p.c.Names[kind] == nil {
			return
		}
		if wanted[kind] == nil {
			wanted[kind] = map[string]bool{}
		}
		wanted[kind][id] = true
	}
	for _, e := range entries {
		add(e.Actor.Type, e.Actor.ID)
		if e.Subject != nil {
			add(e.Subject.Type, e.Subject.ID)
		}
		for _, c := range e.Changes {
			for _, raw := range []json.RawMessage{c.Old, c.New} {
				if id, ok := p.recordID(c.Field, raw); ok {
					add(p.c.Fields[c.Field].Type, id)
				}
			}
		}
		for field, raw := range e.Context {
			if id, ok := p.recordID(field, raw); ok {
				add(p.c.Fields[field].Type, id)
			}
		}
	}
	found := map[key]Name{}
	for _, kind := range slices.Sorted(maps.Keys(wanted)) {
		names, err := p.c.Names[kind](ctx, slices.Sorted(maps.Keys(wanted[kind])))
		if err != nil {
			return nil, fmt.Errorf("activity: names for %s: %w", kind, err)
		}
		for id, name := range names {
			if name.Label = clean(name.Label); name.Label != "" {
				found[key{kind, id}] = name
			}
		}
	}
	return found, nil
}

// ref returns whether a real name was found, too.
func (p *Presenter) ref(kind, id string, names map[key]Name) (Ref, bool) {
	name, ok := names[key{kind, id}]
	if !ok {
		name.Label = p.word(kind) + " " + shorten(id)
	}
	return Ref{Type: kind, ID: id, Label: name.Label, URL: name.URL}, ok
}

// recordID reads a value that is the ID of another record: a string or a number.
func (p *Presenter) recordID(field string, raw json.RawMessage) (string, bool) {
	if p.c.Fields[field].Type == "" || empty(raw) || hidden(raw) {
		return "", false
	}
	if raw[0] != '"' {
		return string(raw), raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9'
	}
	var id string
	return id, json.Unmarshal(raw, &id) == nil
}

func (p *Presenter) word(kind string) string {
	if w := p.c.Types[kind]; w != "" {
		return w
	}
	return words(kind)
}

func (p *Presenter) item(e activity.Entry, names map[key]Name, implied bool) Item {
	it := Item{ID: e.ID, Event: e.Event, At: e.OccurredAt, Changes: []Change{}, Details: []Detail{}}
	actor, found := p.ref(e.Actor.Type, e.Actor.ID, names)
	it.Actor = actor
	named := map[string]bool{"actor": found, "value": true} // what keeps its own spelling
	v := values{"actor": {Kind: "actor", Text: actor.Label}, "event": {Text: words(strings.ReplaceAll(e.Event, ".", " "))}}
	if e.Subject != nil {
		subject, found := p.ref(e.Subject.Type, e.Subject.ID, names)
		it.Subject = &subject
		if implied {
			v[impliedSubject] = Part{Kind: "subject", Text: fill(p.c.Phrases.ThisSubject, "type", p.word(e.Subject.Type))}
		} else {
			v["subject"] = Part{Kind: "subject", Text: subject.Label}
			named["subject"] = found
		}
	}
	for _, c := range e.Changes {
		change := Change{Field: c.Field, Label: p.label(c.Field), Hidden: hidden(c.Old) || hidden(c.New)}
		if !change.Hidden {
			change.Old, change.New = p.value(c.Field, c.Old, names), p.value(c.Field, c.New, names)
			if strings.HasSuffix(e.Event, ".deleted") && change.New == "" {
				v.field(c.Field, change.Old) // what the record had
			} else {
				v.field(c.Field, change.New)
			}
		}
		it.Changes = append(it.Changes, change)
	}
	for _, field := range slices.Sorted(maps.Keys(e.Context)) {
		d := Detail{Field: field, Label: p.label(field), Hidden: hidden(e.Context[field])}
		if !d.Hidden {
			d.Value = p.value(field, e.Context[field], names)
			v.field(field, d.Value)
		}
		it.Details = append(it.Details, d)
	}
	s, ok := p.sentences[e.Event]
	if !ok {
		s = p.usual(e, it, v)
	}
	it.Parts = s.render(v, p.c.Phrases.Empty)
	if len(it.Parts) > 0 && !named[it.Parts[0].Kind] {
		it.Parts[0].Text = capital(it.Parts[0].Text)
	}
	for _, part := range it.Parts {
		it.Text += part.Text
	}
	return it
}

// usual picks the sentence for an event that has none of its own.
func (p *Presenter) usual(e activity.Entry, it Item, v values) sentence {
	switch _, verb, _ := cutLast(e.Event); {
	case e.Subject == nil && verb != "updated":
		return p.phrases.other
	case verb == "created":
		return p.phrases.created
	case verb == "deleted":
		return p.phrases.deleted
	case verb == "restored":
		return p.phrases.restored
	case verb != "updated" || len(it.Changes) == 0:
		return p.phrases.other
	}
	if len(it.Changes) > 1 {
		labels := make([]string, len(it.Changes))
		for i, c := range it.Changes {
			labels[i] = c.Label
		}
		v["fields"] = Part{Kind: "field", Text: p.join(labels)}
		return p.phrases.changedMany
	}
	c, raw := it.Changes[0], e.Changes[0]
	v["field"] = Part{Kind: "field", Text: c.Label}
	v["old"], v["new"] = Part{Kind: "value", Text: c.Old}, Part{Kind: "value", Text: c.New}
	switch {
	case c.Hidden:
		return p.phrases.changedHidden
	case empty(raw.New):
		return p.phrases.cleared
	case empty(raw.Old):
		return p.phrases.set
	}
	return p.phrases.changed
}

// join names up to four fields, or three and how many more.
func (p *Presenter) join(labels []string) string {
	n := len(labels)
	shown, last := labels[:n-1], labels[n-1]
	if n > 4 {
		shown, last = labels[:3], fill(p.c.Phrases.More, "count", fmt.Sprint(n-3))
	}
	return strings.Join(shown, ", ") + p.c.Phrases.And + last
}

func (p *Presenter) label(field string) string {
	if l := p.c.Fields[field].Label; l != "" {
		return l
	}
	return words(field)
}

func (p *Presenter) value(field string, raw json.RawMessage, names map[key]Name) string {
	if empty(raw) {
		return ""
	}
	if id, ok := p.recordID(field, raw); ok {
		record, _ := p.ref(p.c.Fields[field].Type, id, names)
		return record.Label
	}
	if f := p.c.Fields[field].Format; f != nil {
		if s, ok := f(raw); ok {
			return clean(s)
		}
	}
	return p.plain(raw)
}
