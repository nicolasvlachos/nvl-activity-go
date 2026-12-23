package activity_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

func TestIdentifiers(t *testing.T) {
	a, b := activity.NewEntryID(), activity.NewEntryID()
	if !a.Valid() || !b.Valid() || a == b {
		t.Fatalf("generated IDs %q and %q must be valid and distinct", a, b)
	}
	if !activity.NewBatchID().Valid() {
		t.Fatal("a generated batch ID must be valid")
	}
	for _, id := range []activity.EntryID{"", "x", activity.EntryID(strings.ToUpper(string(a)) + "A"), "00000000-0000-4000-8000-00000000000g",
		"00000000-0000-4000-8000-00000000000:", "00000000-0000-4000-8000-00000000000/", "00000000-0000-4000-8000-00000000000`",
		"00000000-0000-4000-8000-00000000000A", "00000000-0000-4000-8000-00000000000-", "000000000000-4000-8000-0000000000000"} {
		if id.Valid() {
			t.Errorf("%q must not be valid", id)
		}
	}
	if !activity.EntryID("09af0000-0000-4000-8000-00000000000f").Valid() {
		t.Error("0, 9, a and f are valid digits")
	}
}

func TestIDsStartWithTheTime(t *testing.T) {
	last := ""
	for range 1000 {
		before := time.Now()
		id := string(activity.NewEntryID())
		raw, err := strconv.ParseUint(strings.ReplaceAll(id, "-", "")[:16], 16, 64)
		if err != nil || id[14] != '7' || !strings.ContainsRune("89ab", rune(id[19])) {
			t.Fatalf("%s is not a version 7 UUID: %v", id, err)
		}
		at := time.UnixMilli(int64(raw >> 16)).Add(time.Duration(raw&0xfff) * time.Millisecond / 4096)
		if d := at.Sub(before); d < -time.Microsecond || d > time.Second {
			t.Fatalf("%s says %v, which is %v from now", id, at, d)
		}
		if id[:18] < last {
			t.Fatalf("%s sorts before %s", id, last)
		}
		last = id[:18]
	}
}

func TestActorsAndSubjects(t *testing.T) {
	if a := activity.System("purge"); !a.Valid() || !a.IsSystem() {
		t.Fatalf("System returned %+v", a)
	}
	if (activity.Actor{Type: "user", ID: "1"}).IsSystem() {
		t.Fatal("a user is not a system actor")
	}
	for name, s := range map[string]activity.Subject{
		"empty type": {ID: "1"},
		"empty ID":   {Type: "order"},
		"NUL":        {Type: "order", ID: "a\x00b"},
		"not UTF-8":  {Type: "order", ID: "\xff"},
		"long type":  {Type: strings.Repeat("a", 101), ID: "1"},
		"long ID":    {Type: "order", ID: strings.Repeat("a", 192)},
	} {
		if s.Valid() {
			t.Errorf("%s: subject must not be valid", name)
		}
	}
	if !(activity.Subject{Type: "order", ID: strings.Repeat("я", 191)}).Valid() {
		t.Error("limits count characters, not bytes")
	}
}
