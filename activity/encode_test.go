package activity

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type secret struct{}

func (secret) MarshalJSON() ([]byte, error) { panic("a redacted value was read") }

type leaky struct{}

func (leaky) MarshalJSON() ([]byte, error) { return nil, errors.New("hunter2") }

func nested(depth int) any {
	var v any = "x"
	for range depth {
		v = []any{v}
	}
	return v
}

func TestPrepareRedactsWithoutReading(t *testing.T) {
	changes, _, err := validEvent().prepare([]Change{
		{Field: "status", Old: "a<b", New: map[string]any{"z": 1, "a": true}},
		{Field: "note", New: secret{}},
	}, map[string]any{"reason": nil})
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Field != "note" || string(changes[0].Old) != "null" || string(changes[0].New) != `"[redacted]"` {
		t.Errorf("redacted change: %s %s %s", changes[0].Field, changes[0].Old, changes[0].New)
	}
	if string(changes[1].Old) != `"a<b"` || string(changes[1].New) != `{"a":true,"z":1}` {
		t.Errorf("plain change: %s %s", changes[1].Old, changes[1].New)
	}
}

func TestResultsDoNotShareMemory(t *testing.T) {
	prepare := func() []StoredChange {
		changes, _, err := validEvent().prepare([]Change{{Field: "note", New: "x"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}
	first := prepare()
	first[0].New[1], first[0].Old[0] = '!', '!'
	if second := prepare(); string(second[0].New) != `"[redacted]"` || string(second[0].Old) != "null" {
		t.Errorf("editing one entry changed the next: %s %s", second[0].Old, second[0].New)
	}
}

func TestPrepareRejects(t *testing.T) {
	for name, v := range map[string]any{
		"NUL": "a\x00b", "not UTF-8": map[string]any{"k": []string{"\xff"}}, "not UTF-8 in a struct": struct{ Name string }{"\xff"}, "NUL key": map[string]any{"\x00": 1},
		"too deep": nested(9), "too large": strings.Repeat("a", maxEncodedBytes), "not JSON": make(chan int),
		"huge number": json.Number("1e999"), "encoder error": leaky{},
	} {
		_, _, err := validEvent().prepare([]Change{{Field: "status", New: v}}, nil)
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s as a change: got %v", name, err)
		}
		if _, _, err = validEvent().prepare(nil, map[string]any{"reason": v}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s as context: got %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error leaks a value: %v", name, err)
		}
	}
	if _, _, err := validEvent().prepare([]Change{{Field: "status", New: nested(8)}}, nil); err != nil {
		t.Errorf("eight levels are allowed: %v", err)
	}
	for name, changes := range map[string][]Change{
		"undeclared": {{Field: "hunter2"}}, "context field": {{Field: "reason"}}, "twice": {{Field: "status"}, {Field: "status"}},
	} {
		_, _, err := validEvent().prepare(changes, nil)
		if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, _, err := validEvent().prepare(nil, map[string]any{"other": 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("undeclared context: got %v", err)
	}
}

type node struct {
	Name     string
	Previous *node `json:"-"`
}

type shadow struct {
	*link
	link2
}
type link struct{ Next any }
type link2 struct{ Next any }

type custom struct {
	Self *custom
	Raw  string
}

func (*custom) MarshalJSON() ([]byte, error) { return []byte(`"custom"`), nil }

func TestEncodeFollowsOnlyWhatJSONFollows(t *testing.T) {
	hidden := &node{Name: "a"}
	hidden.Previous = hidden
	own := &custom{Raw: "\xff"}
	own.Self = own
	ambiguous := shadow{link: &link{}}
	ambiguous.link.Next = &ambiguous // neither Next is encoded, as their names clash
	for want, v := range map[string]any{`{"Name":"a"}`: hidden, `"custom"`: own} {
		if raw, err := validEvent().encode("status", v); err != nil || string(raw) != want {
			t.Errorf("got %s, %v; want %s", raw, err, want)
		}
	}
	if _, err := validEvent().encode("status", ambiguous); err != nil && !errors.Is(err, ErrInvalid) {
		t.Errorf("ambiguous fields: %v", err)
	}
	if _, err := validEvent().encode("status", json.RawMessage("\"\xff\"")); !errors.Is(err, ErrInvalid) {
		t.Errorf("raw JSON that is not UTF-8: %v", err)
	}
}

func TestSameContent(t *testing.T) {
	base := func() Entry {
		return Entry{ID: "00000000-0000-4000-8000-000000000001", Event: "order.updated", Subject: &Subject{"order", "1"},
			Actor: Actor{"user", "1"}, OccurredAt: time.UnixMicro(1).UTC(),
			Changes: []StoredChange{{"status", json.RawMessage(`{"a":1,"b":2}`), json.RawMessage(`"x"`)}},
			Context: map[string]json.RawMessage{"reason": json.RawMessage(`null`)}}
	}
	same := base()
	same.RecordedAt = time.Now()
	if !sameContent(base(), same) {
		t.Error("RecordedAt must not matter")
	}
	for name, change := range map[string]func(*Entry){
		"ID": func(e *Entry) { e.ID = "" }, "event": func(e *Entry) { e.Event = "order.created" },
		"subject": func(e *Entry) { e.Subject.ID = "2" }, "no subject": func(e *Entry) { e.Subject = nil },
		"actor": func(e *Entry) { e.Actor.ID = "2" }, "time": func(e *Entry) { e.OccurredAt = time.UnixMicro(2) },
		"batch":    func(e *Entry) { e.BatchID = "00000000-0000-4000-8000-000000000002" },
		"field":    func(e *Entry) { e.Changes[0].Field = "note" },
		"new":      func(e *Entry) { e.Changes[0].New = json.RawMessage(`"y"`) },
		"old":      func(e *Entry) { e.Changes[0].Old = json.RawMessage(`{"a":"1","b":2}`) },
		"a change": func(e *Entry) { e.Changes = nil }, "context": func(e *Entry) { e.Context = nil },
		"context value": func(e *Entry) { e.Context["reason"] = json.RawMessage(`1`) },
	} {
		e := base()
		change(&e)
		if sameContent(base(), e) || sameContent(e, base()) {
			t.Errorf("a different %s must matter", name)
		}
	}
}

func TestCanonicalNumbers(t *testing.T) {
	for in, want := range map[string]string{ // the right side is what PostgreSQL's jsonb returns
		`1e+21`: `1000000000000000000000`, `1e5`: `100000`, `1.50e1`: `15.0`, `1.5e-3`: `0.0015`, `-0`: `0`, `-0.0`: `0.0`,
		`1.0`: `1.0`, `0e5`: `0`, `1E2`: `100`, `12.345e1`: `123.45`, `0.000e2`: `0.0`, `0.10e3`: `100`, `123e-2`: `1.23`, `-12.5e-2`: `-0.125`,
	} {
		if got, err := Canonical(json.RawMessage(in)); err != nil || string(got) != want {
			t.Errorf("%s became %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{`1e-20000`, `0e99999999999999999999`, `0.` + strings.Repeat("0", 20000)} {
		if _, err := Canonical(json.RawMessage(in)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%.20s: got %v", in, err)
		}
	}
}

func TestCanonicalValues(t *testing.T) {
	for in, want := range map[string]string{`null`: `null`, `true`: `true`, `false`: `false`, `9`: `9`, `-10`: `-10`, `""`: `""`,
		`"a\u0062"`: `"ab"`, ` {"b":1, "a":[ ]}`: `{"a":[],"b":1}`, `"Лампа"`: `"Лампа"`, "\"\u2028\"": `"\u2028"`} {
		if got, err := Canonical(json.RawMessage(in)); err != nil || string(got) != want {
			t.Errorf("%s became %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{``, `"`, `"a"b"`, `"\"`, "\"\x01\"", `nul`, `tru`, `fals`, `-`, `01`, `-01`, `1:`, `1/`, `1 2`,
		strings.Repeat(`{"a":`, 9) + `1` + strings.Repeat(`}`, 9), strings.Repeat(`[`, 9) + strings.Repeat(`]`, 9)} {
		if got, err := Canonical(json.RawMessage(in)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q became %s, %v; want an error", in, got, err)
		}
	}
	for _, deep := range []string{strings.Repeat(`{"a":`, 8) + `1` + strings.Repeat(`}`, 8), strings.Repeat(`[`, 8) + strings.Repeat(`]`, 8)} {
		if got, err := Canonical(json.RawMessage(deep)); err != nil || string(got) != deep {
			t.Errorf("eight levels became %s, %v", got, err)
		}
	}
}

func TestTheSizeLimitIsExact(t *testing.T) {
	value := func(size int) map[string]any {
		return map[string]any{"reason": strings.Repeat("a", size-len("reason")-2)}
	}
	if _, _, err := validEvent().prepare(nil, value(maxEncodedBytes)); err != nil {
		t.Errorf("64 KiB are allowed: %v", err)
	}
	if _, _, err := validEvent().prepare(nil, value(maxEncodedBytes+1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("one byte more: %v", err)
	}
}

func TestSharedMemoryIsNotACycle(t *testing.T) {
	list := []any{"a", nil}
	list[1] = list[:1] // starts at the same address
	if raw, err := validEvent().encode("status", list); err != nil || string(raw) != `["a",["a"]]` {
		t.Errorf("got %s, %v", raw, err)
	}
	list[1] = list
	if _, err := validEvent().encode("status", list); !errors.Is(err, ErrInvalid) {
		t.Errorf("a list inside itself: %v", err)
	}
}

func TestErrorsSayWhatIsAllowed(t *testing.T) {
	_, _, change := validEvent().prepare([]Change{{Field: "hunter2"}}, nil)
	_, _, context := validEvent().prepare(nil, map[string]any{"hunter2": 1})
	bare := validEvent()
	bare.ContextFields = nil
	_, _, none := bare.prepare(nil, map[string]any{"hunter2": 1})
	for want, err := range map[string]error{"accepts only these change fields: status, note": change,
		"accepts only these context fields: reason": context, "accepts no context fields": none} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func FuzzCanonical(f *testing.F) {
	for _, s := range []string{`null`, `{"b":1,"a":[true,"\u003c"]}`, `1e3`, `"\ud800"`, `[[[[[[[[[1]]]]]]]]]`, `{"a":1}{}`,
		`-0`, `-12`, `01`, `true`, "\"\u2028\"", `"Лампа"`, "\"\xff\"", `"a"b"`, `-`, `"`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		once, err := Canonical(raw)
		if err != nil {
			return
		}
		if tree, err := parse(raw); err != nil {
			t.Fatalf("accepted %q: %v", raw, err)
		} else if slow, err := encodeTree(tree); err != nil || !bytes.Equal(once, slow) {
			t.Fatalf("%q became %q, want %q", raw, once, slow)
		}
		twice, err := Canonical(once)
		if err != nil || !bytes.Equal(once, twice) {
			t.Fatalf("not stable: %q, then %q (%v)", once, twice, err)
		}
	})
}
