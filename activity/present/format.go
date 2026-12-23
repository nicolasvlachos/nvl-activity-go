package present

import (
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

// Format turns a stored JSON value into text. It returns false for a value it
// does not understand, such as one from an older version of the application,
// and the value is then shown as it is.
type Format func(json.RawMessage) (string, bool)

// Money shows whole minor units with two decimals: Money("€", "") turns 490000
// into "€4,900.00". The text before and after may include a space.
func Money(before, after string) Format {
	return func(raw json.RawMessage) (string, bool) {
		digits, negative := strings.CutPrefix(string(raw), "-")
		if digits == "" || strings.Trim(digits, "0123456789") != "" {
			return "", false
		}
		if n := 3 - len(digits); n > 0 {
			digits = strings.Repeat("0", n) + digits
		}
		whole, cents := digits[:len(digits)-2], digits[len(digits)-2:]
		var b strings.Builder
		if negative {
			b.WriteByte('-')
		}
		b.WriteString(before)
		for i := range len(whole) {
			if i > 0 && (len(whole)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteByte(whole[i])
		}
		return b.String() + "." + cents + after, true
	}
}

// Choice shows a stored string as its label: Choice(map[string]string{"new": "New"}).
func Choice(labels map[string]string) Format {
	return func(raw json.RawMessage) (string, bool) {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		label, ok := labels[s]
		return label, ok
	}
}

// Time shows a stored time.Time in a layout and place. Without a place it uses UTC.
func Time(layout string, in *time.Location) Format {
	if in == nil {
		in = time.UTC
	}
	return func(raw json.RawMessage) (string, bool) {
		var t time.Time
		if json.Unmarshal(raw, &t) != nil {
			return "", false
		}
		return t.In(in).Format(layout), true
	}
}

const maxText = 80 // characters

// plain shows a value without a format.
func (p *Presenter) plain(raw json.RawMessage) string {
	var v any
	if raw[0] == '"' || raw[0] == '[' || raw[0] == 't' || raw[0] == 'f' {
		if json.Unmarshal(raw, &v) != nil {
			return shorten(string(raw))
		}
	}
	switch v := v.(type) {
	case string:
		return shorten(v)
	case bool:
		if v {
			return p.c.Phrases.Yes
		}
		return p.c.Phrases.No
	case []any:
		var items []json.RawMessage
		_ = json.Unmarshal(raw, &items) // decoded above
		texts := make([]string, 0, len(items))
		for _, x := range items {
			if x[0] == '[' || x[0] == '{' {
				return shorten(string(raw))
			}
			text := p.c.Phrases.Empty
			if !empty(x) {
				text = p.plain(x)
			}
			texts = append(texts, text)
		}
		return shorten(strings.Join(texts, ", "))
	}
	return shorten(string(raw))
}

// clean puts text on one line and drops control characters, including those
// that reverse the direction of the text around them.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
}

func shorten(s string) string {
	s = clean(s)
	if utf8.RuneCountInString(s) <= maxText {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:maxText-1])) + "…"
}

func empty(raw json.RawMessage) bool {
	s := string(raw)
	return s == "" || s == "null" || s == `""` || s == "[]" || s == "{}"
}

func hidden(raw json.RawMessage) bool { return string(raw) == `"`+activity.Redacted+`"` }
