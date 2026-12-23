package present_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/present"
)

var (
	ana   = activity.Actor{Type: "user", ID: "1"}
	lamp  = activity.Subject{Type: "product", ID: "7"}
	catal = []activity.Event{
		{Name: "product.created", SubjectTypes: []string{"product"}, ChangeFields: []string{"name"}},
		{Name: "product.updated", SubjectTypes: []string{"product"}, ChangeFields: []string{"name", "price", "status", "note", "onSale", "tags"}, Redact: []string{"note"}},
		{Name: "product.shipped", SubjectTypes: []string{"product"}, ContextFields: []string{"carrier", "actor", "pin"}, Redact: []string{"pin"}},
		{Name: "app.started", NoSubject: true},
	}
)

func change(field, before, after string) activity.StoredChange {
	return activity.StoredChange{Field: field, Old: json.RawMessage(before), New: json.RawMessage(after)}
}

func entry(event string, changes ...activity.StoredChange) activity.Entry {
	return activity.Entry{ID: "00000000-0000-4000-8000-000000000001", Event: event, Subject: &lamp, Actor: ana, Changes: changes,
		OccurredAt: time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)}
}

func fixed(names map[string]string) present.Names {
	return func(_ context.Context, ids []string) (map[string]present.Name, error) {
		out := map[string]present.Name{}
		for _, id := range ids {
			out[id] = present.Name{Label: names[id]}
		}
		return out, nil
	}
}

func config() present.Config {
	return present.Config{Events: catal,
		Fields: map[string]present.Field{"price": {Format: present.Money("€", "")}, "note": {Label: "private note"},
			"status": {Format: present.Choice(map[string]string{"draft": "Draft", "live": "Published"})}},
		Names: map[string]present.Names{"user": fixed(map[string]string{"1": "ana"}), "product": fixed(map[string]string{"7": "iLamp"})},
	}
}

func presenter(t *testing.T, c present.Config) *present.Presenter {
	t.Helper()
	p, err := present.New(c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// texts returns the sentence for a mixed list and for the subject's timeline.
func texts(t *testing.T, p *present.Presenter, e activity.Entry) (string, string) {
	t.Helper()
	list, err := p.List(t.Context(), []activity.Entry{e})
	if err != nil {
		t.Fatal(err)
	}
	timeline, err := p.Timeline(t.Context(), []activity.Entry{e})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range []present.Item{list[0], timeline[0]} {
		joined := ""
		for _, part := range it.Parts {
			joined += part.Text
		}
		if joined != it.Text {
			t.Errorf("parts %q do not add up to %q", joined, it.Text)
		}
	}
	return list[0].Text, timeline[0].Text
}

func TestSentences(t *testing.T) {
	c := config()
	c.Sentences = map[string]string{"product.shipped": "{subject} was shipped by {actor}[ with {carrier}]"}
	p := presenter(t, c)
	started := entry("app.started")
	started.Subject, started.Actor = nil, activity.System("scheduler")
	shipped := func(context map[string]json.RawMessage) activity.Entry {
		e := entry("product.shipped")
		e.Context = context
		return e
	}
	stranger := entry("product.created")
	stranger.Actor = activity.Actor{Type: "teamMember", ID: "9"}
	for _, c := range []struct {
		e              activity.Entry
		list, timeline string
	}{
		{entry("product.created", change("name", `null`, `"Lamp"`)), "ana created iLamp", "ana created this product"},
		{entry("product.updated", change("price", `490000`, `-5`)), "ana changed the price of iLamp from €4,900.00 to -€0.05", "ana changed the price from €4,900.00 to -€0.05"},
		{entry("product.updated", change("status", `"draft"`, `"live"`)), "ana changed the status of iLamp from Draft to Published", "ana changed the status from Draft to Published"},
		{entry("product.updated", change("name", `null`, `"Lamp"`)), "ana set the name of iLamp to Lamp", "ana set the name to Lamp"},
		{entry("product.updated", change("name", `"Lamp"`, `""`)), "ana cleared the name of iLamp", "ana cleared the name"},
		{entry("product.updated", change("note", `null`, `"[redacted]"`)), "ana changed the private note of iLamp", "ana changed the private note"},
		{entry("product.updated", change("onSale", `false`, `true`)), "ana changed the on sale of iLamp from no to yes", "ana changed the on sale from no to yes"},
		{entry("product.updated", change("tags", `["a","b"]`, `["b",null,2]`)), "ana changed the tags of iLamp from a, b to b, empty, 2", "ana changed the tags from a, b to b, empty, 2"},
		{entry("product.updated", change("name", `""`, `"a"`), change("price", `1`, `2`)), "ana changed the name and price of iLamp", "ana changed the name and price"},
		{entry("product.updated", change("name", `1`, `2`), change("price", `1`, `2`), change("status", `1`, `2`), change("tags", `1`, `2`)),
			"ana changed the name, price, status and tags of iLamp", "ana changed the name, price, status and tags"},
		{entry("product.updated", change("name", `1`, `2`), change("note", `1`, `2`), change("onSale", `1`, `2`), change("price", `1`, `2`), change("tags", `1`, `2`)),
			"ana changed the name, private note, on sale and 2 more of iLamp", "ana changed the name, private note, on sale and 2 more"},
		{entry("product.restored"), "ana restored iLamp", "ana restored this product"},
		{entry("product.updated"), "Product updated by ana: iLamp", "Product updated by ana"},
		{entry("product.file_added"), "Product file added by ana: iLamp", "Product file added by ana"}, // no longer in the catalog
		{started, "App started by system scheduler", "App started by system scheduler"},
		{shipped(map[string]json.RawMessage{"carrier": json.RawMessage(`"Speedy"`), "actor": json.RawMessage(`"mallory"`)}), "iLamp was shipped by ana with Speedy", "This product was shipped by ana with Speedy"},
		{shipped(map[string]json.RawMessage{"carrier": json.RawMessage(`null`)}), "iLamp was shipped by ana", "This product was shipped by ana"},
		{stranger, "Team member 9 created iLamp", "Team member 9 created this product"},
	} {
		if list, timeline := texts(t, p, c.e); list != c.list || timeline != c.timeline {
			t.Errorf("%s:\n got %q and %q\nwant %q and %q", c.e.Event, list, timeline, c.list, c.timeline)
		}
	}
}

func TestMissingAndEmptyValues(t *testing.T) {
	c := config()
	c.Sentences = map[string]string{"product.shipped": "carrier: {carrier}"}
	p := presenter(t, c)
	e := entry("product.shipped")
	if got, _ := texts(t, p, e); got != "Carrier: …" {
		t.Errorf("not recorded: %q", got)
	}
	e.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`null`)}
	if got, _ := texts(t, p, e); got != "Carrier: empty" {
		t.Errorf("recorded as null: %q", got)
	}
}

// Mixed subject and actor types, and a type that is both, cost one lookup each.
func TestNamesAreLookedUpOncePerType(t *testing.T) {
	calls := map[string][]string{}
	named := func(kind string) present.Names {
		return func(_ context.Context, ids []string) (map[string]present.Name, error) {
			calls[kind] = append(calls[kind], strings.Join(ids, ","))
			return map[string]present.Name{"1": {Label: kind + " one", URL: "/" + kind + "/1"}}, nil
		}
	}
	c := config()
	c.Names = map[string]present.Names{"user": named("user"), "product": named("product"), "invoice": named("invoice"), "unused": named("unused")}
	var entries []activity.Entry
	for i := range 100 {
		e := entry("product.created")
		e.Subject = &activity.Subject{Type: []string{"product", "invoice", "user", "other"}[i%4], ID: fmt.Sprint(1 + i%8/4)}
		e.Actor.ID = fmt.Sprint(1 + i%3)
		entries = append(entries, e)
	}
	items, err := presenter(t, c).List(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string][]string{"user": {"1,2,3"}, "product": {"1,2"}, "invoice": {"1,2"}, "unused": nil} {
		if !slices.Equal(calls[kind], want) {
			t.Errorf("%s was asked for %q, want %q", kind, calls[kind], want)
		}
	}
	// The same ID under different types stays apart.
	want := []string{"user one created product one", "User 2 created invoice one", "User 3 created user one", "user one created other 1", "User 2 created product 2"}
	for i, w := range want {
		if items[i].Text != w {
			t.Errorf("entry %d: %q, want %q", i, items[i].Text, w)
		}
	}
	if items[0].Subject.URL != "/product/1" || items[0].Actor.URL != "/user/1" {
		t.Errorf("links: %+v %+v", items[0].Subject, items[0].Actor)
	}
}

