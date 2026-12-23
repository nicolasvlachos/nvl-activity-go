package activity

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

// Position is a place in the newest-first order.
type Position struct {
	OccurredAt time.Time
	ID         EntryID
}

const (
	cursorVersion = 1
	cursorBytes   = 1 + 8 + 16 + 16
)

var cursorEncoding = base64.RawURLEncoding.Strict()

// filterKey ties a cursor to the read that produced it.
func filterKey(subject *Subject, f ListFilter) (key [16]byte) {
	d := digest{sha256.New()}
	d.subject(subject)
	events := slices.Compact(slices.Sorted(slices.Values(f.Events)))
	d.size('[', len(events))
	for _, e := range events {
		d.text(e)
	}
	d.text(f.SubjectType)
	if f.Actor == nil {
		d.size('n', 0)
	} else {
		d.text(f.Actor.Type)
		d.text(f.Actor.ID)
	}
	d.text(string(f.BatchID))
	for _, t := range []time.Time{f.From, f.Until} {
		if t.IsZero() {
			d.size('n', 0)
		} else {
			d.number('t', t.UnixMicro())
		}
	}
	copy(key[:], d.Sum(nil))
	return key
}

func encodeCursor(p Position, key [16]byte) string {
	b := make([]byte, 0, cursorBytes)
	b = append(b, cursorVersion)
	b = binary.BigEndian.AppendUint64(b, uint64(p.OccurredAt.UnixMicro()))
	id, _ := hex.DecodeString(strings.ReplaceAll(string(p.ID), "-", ""))
	b = append(append(b, id...), key[:]...)
	return cursorEncoding.EncodeToString(b)
}

func decodeCursor(s string, key [16]byte) (Position, error) {
	b, err := cursorEncoding.DecodeString(s)
	if err != nil || len(b) != cursorBytes || b[0] != cursorVersion || [16]byte(b[25:]) != key {
		return Position{}, invalid("cursor does not belong to this read")
	}
	at := time.UnixMicro(int64(binary.BigEndian.Uint64(b[1:9]))).UTC()
	if !validTime(at) {
		return Position{}, invalid("cursor does not belong to this read")
	}
	return Position{OccurredAt: at, ID: EntryID(formatUUID([16]byte(b[9:25])))}, nil
}

// validTime accepts the years that JSON and PostgreSQL both represent.
func validTime(t time.Time) bool { return t.UTC().Year() >= 1 && t.UTC().Year() <= 9999 }

// instant converts t to the stored precision.
func instant(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }
