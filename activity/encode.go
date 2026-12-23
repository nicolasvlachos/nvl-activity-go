package activity

import (
	"bytes"
	"cmp"
	"encoding"
	"encoding/binary"
	"encoding/json"
	"hash"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxEncodedBytes = 64 << 10
	maxDepth        = 8
	maxScale        = 16383 // PostgreSQL's limit on decimal places
)

// Redacted is stored in place of a value that the event redacts.
const Redacted = "[redacted]"

// prepare applies the event's field rules and redaction to an input.
func (e Event) prepare(changes []Change, context map[string]any) ([]StoredChange, map[string]json.RawMessage, error) {
	size := 0 // of names and values
	stored := make([]StoredChange, 0, len(changes))
	for _, c := range changes {
		if !slices.Contains(e.ChangeFields, c.Field) {
			return nil, nil, invalid("event %s accepts %s", e.Name, only("change fields", e.ChangeFields))
		}
		if slices.ContainsFunc(stored, func(s StoredChange) bool { return s.Field == c.Field }) {
			return nil, nil, invalid("change field %s is given twice", c.Field)
		}
		before, err := e.encode(c.Field, c.Old)
		if err != nil {
			return nil, nil, err
		}
		after, err := e.encode(c.Field, c.New)
		if err != nil {
			return nil, nil, err
		}
		stored = append(stored, StoredChange{c.Field, before, after})
		size += len(c.Field) + len(before) + len(after)
	}
	if size > maxEncodedBytes {
		return nil, nil, invalid("the changes exceed 64 KiB")
	}
	size = 0
	slices.SortFunc(stored, func(a, b StoredChange) int { return cmp.Compare(a.Field, b.Field) })

	values := make(map[string]json.RawMessage, len(context))
	for field, v := range context {
		if !slices.Contains(e.ContextFields, field) {
			return nil, nil, invalid("event %s accepts %s", e.Name, only("context fields", e.ContextFields))
		}
		raw, err := e.encode(field, v)
		if err != nil {
			return nil, nil, err
		}
		values[field] = raw
		size += len(field) + len(raw)
	}
	if size > maxEncodedBytes {
		return nil, nil, invalid("the context exceeds 64 KiB")
	}
	return stored, values, nil
}

// only describes what is allowed without repeating what was given.
func only(what string, allowed []string) string {
	if len(allowed) == 0 {
		return "no " + what
	}
	return "only these " + what + ": " + strings.Join(allowed, ", ")
}

// encode never touches the content of a redacted value.
func (e Event) encode(field string, v any) (json.RawMessage, error) {
	if isNil(v) {
		return json.RawMessage("null"), nil
	}
	if slices.Contains(e.Redact, field) {
		return json.RawMessage(`"` + Redacted + `"`), nil
	}
	switch v := v.(type) { // the common types, without reflection
	case string:
		if raw := slices.Concat([]byte{'"'}, []byte(v), []byte{'"'}); simple(raw) {
			return raw, nil
		}
	case bool:
		return strconv.AppendBool(nil, v), nil
	case int:
		return strconv.AppendInt(nil, int64(v), 10), nil
	case int64:
		return strconv.AppendInt(nil, v, 10), nil
	}
	raw, err := json.Marshal(v)
	if err != nil || !utf8.Valid(raw) || !(textCheck{}).valid(reflect.ValueOf(v)) {
		return nil, invalid("field %s does not encode as JSON in UTF-8", field) // err may hold the value
	}
	if raw, err = Canonical(raw); err != nil {
		return nil, invalid("field %s holds a NUL, a number out of range, or more than %d levels", field, maxDepth)
	}
	return raw, nil
}

func isNil(v any) bool {
	if v == nil {
		return true
	}
	switch r := reflect.ValueOf(v); r.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		return r.IsNil()
	}
	return false
}

// textCheck looks for invalid UTF-8, which json.Marshal would replace. It
// follows what json.Marshal follows, and visits each reference once so that a
// cycle in a part that JSON leaves out does no harm.
type textCheck map[reference]bool