func TestNameErrorsStopThePage(t *testing.T) {
	broken := errors.New("no database")
	c := config()
	c.Names["user"] = func(context.Context, []string) (map[string]present.Name, error) { return nil, broken }
	if _, err := presenter(t, c).List(t.Context(), []activity.Entry{entry("product.created")}); !errors.Is(err, broken) {
		t.Errorf("got %v", err)
	}
}

func TestJSON(t *testing.T) {
	e := entry("product.updated", change("note", `"[redacted]"`, `"[redacted]"`), change("price", `100`, `250`))
	e.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`"Speedy"`)}
	items, err := presenter(t, config()).Timeline(t.Context(), []activity.Entry{e})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.MarshalIndent(items[0], "", " ")
	want := `{
 "id": "00000000-0000-4000-8000-000000000001",
 "event": "product.updated",
 "at": "2026-12-22T13:00:00Z",
 "text": "ana changed the private note and price",
 "parts": [
  {
   "kind": "actor",
   "text": "ana"
  },
  {
   "text": " changed the "
  },
  {
   "kind": "field",
   "text": "private note and price"
  }
 ],
 "actor": {
  "type": "user",
  "id": "1",
  "label": "ana"
 },
 "subject": {
  "type": "product",
  "id": "7",
  "label": "iLamp"
 },
 "changes": [
  {
   "field": "note",
   "label": "private note",
   "old": "",
   "new": "",
   "hidden": true
  },
  {
   "field": "price",
   "label": "price",
   "old": "€1.00",
   "new": "€2.50"
  }
 ],
 "details": [
  {
   "field": "carrier",
   "label": "carrier",
   "value": "Speedy"
  }
 ]
}`
	if string(got) != want {
		t.Errorf("got %s", got)
	}
	none, err := presenter(t, config()).List(t.Context(), nil)
	if raw, _ := json.Marshal(none); err != nil || string(raw) != "[]" {
		t.Errorf("no entries: %s, %v", raw, err)
	}
}

func TestAnotherLanguage(t *testing.T) {
	bg := present.English()
	bg.Changed = "{actor} промени {field}[ на {subject}] от {old} на {new}"
	bg.ChangedMany = "{actor} промени {fields}[ на {subject}]"
	bg.And, bg.ThisSubject = " и ", "този {type}"
	c := config()
	c.Phrases = &bg
	c.Types = map[string]string{"product": "продукт"}
	c.Fields = map[string]present.Field{"price": {Label: "цената"}, "name": {Label: "името"}}
	p := presenter(t, c)
	bg.Changed = "changed afterwards"
	if got, _ := texts(t, p, entry("product.updated", change("price", `1`, `2`))); got != "ana промени цената на iLamp от 1 на 2" {
		t.Error(got)
	}
	if _, got := texts(t, p, entry("product.updated", change("name", `1`, `2`), change("price", `1`, `2`))); got != "ana промени името и цената" {
		t.Error(got)
	}
}

func TestEmptyValuesAreBlankInTheData(t *testing.T) {
	e := entry("product.updated", change("name", `null`, `"Lamp"`), change("tags", `["a"]`, `[]`))
	e.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`""`)}
	items, err := presenter(t, config()).Timeline(t.Context(), []activity.Entry{e})
	if err != nil {
		t.Fatal(err)
	}
	if c, d := items[0].Changes, items[0].Details; c[0].Old != "" || c[0].New != "Lamp" || c[1].Old != "a" || c[1].New != "" || d[0].Value != "" {
		t.Errorf("got %+v and %+v", c, d)
	}
}

