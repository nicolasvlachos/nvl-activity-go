package postgres

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"slices"
	"strings"
)

//go:embed schema.sql
var schema string

// Migrate creates the table on db, or checks the one that exists. It is safe
// to run from several processes at once.
func Migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := Install(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Install does the work of Migrate in the caller's transaction. Roll back
// when it returns an error.
func Install(ctx context.Context, tx Conn) error {
	// This lock only makes concurrent migrations wait for each other.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('nvl_activity_entries'))`); err != nil {
		return err
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('nvl_activity_entries') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		for statement := range strings.SplitSeq(schema, ";") {
			if strings.TrimSpace(statement) == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("activity: create schema: %w", err)
			}
		}
	}
	problems, err := inspect(ctx, tx)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("activity: existing table does not match: %s", strings.Join(problems, "; "))
	}
	return nil
}

// The values are what PostgreSQL reports for schema.sql. The indexes are
// ascending because entries arrive in that order, which keeps the pages full.
// PostgreSQL reads them backwards for newest first.
var (
	wantColumns = map[string]string{
		"id": "uuid not null", "event": "text not null", "subject_type": "text", "subject_id": "text",
		"actor_type": "text not null", "actor_id": "text not null", "changes": "jsonb not null", "context": "jsonb not null",
		"batch_id":    "uuid",
		"occurred_at": "timestamp(6) with time zone not null", "recorded_at": "timestamp(6) with time zone not null",
	}
	wantIndexes = map[string]string{
		"nvl_activity_entries_pkey": "btree (id)",
		"nvl_activity_subject":      "btree (subject_type, subject_id, occurred_at, id)",
		"nvl_activity_actor":        "btree (actor_type, actor_id, occurred_at, id)",
		"nvl_activity_newest":       "btree (occurred_at, id)",
		"nvl_activity_expiry":       "btree (event, recorded_at)",
		"nvl_activity_batch":        "btree (batch_id) WHERE (batch_id IS NOT NULL)",
	}
)

const (
	columnsSQL = `SELECT attname, format_type(atttypid, atttypmod) || CASE WHEN attnotnull THEN ' not null' ELSE '' END
FROM pg_attribute WHERE attrelid = to_regclass('nvl_activity_entries') AND attnum > 0 AND NOT attisdropped`
	// Columns that an insert has to fill.
	requiredSQL = `SELECT attname, '' FROM pg_attribute
WHERE attrelid = to_regclass('nvl_activity_entries') AND attnum > 0 AND NOT attisdropped AND attnotnull AND NOT atthasdef AND attidentity = ''`
	indexesSQL = `SELECT c.relname, split_part(pg_get_indexdef(i.indexrelid), ' USING ', 2)
FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
WHERE i.indrelid = to_regclass('nvl_activity_entries') AND i.indisvalid AND i.indisready`
)

// inspect lists what is missing or different. Extra indexes are fine, and so
// are extra columns that an insert can leave out.
func inspect(ctx context.Context, c Conn) ([]string, error) {
	var problems []string
	for _, check := range []struct {
		kind, query string
		want        map[string]string
	}{{"column", columnsSQL, wantColumns}, {"index", indexesSQL, wantIndexes}} {
		got, err := pairs(ctx, c, check.query)
		if err != nil {
			return nil, err
		}
		if check.kind == "column" && len(got) == 0 {
			return []string{"table nvl_activity_entries is missing"}, nil
		}
		for name, want := range check.want {
			if got[name] != want {
				problems = append(problems, fmt.Sprintf("%s %s is %q, want %q", check.kind, name, got[name], want))
			}
		}
	}
	required, err := pairs(ctx, c, requiredSQL)
	if err != nil {
		return nil, err
	}
	for name := range required {
		if _, ok := wantColumns[name]; !ok {
			problems = append(problems, fmt.Sprintf("column %s is not ours and has no default, so entries cannot be stored", name))
		}
	}
	slices.Sort(problems)
	return problems, nil
}

func pairs(ctx context.Context, c Conn, query string) (map[string]string, error) {
	rows, err := c.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