type reference struct {
	at  uintptr
	len int
	typ reflect.Type
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

func (seen textCheck) valid(v reflect.Value) bool {
	if !v.IsValid() || marshalsItself(v) {
		return true
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		r := reference{at: v.Pointer(), typ: v.Type()}
		if v.Kind() == reflect.Slice {
			r.len = v.Len()
		}
		if seen[r] {
			return true
		}
		seen[r] = true
	}
	switch v.Kind() {
	case reflect.String:
		return utf8.ValidString(v.String())
	case reflect.Pointer, reflect.Interface:
		return seen.valid(v.Elem())
	case reflect.Slice, reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return true
		}
		for i := range v.Len() {
			if !seen.valid(v.Index(i)) {
				return false
			}
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			if !seen.valid(it.Key()) || !seen.valid(it.Value()) {
				return false
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if (f.IsExported() || f.Anonymous) && f.Tag.Get("json") != "-" && !seen.valid(v.Field(i)) {
				return false
			}
		}
	}
	return true
}

func marshalsItself(v reflect.Value) bool {
	t := v.Type()
	if t.Implements(jsonMarshaler) || t.Implements(textMarshaler) {
		return true
	}
	p := reflect.PointerTo(t)
	return v.CanAddr() && (p.Implements(jsonMarshaler) || p.Implements(textMarshaler))
}

// Canonical rewrites one JSON value with sorted keys, no extra space and
// numbers without exponents. It returns raw itself when nothing changes.
// Repositories use it so a value reads back the same from every store.
func Canonical(raw json.RawMessage) (json.RawMessage, error) {
	if simple(raw) {
		return raw, nil
	}
	tree, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return encodeTree(tree)
}

func encodeTree(tree any) (json.RawMessage, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tree); err != nil {
		return nil, invalid("JSON")
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// simple recognizes most canonical scalars without decoding them.
func simple(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	switch c := raw[0]; {
	case c == '"':
		if len(raw) < 2 || raw[len(raw)-1] != '"' {
			return false
		}
		ascii := true
		for _, c := range raw[1 : len(raw)-1] {
			if c < ' ' || c == '"' || c == '\\' {
				return false
			}
			ascii = ascii && c < utf8.RuneSelf
		}
		// The encoder escapes the two separators that JavaScript once refused.
		return ascii || utf8.Valid(raw) && !bytes.Contains(raw, []byte("\u2028")) && !bytes.Contains(raw, []byte("\u2029"))
	case c == 'n' || c == 't' || c == 'f':
		s := string(raw)
		return s == "null" || s == "true" || s == "false"
	}
	digits := bytes.TrimPrefix(raw, []byte("-"))
	if len(digits) == 0 || len(digits) > 18 || digits[0] == '0' && len(raw) > 1 {
		return false
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func parse(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, invalid("JSON")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalid("JSON")
	}
	tree, ok := normalize(tree, 0)
	if !ok {
		return nil, invalid("JSON")
	}
	return tree, nil
}

// normalize enforces the depth limit and what PostgreSQL's jsonb accepts, and
// writes numbers as jsonb does.
func normalize(v any, depth int) (any, bool) {
	ok := true
	switch v := v.(type) {
	case string:
		return v, !strings.ContainsRune(v, 0)
	case json.Number:
		return plain(v)
	case []any:
		if depth >= maxDepth {
			return nil, false
		}
		for i, x := range v {
			if v[i], ok = normalize(x, depth+1); !ok {
				return nil, false
			}
		}
	case map[string]any:
		if depth >= maxDepth {
			return nil, false
		}
		for k, x := range v {
			if strings.ContainsRune(k, 0) {
				return nil, false
			}
			if v[k], ok = normalize(x, depth+1); !ok {
				return nil, false
			}
		}
	}
	return v, true
}

// plain writes a number without an exponent and keeps its trailing zeros, so
// 1.50e1 becomes 15.0. It refuses what a float64 or PostgreSQL cannot hold.
func plain(n json.Number) (json.Number, bool) {
	if _, err := n.Float64(); err != nil {
		return "", false
	}
	mantissa, exponent, _ := strings.Cut(strings.ToLower(n.String()), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	shift := 0
	if exponent != "" {
		var err error
		if shift, err = strconv.Atoi(exponent); err != nil || max(shift, -shift) > maxScale {
			return "", false
		}
	}
	digits, scale := whole+fraction, len(fraction)-shift
	if scale > maxScale {
		return "", false
	}
	if scale < 0 {
		digits, scale = digits+strings.Repeat("0", -scale), 0
	}
	if missing := scale + 1 - len(digits); missing > 0 {
		digits = strings.Repeat("0", missing) + digits
	}
	whole, fraction = strings.TrimLeft(digits[:len(digits)-scale], "0"), digits[len(digits)-scale:]
	if whole == "" {
		whole = "0"
	}
	if fraction != "" {
		whole += "." + fraction
	}
	if negative && strings.Trim(whole, "0.") != "" {
		whole = "-" + whole
	}
	return json.Number(whole), true
}

// digest hashes values with their length, so different content can never
// produce the same input to the hash.
type digest struct{ hash.Hash }

func (d digest) size(tag byte, n int) { d.number(tag, int64(n)) }

func (d digest) number(tag byte, n int64) {
	d.Write(binary.BigEndian.AppendUint64([]byte{tag}, uint64(n)))
}

func (d digest) text(s string) {
	d.size('s', len(s))
	io.WriteString(d, s)
}

func (d digest) subject(s *Subject) {
	if s == nil {
		d.size('n', 0)
		return
	}
	d.text(s.Type)
	d.text(s.ID)
}
