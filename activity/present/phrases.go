package present

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Phrases holds the words for one language. Text in braces is replaced, and
// text in square brackets is left out when a value inside it is missing.
type Phrases struct {
	// These can use {actor}, {subject} and {event}.
	Created, Deleted, Restored, Other string
	// These are for an update of one field and can also use {field}. Changed
	// can use {old} and {new}, and Set can use {new}.
	Changed, ChangedHidden, Set, Cleared string
	// ChangedMany can also use {fields}.
	ChangedMany string
	// ThisSubject stands for the subject on its own timeline. It uses {type}.
	ThisSubject string
	// And joins the last two of several fields. More uses {count}.
	And, More      string
	Empty, Yes, No string
}

// English returns the default phrases.
func English() Phrases {
	return Phrases{
		Created: "{actor} created {subject}", Deleted: "{actor} deleted {subject}",
		Restored: "{actor} restored {subject}", Other: "{event} by {actor}[: {subject}]",
		Changed:       "{actor} changed the {field}[ of {subject}] from {old} to {new}",
		ChangedHidden: "{actor} changed the {field}[ of {subject}]",
		Set:           "{actor} set the {field}[ of {subject}] to {new}",
		Cleared:       "{actor} cleared the {field}[ of {subject}]",
		ChangedMany:   "{actor} changed the {fields}[ of {subject}]",
		ThisSubject:   "this {type}", And: " and ", More: "{count} more", Empty: "empty", Yes: "yes", No: "no",
	}
}

type phrases struct{ created, deleted, restored, other, changed, changedHidden, set, cleared, changedMany sentence }

func (t Phrases) parse() (out phrases, err error) {
	for _, x := range []struct {
		name, text string
		to         *sentence
		extra      []string
	}{
		{"Created", t.Created, &out.created, nil}, {"Deleted", t.Deleted, &out.deleted, nil}, {"Restored", t.Restored, &out.restored, nil},
		{"Other", t.Other, &out.other, nil},
		{"Changed", t.Changed, &out.changed, []string{"field", "old", "new"}}, {"ChangedHidden", t.ChangedHidden, &out.changedHidden, []string{"field"}},
		{"Set", t.Set, &out.set, []string{"field", "new"}}, {"Cleared", t.Cleared, &out.cleared, []string{"field"}},
		{"ChangedMany", t.ChangedMany, &out.changedMany, []string{"fields"}},
	} {
		if *x.to, err = parse(x.text, append([]string{"actor", "subject", "event"}, x.extra...)); err != nil {
			return out, invalid("phrase %s: %v", x.name, err)
		}
	}
	for name, text := range map[string]string{"ThisSubject": t.ThisSubject, "And": t.And, "More": t.More, "Empty": t.Empty, "Yes": t.Yes, "No": t.No} {
		if text == "" {
			return out, invalid("phrase %s is empty", name)
		}
	}
	return out, nil
}

// sentence is text split at its placeholders.
type sentence []piece

type piece struct {
	text, name string   // one of the two
	optional   sentence // or a part in brackets
}

// values holds what a sentence can show. An empty text is an empty value, and
// an absent one was not recorded.
type values map[string]Part

func (v values) field(name, text string) {
	if _, taken := v[name]; taken || name == "subject" {
		return // the entry's own actor, subject and event come first
	}
	v[name] = Part{Kind: "value", Text: text}
}

// impliedSubject is the subject on its own timeline. It counts as missing
// inside brackets. No field can have this name.
const impliedSubject = "\x00"

func parse(text string, allowed []string) (sentence, error) {
	if text == "" {
		return nil, fmt.Errorf("it is empty")
	}
	var out sentence
	for text != "" {
		i := strings.IndexAny(text, "{}[]")
		if i < 0 {
			return append(out, piece{text: text}), nil
		}
		if i > 0 {
			out = append(out, piece{text: text[:i]})
		}
		open, rest := text[i], text[i+1:]
		if open == '}' || open == ']' {
			return nil, fmt.Errorf("%q has no opening bracket", open)
		}
		inside, after, ok := strings.Cut(rest, map[byte]string{'{': "}", '[': "]"}[open])
		if !ok {
			return nil, fmt.Errorf("%q is not closed", open)
		}
		if open == '{' {
			if !slices.Contains(allowed, inside) {
				return nil, fmt.Errorf("{%s} is unknown; it can use {%s}", inside, strings.Join(allowed, "}, {"))
			}
			out = append(out, piece{name: inside})
		} else {
			if strings.Contains(inside, "[") {
				return nil, fmt.Errorf("brackets cannot be nested")
			}
			optional, err := parse(inside, allowed)
			if err != nil {
				return nil, err
			}
			out = append(out, piece{optional: optional})
		}
		text = after
	}
	return out, nil
}

func (s sentence) render(v values, emptyText string) []Part {
	var out []Part
	for _, p := range s {
		switch {
		case p.optional != nil:
			if !slices.ContainsFunc(p.optional, func(x piece) bool { return x.name != "" && v[x.name].Text == "" }) {
				out = append(out, p.optional.render(v, emptyText)...)
			}
		case p.name == "":
			out = append(out, Part{Text: p.text})
		default:
			part, ok := v[p.name]
			if !ok && p.name == "subject" {
				part, ok = v[impliedSubject]
			}
			if !ok {
				part.Text = "…"
			} else if part.Text == "" {
				part.Text = emptyText
			}
			out = append(out, part)
		}
	}
	return out
}

func fill(text, name, value string) string { return strings.ReplaceAll(text, "{"+name+"}", value) }

// words turns "unitPrice", "unit_price" and "unit-price" into "unit price".
// Abbreviations keep their capitals: "customerID" becomes "customer ID".
func words(s string) string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("_-. ", r) }) {
		runes, start := []rune(part), 0
		for i := 1; i <= len(runes); i++ {
			if i < len(runes) && !startsWord(runes, i) {
				continue
			}
			word := string(runes[start:i])
			if i-start < 2 || !unicode.IsUpper(runes[start+1]) {
				word = strings.ToLower(word)
			}
			out, start = append(out, word), i
		}
	}
	return strings.Join(out, " ")
}

// startsWord finds the P in unitPrice and the S in HTTPStatus, but not the s in IDs.
func startsWord(s []rune, i int) bool {
	if !unicode.IsUpper(s[i]) {
		return false
	}
	if !unicode.IsUpper(s[i-1]) {
		return true
	}
	plural := i+2 == len(s) && s[i+1] == 's' || i+2 < len(s) && s[i+1] == 's' && unicode.IsUpper(s[i+2])
	return i+1 < len(s) && unicode.IsLower(s[i+1]) && !plural
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

func cutLast(event string) (string, string, bool) {
	i := strings.LastIndexByte(event, '.')
	if i < 0 {
		return "", event, false
	}
	return event[:i], event[i+1:], true
}
