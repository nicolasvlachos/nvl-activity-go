package postgres_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/databasetest"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/postgres"
)

var (
	alice = activity.Actor{Type: "user", ID: "alice"}
	order = activity.Subject{Type: "order", ID: "1"}
)

// empty returns a pool whose tables live in a new schema.
func empty(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("NVL_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set NVL_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NVL_TEST_POSTGRES_DSN is not a valid connection string")
	}
	schema := "nvl_activity_" + strings.ToLower(rand.Text())
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	if _, err := pool.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		pool.Close()
	})
	return pool
}

func migrated(t *testing.T) *sql.DB {
	t.Helper()
	pool := empty(t)
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func service(t *testing.T, c postgres.Conn) *activity.Service {
	t.Helper()
	s, err := activity.New(activity.Config{Repository: postgres.New(c),
		Authorizer: activity.AuthorizerFunc(func(context.Context, activity.Actor, activity.Action, activity.Target) error { return nil }),
		Events: []activity.Event{{Name: "order.updated", SubjectTypes: []string{"order"}, ChangeFields: []string{"status"},
			Retention: activity.KeepFor(time.Hour)}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func input(id activity.EntryID, status string) activity.RecordInput {
	return activity.RecordInput{ID: id, Event: "order.updated", Subject: &order, OccurredAt: time.UnixMicro(1),
		Changes: []activity.Change{{Field: "status", New: status}}}
}

func begin(t *testing.T, pool *sql.DB, level sql.IsolationLevel) *sql.Tx {
	t.Helper()
	tx, err := pool.BeginTx(t.Context(), &sql.TxOptions{Isolation: level})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

func count(t *testing.T, c postgres.Conn) (n int) {
	t.Helper()
	if err := c.QueryRowContext(t.Context(), "SELECT count(*) FROM nvl_activity_entries").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRepository(t *testing.T) {
	databasetest.Run(t, func(t *testing.T) activity.Repository { return postgres.New(migrated(t)) })
}

func TestMigration(t *testing.T) {
	pool := empty(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := postgres.Migrate(t.Context(), pool); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for change, want := range map[string]string{
		"DROP INDEX nvl_activity_expiry":                                    "index nvl_activity_expiry",
		"ALTER TABLE nvl_activity_entries ALTER event DROP NOT NULL":        "column event",
		"ALTER TABLE nvl_activity_entries ADD extra bytea NOT NULL":         "column extra",
		"ALTER TABLE nvl_activity_entries RENAME TO nvl_activity_elsewhere": "table nvl_activity_entries is missing",
	} {
		tx := begin(t, pool, sql.LevelDefault)
		if _, err := tx.ExecContext(t.Context(), change); err != nil {
			t.Fatal(err)
		}
		report, err := service(t, tx).Doctor(t.Context(), alice)
		if err != nil || report.Healthy() || !strings.Contains(strings.Join(report.Problems, "; "), want) {
			t.Errorf("%s: %+v, %v", change, report, err)
		}
		tx.Rollback()
	}
	if _, err := pool.ExecContext(t.Context(), "ALTER TABLE nvl_activity_entries ADD tenant text, ADD region text NOT NULL DEFAULT 'eu'"); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Errorf("columns that every insert can skip are fine: %v", err)
	}
	wrong := empty(t)
	if _, err := wrong.ExecContext(t.Context(), "CREATE TABLE nvl_activity_entries (id uuid PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(t.Context(), wrong); err == nil {
		t.Error("migrating over a different table must fail")
	}
}

func TestTransactions(t *testing.T) {
	pool := migrated(t)
	tx := begin(t, pool, sql.LevelDefault)
	exec := func(statement string) {
		t.Helper()
		if _, err := tx.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	record := func(status string) {
		t.Helper()
		if _, err := service(t, tx).Record(t.Context(), alice, input(activity.NewEntryID(), status)); err != nil {
			t.Fatal(err)
		}
	}
	record("kept")
	exec("SAVEPOINT s")
	record("undone")
	exec("ROLLBACK TO SAVEPOINT s")
	if inside, outside := count(t, tx), count(t, pool); inside != 1 || outside != 0 {
		t.Errorf("before commit: %d inside, %d outside", inside, outside)
	}
	if err := tx.Commit(); err != nil || count(t, pool) != 1 {
		t.Errorf("after commit: %d entries, %v", count(t, pool), err)
	}
	tx = begin(t, pool, sql.LevelDefault)
	record("undone")
	tx.Rollback()
	if n := count(t, pool); n != 1 {
		t.Errorf("after rollback: %d entries", n)
	}
}

func TestConcurrentRetriesStoreOneEntry(t *testing.T) {
	pool := migrated(t)
	s, id := service(t, pool), activity.NewEntryID()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if e, err := s.Record(t.Context(), alice, input(id, "paid")); err != nil || e.ID != id {
				t.Errorf("retry: %+v, %v", e, err)
			}
			if _, err := s.Record(t.Context(), alice, input(id, "refunded")); !errors.Is(err, activity.ErrConflict) {
				t.Errorf("different content: %v", err)
			}
		})
	}
	wg.Wait()
	if n := count(t, pool); n != 1 {
		t.Errorf("stored %d entries", n)
	}
}

func TestOldSnapshotAsksForANewTransaction(t *testing.T) {
	pool := migrated(t)
	tx, id := begin(t, pool, sql.LevelRepeatableRead), activity.NewEntryID()
	count(t, tx) // takes the snapshot
	if _, err := service(t, pool).Record(t.Context(), alice, input(id, "paid")); err != nil {
		t.Fatal(err)
	}
	if _, err := service(t, tx).Record(t.Context(), alice, input(id, "paid")); !errors.Is(err, activity.ErrRetryTransaction) {
		t.Errorf("got %v", err)
	}
}

func TestRetryableErrors(t *testing.T) {
	for state, want := range map[string]bool{"40001": true, "40P01": true, "40002": false, "23505": false} {
		pool := migrated(t)
		if _, err := pool.ExecContext(t.Context(), `CREATE FUNCTION fail() RETURNS trigger LANGUAGE plpgsql AS
$$ BEGIN RAISE EXCEPTION 'refused' USING ERRCODE = '`+state+`'; END $$;
CREATE TRIGGER fail BEFORE INSERT ON nvl_activity_entries FOR EACH ROW EXECUTE FUNCTION fail()`); err != nil {
			t.Fatal(err)
		}
		_, err := service(t, pool).Record(t.Context(), alice, input(activity.NewEntryID(), "paid"))
		if err == nil || errors.Is(err, activity.ErrRetryTransaction) != want {
			t.Errorf("%s: got %v, want a retry: %v", state, err, want)
		}
	}
}

func TestDamagedRowsAreErrors(t *testing.T) {
	for column, value := range map[string]string{"changes": `{"status":[1]}`, "context": `[1]`} {
		pool := migrated(t)
		s, id := service(t, pool), activity.NewEntryID()
		if _, err := s.Record(t.Context(), alice, input(id, "paid")); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(t.Context(), "UPDATE nvl_activity_entries SET "+column+" = $1::jsonb", value); err != nil {
			t.Logf("the table refuses it: %v", err)
			continue
		}
		if page, err := s.Timeline(t.Context(), alice, order, activity.PageInput{}); err == nil {
			t.Errorf("%s: read %+v", column, page.Entries)
		}
		if _, err := s.Find(t.Context(), alice, id); err == nil {
			t.Errorf("%s: Find returned the damaged entry", column)
		}
	}
}

func TestEveryCallReportsAMissingConnection(t *testing.T) {
	gone := errors.New("no connection")
	s, err := activity.New(activity.Config{Repository: postgres.NewFunc(func(context.Context) (postgres.Conn, error) { return nil, gone }),
		Authorizer: activity.AuthorizerFunc(func(context.Context, activity.Actor, activity.Action, activity.Target) error { return nil }),
		Events:     []activity.Event{{Name: "order.updated", SubjectTypes: []string{"order"}, ChangeFields: []string{"status"}, Retention: activity.KeepFor(time.Hour)}}})
	if err != nil {
		t.Fatal(err)
	}
	system := activity.System("test")
	for name, call := range map[string]func() error{
		"Record":   func() error { _, err := s.Record(t.Context(), alice, input(activity.NewEntryID(), "paid")); return err },
		"Find":     func() error { _, err := s.Find(t.Context(), alice, activity.NewEntryID()); return err },
		"Timeline": func() error { _, err := s.Timeline(t.Context(), alice, order, activity.PageInput{}); return err },
		"Purge":    func() error { _, err := s.Purge(t.Context(), system, activity.PurgeInput{}); return err },
		"Doctor":   func() error { _, err := s.Doctor(t.Context(), system); return err },
	} {
		if err := call(); !errors.Is(err, gone) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestRecordersDoNotBlockEachOther(t *testing.T) {
	pool := migrated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, second := begin(t, pool, sql.LevelDefault), begin(t, pool, sql.LevelDefault)
	for i, tx := range []*sql.Tx{first, second, first} {
		if _, err := service(t, tx).Record(ctx, alice, input(activity.NewEntryID(), "paid")); err != nil {
			t.Fatalf("recorder %d: %v", i, err)
		}
	}
	if err := errors.Join(second.Commit(), first.Commit()); err != nil {
		t.Fatal(err)
	}
}

// seed adds n entries that all expired long ago.
func seed(t *testing.T, pool *sql.DB, n int) {
	t.Helper()
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO nvl_activity_entries
(id, event, subject_type, subject_id, actor_type, actor_id, batch_id, occurred_at, recorded_at)
SELECT gen_random_uuid(), CASE WHEN i % 100 = 0 THEN 'order.updated' ELSE 'other.event' || i % 7 END, 'order', (i % 500)::text,
    'user', (i % 300)::text, CASE WHEN i % 50 = 0 THEN gen_random_uuid() END, at, at
FROM (SELECT i, timestamptz '2020-01-01' + i * interval '1 minute' AS at FROM generate_series(1, $1::int) i) s`, n); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), "ANALYZE nvl_activity_entries"); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeWorkersShareTheWork(t *testing.T) {
	pool := migrated(t)
	seed(t, pool, 20_000) // 200 are order.updated
	s := service(t, pool)
	held := begin(t, pool, sql.LevelDefault)
	if got, err := service(t, held).Purge(t.Context(), alice, activity.PurgeInput{Limit: 50}); err != nil || got.Deleted != 50 {
		t.Fatalf("first worker: %+v, %v", got, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if got, err := s.Purge(ctx, alice, activity.PurgeInput{}); err != nil || got.Deleted != 150 || got.More {
		t.Errorf("second worker must skip the rows held by the first: %+v, %v", got, err)
	}
	if err := held.Commit(); err != nil || count(t, pool) != 19_800 {
		t.Errorf("left %d entries, %v", count(t, pool), err)
	}
}

// spy explains each read before running it.
type spy struct {
	*sql.DB
	plan string
}

func (s *spy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := s.DB.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	s.plan = ""
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		s.plan += line + "\n"
	}
	return s.DB.QueryContext(ctx, query, args...)
}

func (s *spy) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	rows, err := s.QueryContext(ctx, query, args...) // keeps the plan
	if err != nil {
		return nil, err
	}
	n := 0
	for rows.Next() {
		n++
	}
	return s.DB.ExecContext(ctx, "SELECT 1")
}

func TestReadsUseTheirIndexes(t *testing.T) {
	pool := migrated(t)
	seed(t, pool, 50_000)
	c := &spy{DB: pool}
	s := service(t, c)
	page := activity.PageInput{Limit: 20}
	for index, read := range map[string]func() error{
		"nvl_activity_subject": func() error { _, err := s.Timeline(t.Context(), alice, order, page); return err },
		"nvl_activity_newest":  func() error { _, err := s.List(t.Context(), alice, activity.ListFilter{}, page); return err },
		"nvl_activity_actor": func() error {
			_, err := s.List(t.Context(), alice, activity.ListFilter{Actor: &activity.Actor{Type: "user", ID: "1"}}, page)
			return err
		},
		"nvl_activity_batch": func() error {
			_, err := s.List(t.Context(), alice, activity.ListFilter{BatchID: activity.NewBatchID()}, page)
			return err
		},
		"nvl_activity_expiry": func() error { // a daily purge: few expired entries among many
			before := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
			_, err := postgres.New(c).Purge(t.Context(), []activity.Expiry{{Event: "order.updated", Before: before}}, 1000)
			return err
		},
	} {
		if err := read(); err != nil {
			t.Fatal(fmt.Errorf("%s: %w", index, err))
		}
		if !strings.Contains(c.plan, index) || strings.Contains(c.plan, "Seq Scan") {
			t.Errorf("%s is not used:\n%s", index, c.plan)
		}
	}
}