func TestLongValues(t *testing.T) {
	p := presenter(t, config())
	long, _ := json.Marshal(strings.Repeat("я", 500) + "\n\x07")
	_, got := texts(t, p, entry("product.updated", change("name", `{"b":  1}`, string(long))))
	if want := `ana changed the name from {"b": 1} to ` + strings.Repeat("я", 79) + "…"; got != want {
		t.Errorf("got %q", got)
	}
}

// Fields that hold an ID are named in the same lookup as subjects and actors.
func TestFieldsThatNameRecords(t *testing.T) {
	var asked [][]string
	c := config()
	c.Fields = map[string]present.Field{"tags": {Label: "owner", Type: "user"}, "carrier": {Type: "user"}}
	c.Names["user"] = func(_ context.Context, ids []string) (map[string]present.Name, error) {
		asked = append(asked, ids)
		return map[string]present.Name{"1": {Label: "ana"}, "2": {Label: "boris"}, "b-3": {Label: "vera"}}, nil
	}
	p := presenter(t, c)
	shipped := entry("product.shipped")
	shipped.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`"b-3"`)}
	items, err := p.Timeline(t.Context(), []activity.Entry{
		entry("product.updated", change("tags", `2`, `"b-3"`)), entry("product.updated", change("tags", `null`, `404`)),
		entry("product.updated", change("tags", `"[redacted]"`, `null`)), entry("product.updated", change("tags", `true`, `2`)), shipped,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"ana changed the owner from boris to vera", "ana set the owner to user 404",
		"ana changed the owner", "ana changed the owner from yes to boris", "Product shipped by ana"} {
		if items[i].Text != want {
			t.Errorf("got %q, want %q", items[i].Text, want)
		}
	}
	if items[4].Details[0].Value != "vera" {
		t.Errorf("context: %+v", items[4].Details)
	}
	if len(asked) != 1 || !slices.Equal(asked[0], []string{"1", "2", "404", "b-3"}) {
		t.Errorf("asked for %q, want one lookup", asked)
	}
}

func TestHostileText(t *testing.T) {
	c := config()
	c.Names["user"] = fixed(map[string]string{"1": "ana\u202e\n\x00<b>"})
	value, _ := json.Marshal("\u2066evil\u202e {actor} [x]\x1b[31m <script>")
	e := entry("product.updated", change("name", `"a"`, string(value)))
	e.Subject = &activity.Subject{Type: "other", ID: "x\u202ey"}
	if got, _ := texts(t, presenter(t, c), e); got != "ana <b> changed the name of other xy from a to evil {actor} [x][31m <script>" {
		t.Errorf("got %q", got)
	}
}

func TestFormats(t *testing.T) {
	sofia := time.FixedZone("Sofia", 2*60*60)
	for _, c := range []struct {
		format   present.Format
		raw, out string
		ok       bool
	}{
		{present.Money("€", ""), `0`, "€0.00", true}, {present.Money("€", ""), `12`, "€0.12", true}, {present.Money("€", ""), `123`, "€1.23", true},
		{present.Money("€", ""), `99999`, "€999.99", true}, {present.Money("€", ""), `100000`, "€1,000.00", true}, {present.Money("", " лв."), `123456789`, "1,234,567.89 лв.", true},
		{present.Money("€", ""), `-1234`, "-€12.34", true}, {present.Money("€", ""), `1.5`, "", false}, {present.Money("€", ""), `"5"`, "", false},
		{present.Choice(map[string]string{"a": "A"}), `"a"`, "A", true}, {present.Choice(nil), `"b"`, "", false}, {present.Choice(nil), `1`, "", false},
		{present.Choice(map[string]string{"": "None"}), `1`, "", false}, {present.Choice(map[string]string{"": "None"}), `""`, "None", true},
		{present.Time("2 Jan 2006 15:04", nil), `"2026-12-22T13:00:00Z"`, "22 Dec 2026 13:00", true},
		{present.Time("15:04", sofia), `"2026-12-22T13:00:00Z"`, "15:00", true}, {present.Time("15:04", nil), `"soon"`, "", false},
	} {
		if out, ok := c.format(json.RawMessage(c.raw)); ok != c.ok || ok && out != c.out {
			t.Errorf("%s became %q, %v; want %q", c.raw, out, ok, c.out)
		}
	}
	// A value that a format does not understand is shown as it is.
	if _, got := texts(t, presenter(t, config()), entry("product.updated", change("price", `"free"`, `1.5`))); got != "ana changed the price from free to 1.5" {
		t.Error(got)
	}
}

