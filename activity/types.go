package activity

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxTypeLength = 100
	maxIDLength   = 191
	systemType    = "system"
)

// EntryID is a lowercase UUID.
type EntryID string

// BatchID is a lowercase UUID that groups entries.
type BatchID string

func (id EntryID) Valid() bool { return validUUID(string(id)) }
func (id BatchID) Valid() bool { return validUUID(string(id)) }

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		dash := i == 8 || i == 13 || i == 18 || i == 23
		if dash != (s[i] == '-') || !dash && (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

// NewEntryID returns a UUID that starts with the current time (version 7), so
// new entries go to the end of the database index.
func NewEntryID() EntryID { return EntryID(newUUID()) }

// NewBatchID returns an ID made in the same way.
func NewBatchID() BatchID { return BatchID(newUUID()) }

func newUUID() string {
	var b [16]byte
	rand.Read(b[8:]) // never returns an error since Go 1.24
	// 48 bits of milliseconds, then the rest of the time in units of 1/4096 ms.
	now := time.Now()
	ms := now.UnixMilli()
	binary.BigEndian.PutUint64(b[:8], uint64(ms)<<16|uint64(now.UnixNano()-ms*1e6)<<12/1e6)
	b[6] |= 0x70
	b[8] = b[8]&0x3f | 0x80
	return formatUUID(b)
}

func formatUUID(b [16]byte) string {
	var s [36]byte
	hex.Encode(s[:8], b[:4])
	hex.Encode(s[9:13], b[4:6])
	hex.Encode(s[14:18], b[6:8])
	hex.Encode(s[19:23], b[8:10])
	hex.Encode(s[24:], b[10:])
	s[8], s[13], s[18], s[23] = '-', '-', '-', '-'
	return string(s[:])
}

// Subject is the record an entry is about.
type Subject struct{ Type, ID string }

// Valid reports whether the type and ID are set, within limits and storable.
func (s Subject) Valid() bool {
	return validText(s.Type, maxTypeLength) && validText(s.ID, maxIDLength)
}

// Actor is who performed the operation. It comes from trusted code, never
// from a request body.
type Actor struct{ Type, ID string }

// System returns the actor for background work called name.
func System(name string) Actor { return Actor{Type: systemType, ID: name} }

// Valid reports whether the type and ID are set, within limits and storable.
func (a Actor) Valid() bool    { return validText(a.Type, maxTypeLength) && validText(a.ID, maxIDLength) }
func (a Actor) IsSystem() bool { return a.Type == systemType }

func validText(s string, limit int) bool {
	return s != "" && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= limit
}

// Change is one field's value before and after. Use nil for a missing side.
type Change struct {
	Field    string
	Old, New any
}

// StoredChange is a change as it was stored, after redaction.
type StoredChange struct {
	Field string          `json:"field"`
	Old   json.RawMessage `json:"old"`
	New   json.RawMessage `json:"new"`
}

// RecordInput is what Record stores, besides the actor.
type RecordInput struct {
	// ID makes a retry safe. It is generated when empty.
	ID EntryID
	// Event is a name from the catalog.
	Event string
	// Subject is nil only for events declared with NoSubject.
	Subject *Subject
	Changes []Change
	Context map[string]any
	BatchID BatchID
	// OccurredAt defaults to now. It is required when ID is set.
	OccurredAt time.Time
}

// Entry is a stored entry. RecordedAt is when it was stored, and OccurredAt
// when the operation happened.
type Entry struct {
	ID         EntryID
	Event      string
	Subject    *Subject
	Actor      Actor
	Changes    []StoredChange
	Context    map[string]json.RawMessage
	BatchID    BatchID
	OccurredAt time.Time
	RecordedAt time.Time
}

// ListFilter narrows List. Zero fields match everything.
type ListFilter struct {
	Events      []string
	SubjectType string
	Actor       *Actor
	BatchID     BatchID
	// From is included and Until is excluded.
	From, Until time.Time
}

// PageInput asks for one page.
type PageInput struct {
	// Limit is 1 to 100, or 0 for 50.
	Limit int
	// Cursor is Page.Next from the previous page, or empty for the first.
	Cursor string
}

// Page holds entries, newest first.
type Page struct {
	Entries []Entry
	// Next is empty on the last page.
	Next string
}
