package postgres_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

// The memory repository is only a fair stand-in if Canonical writes numbers
// exactly as PostgreSQL does.
func TestCanonicalNumbersMatchPostgreSQL(t *testing.T) {
	seed := rand.Uint64()
	r := rand.New(rand.NewPCG(seed, 0))
	numbers := make([]string, 2000)
	for i := range numbers {
		var b strings.Builder
		if r.IntN(2) == 0 {
			b.WriteByte('-')
		}
		fmt.Fprint(&b, r.IntN([]int{1, 10, 1e6}[r.IntN(3)]))
		if r.IntN(2) == 0 {
			fmt.Fprintf(&b, ".%0*d", 1+r.IntN(8), r.IntN(1000)*r.IntN(2))
		}
		if r.IntN(2) == 0 {
			fmt.Fprintf(&b, "%c%+d", "eE"[r.IntN(2)], r.IntN(60)-30)
		}
		numbers[i] = b.String()
	}
	raw := "[" + strings.Join(numbers, ",") + "]"
	canonical, err := activity.Canonical(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	var stored string
	if err := empty(t).QueryRowContext(t.Context(), "SELECT ($1::text)::jsonb::text", raw).Scan(&stored); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	got, want := strings.Split(strings.Trim(string(canonical), "[]"), ","), strings.Split(strings.Trim(stored, "[]"), ", ")
	for i := range numbers {
		if got[i] != want[i] {
			t.Errorf("seed %d: %s became %s, PostgreSQL has %s", seed, numbers[i], got[i], want[i])
		}
	}
}