func TestNewFindsMistakes(t *testing.T) {
	for want, change := range map[string]func(*present.Config){
		`"product.gone", which is not in Events`: func(c *present.Config) { c.Sentences = map[string]string{"product.gone": "x"} },
		`{carier} is unknown`:                    func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": "{actor} [{carier}]"} },
		`{pin} is unknown`:                       func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": "{pin}"} },
		`is not closed`:                          func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": "{actor"} },
		`has no opening bracket`:                 func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": "actor}"} },
		`cannot be nested`:                       func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": "[a[b]]"} },
		`it is empty`:                            func(c *present.Config) { c.Sentences = map[string]string{"product.shipped": ""} },
		`field "prise" is not declared`:          func(c *present.Config) { c.Fields = map[string]present.Field{"prise": {}} },
		`type "gone", which is not in Names`:     func(c *present.Config) { c.Fields = map[string]present.Field{"price": {Type: "gone"}} },
		`no function for "user"`:                 func(c *present.Config) { c.Names = map[string]present.Names{"user": nil} },
		`phrase Created: it is empty`:            func(c *present.Config) { c.Phrases = &present.Phrases{} },
		`phrase And is empty`:                    func(c *present.Config) { p := present.English(); p.And = ""; c.Phrases = &p },
		`phrase Created: {new} is unknown`:       func(c *present.Config) { p := present.English(); p.Created = "{new}"; c.Phrases = &p },
	} {
		c := config()
		change(&c)
		if _, err := present.New(c); !errors.Is(err, activity.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func FuzzPresent(f *testing.F) {
	f.Add([]byte(`"a"`), []byte(`[1,{"b":null}]`), "price")
	f.Add([]byte(`-0.0`), []byte(`{}`), "x\x00")
	p, err := present.New(config())
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, before, after []byte, field string) {
		for _, raw := range [][]byte{before, after} {
			if _, err := activity.Canonical(raw); err != nil {
				return
			}
		}
		items, err := p.List(t.Context(), []activity.Entry{entry("product.updated", activity.StoredChange{Field: field, Old: before, New: after})})
		if err != nil || strings.ContainsAny(items[0].Changes[0].New, "\n") {
			t.Fatal(items, err)
		}
	})
}

func BenchmarkTimeline(b *testing.B) {
	p, err := present.New(config())
	if err != nil {
		b.Fatal(err)
	}
	entries := make([]activity.Entry, 100)
	for i := range entries {
		entries[i] = entry("product.updated", change("price", `490000`, `590000`), change("status", `"draft"`, `"live"`))
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Timeline(b.Context(), entries); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDeletedRecordsKeepTheirName(t *testing.T) {
	c := config()
	c.Events = append(c.Events, activity.Event{Name: "product.deleted", SubjectTypes: []string{"product"}, ChangeFields: []string{"name", "price"}})
	c.Sentences = map[string]string{"product.deleted": "{actor} deleted {name}"}
	if got, _ := texts(t, presenter(t, c), entry("product.deleted", change("name", `"Lamp"`, `null`), change("price", `100`, `null`))); got != "ana deleted Lamp" {
		t.Errorf("got %q", got)
	}
}

func TestRedactedFieldNamedLikeAPlaceholder(t *testing.T) {
	c := config()
	c.Events = append(c.Events, activity.Event{Name: "product.seen", ContextFields: []string{"actor"}, Redact: []string{"actor"}})
	c.Sentences = map[string]string{"product.seen": "{actor} saw {subject}"}
	e := entry("product.seen")
	e.Context = map[string]json.RawMessage{"actor": json.RawMessage(`"[redacted]"`)}
	if got, _ := texts(t, presenter(t, c), e); got != "ana saw iLamp" {
		t.Errorf("got %q", got)
	}
}

func TestEventsWithoutASubject(t *testing.T) {
	for event, want := range map[string]string{"report.created": "Report created by ana", "report.deleted": "Report deleted by ana", "report.restored": "Report restored by ana"} {
		e := entry(event)
		e.Subject = nil
		if list, timeline := texts(t, presenter(t, config()), e); list != want || timeline != want {
			t.Errorf("got %q and %q, want %q", list, timeline, want)
		}
	}
}

func TestLabelsFromFieldNames(t *testing.T) {
	for field, want := range map[string]string{"unitPrice": "unit price", "unit_price": "unit price", "customerID": "customer ID", "imageURL": "image URL",
		"HTTPStatus": "HTTP status", "customerIDs": "customer IDs", "userIDValue": "user ID value", "ORDER_ID": "ORDER ID", "line2Total": "line2 total",
		"OrderLine": "order line", "price": "price", "цена": "цена"} {
		items, err := presenter(t, config()).Timeline(t.Context(), []activity.Entry{entry("product.updated", change(field, `1`, `2`))})
		if err != nil || items[0].Changes[0].Label != want {
			t.Errorf("%s became %q, %v; want %q", field, items[0].Changes[0].Label, err, want)
		}
	}
}

func TestSingleCharactersBetweenPlaceholders(t *testing.T) {
	c := config()
	c.Sentences = map[string]string{"product.shipped": "{actor} {carrier}[/{carrier}]!"}
	e := entry("product.shipped")
	e.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`"post"`)}
	if got, _ := texts(t, presenter(t, c), e); got != "Ana post/post!" && got != "ana post/post!" {
		t.Errorf("got %q", got)
	}
}

func TestValuesInSentences(t *testing.T) {
	c := config()
	c.Fields["carrier"] = present.Field{Type: "user"}
	c.Names["user"] = fixed(map[string]string{"1": "ana", "9": "bob"})
	c.Sentences = map[string]string{"product.shipped": "sent by {carrier}", "product.updated": "{actor} set {status}"}
	e := entry("product.shipped")
	e.Context = map[string]json.RawMessage{"carrier": json.RawMessage(`"9"`)}
	if got, _ := texts(t, presenter(t, c), e); got != "Sent by bob" { // names from users keep their case
		t.Errorf("a name in the context: %q", got)
	}
	if got, _ := texts(t, presenter(t, c), entry("product.updated", change("status", `"draft"`, `"live"`))); got != "ana set Published" {
		t.Errorf("the new value: %q", got)
	}
}

func TestDirectionCharactersAreRemoved(t *testing.T) {
	for _, r := range "\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069\x00\x1b\u0085" {
		value, _ := json.Marshal("a" + string(r) + "b")
		if got, _ := texts(t, presenter(t, config()), entry("product.updated", change("name", `"x"`, string(value)))); strings.ContainsRune(got, r) {
			t.Errorf("%U stayed in %q", r, got)
		}
	}
	value := `"a‰b⁥c"` // their neighbours stay
	if got, _ := texts(t, presenter(t, config()), entry("product.updated", change("name", `"x"`, value))); !strings.HasSuffix(got, "a\u2030b\u2065c") {
		t.Errorf("got %q", got)
	}
}

func TestLongIDsAreCut(t *testing.T) {
	c := config()
	c.Fields = map[string]present.Field{"tags": {Type: "user"}}
	items, err := presenter(t, c).Timeline(t.Context(), []activity.Entry{entry("product.updated", change("tags", `1`, `"`+strings.Repeat("x", 5000)+`"`))})
	if err != nil || len([]rune(items[0].Changes[0].New)) > 100 {
		t.Errorf("%d characters, %v", len(items[0].Changes[0].New), err)
	}
}
