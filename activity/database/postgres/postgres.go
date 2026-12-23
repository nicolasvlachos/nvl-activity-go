// Package postgres stores entries in PostgreSQL through database/sql. The
// application registers the driver.
package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nicolasvlachos/nvl-activity-go/activity"
)

// Conn is implemented by *sql.DB, *sql.Conn and *sql.Tx.
type Conn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type Repository struct {
	conn func(context.Context) (Conn, error)
}

var _ activity.Repository = (*Repository)(nil)

// New uses one connection pool or transaction. To record in a transaction,
// build a service on New(tx).
func New(c Conn) *Repository {
	return NewFunc(func(context.Context) (Conn, error) { return c, nil })
}

// NewFunc asks conn for the connection of every call, for frameworks that
// carry the transaction in the context.
func NewFunc(conn func(context.Context) (Conn, error)) *Repository {
	return &Repository{conn: conn}
}

const columns = `id, event, subject_type, subject_id, actor_type, actor_id, changes, context, batch_id, occurred_at, recorded_at`

func (r *Repository) Insert(ctx context.Context, e activity.Entry) (*activity.Entry, error) {
	c, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	changes := make(map[string]json.RawMessage, len(e.Changes))
	for _, x := range e.Changes {
		changes[x.Field] = slices.Concat([]byte("["), orNull(x.Old), []byte(","), orNull(x.New), []byte("]"))
	}
	var subjectType, subjectID, batch sql.NullString
	if e.Subject != nil {
		subjectType = sql.NullString{String: e.Subject.Type, Valid: true}
		subjectID = sql.NullString{String: e.Subject.ID, Valid: true}
	}
	if e.BatchID != "" {
		batch = sql.NullString{String: string(e.BatchID), Valid: true}
	}
	result, err := c.ExecContext(ctx, `INSERT INTO nvl_activity_entries (`+columns+`)
VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9, $10, $11) ON CONFLICT (id) DO NOTHING`,
		string(e.ID), e.Event, subjectType, subjectID, e.Actor.Type, e.Actor.ID, object(changes), object(e.Context),
		batch, e.OccurredAt, e.RecordedAt)
	if err != nil {
		return nil, retryable(err)
	}
	if n, err := result.RowsAffected(); err != nil || n == 1 {
		return nil, err
	}
	old, err := scan(c.QueryRowContext(ctx, `SELECT `+columns+` FROM nvl_activity_entries WHERE id = $1`, string(e.ID)))
	if errors.Is(err, sql.ErrNoRows) {
		// The row exists outside this snapshot, or was purged just now.
		return nil, activity.ErrRetryTransaction
	}
	if err != nil {
		return nil, retryable(err)
	}
	return &old, nil
}

func orNull(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return json.RawMessage("null")
	}
	return raw
}

// object joins values that are JSON already. json.Marshal would parse them.
func object(values map[string]json.RawMessage) string {
	var b strings.Builder
	b.WriteByte('{')
	for name, raw := range values {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(name) // a string always encodes
		b.Write(key)
		b.WriteByte(':')
		b.Write(orNull(raw))
	}
	b.WriteByte('}')
	return b.String()
}

// retryable recognizes serialization failures and deadlocks from any driver
// whose errors expose SQLState, such as pgx and lib/pq.
func retryable(err error) error {
	var state interface{ SQLState() string }
	if errors.As(err, &state) && (state.SQLState() == "40001" || state.SQLState() == "40P01") {
		return fmt.Errorf("%w: %w", activity.ErrRetryTransaction, err)
	}
	return err
}

type row interface{ Scan(...any) error }

func scan(r row) (activity.Entry, error) {
	var e activity.Entry
	var subjectType, subjectID, batch sql.NullString
	var changes, values []byte
	err := r.Scan(&e.ID, &e.Event, &subjectType, &subjectID, &e.Actor.Type, &e.Actor.ID,
		&changes, &values, &batch, &e.OccurredAt, &e.RecordedAt)
	if err != nil {
		return e, err
	}
	if subjectType.Valid {
		e.Subject = &activity.Subject{Type: subjectType.String, ID: subjectID.String}
	}
	e.BatchID = activity.BatchID(batch.String)
	e.OccurredAt, e.RecordedAt = e.OccurredAt.UTC(), e.RecordedAt.UTC()
	if e.Changes, err = readChanges(changes); err != nil {
		return e, fmt.Errorf("activity: stored changes are damaged: %w", err)
	}
	if e.Context, err = readContext(values); err != nil {
		return e, fmt.Errorf("activity: stored context is damaged: %w", err)
	}
	return e, nil
}

// readChanges reads {"field": [old, new]}, in the order of the field names.
func readChanges(raw []byte) ([]activity.StoredChange, error) {
	if string(raw) == "{}" {
		return []activity.StoredChange{}, nil
	}
	var stored map[string][]json.RawMessage
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	out := make([]activity.StoredChange, 0, len(stored))
	for field, pair := range stored {
		if len(pair) != 2 {
			return nil, fmt.Errorf("%d values for one field", len(pair))
		}
		before, err := activity.Canonical(orNull(pair[0]))
		if err != nil {
			return nil, err
		}
		after, err := activity.Canonical(orNull(pair[1]))
		if err != nil {
			return nil, err
		}
		out = append(out, activity.StoredChange{Field: field, Old: before, New: after})
	}
	slices.SortFunc(out, func(a, b activity.StoredChange) int { return cmp.Compare(a.Field, b.Field) })
	return out, nil
}

func readContext(raw []byte) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	if string(raw) == "{}" {
		return out, nil
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	for k, v := range out {
		var err error
		if out[k], err = activity.Canonical(orNull(v)); err != nil { // jsonb has its own spacing and key order
			return nil, err
		}
	}
	return out, nil
}

// conditions numbers its arguments as it grows.
type conditions struct {
	parts []string
	args  []any
}

func (c *conditions) arg(v any) string {
	c.args = append(c.args, v)
	return fmt.Sprintf("$%d", len(c.args))
}

func (c *conditions) add(part string) { c.parts = append(c.parts, part) }

func (c *conditions) where() string {
	if len(c.parts) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(c.parts, " AND ")
}

func (r *Repository) Query(ctx context.Context, q activity.Query) ([]activity.Entry, error) {
	c, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	var w conditions
	if q.Subject != nil {
		w.add("subject_type = " + w.arg(q.Subject.Type) + " AND subject_id = " + w.arg(q.Subject.ID))
	}
	if q.SubjectType != "" {
		w.add("subject_type = " + w.arg(q.SubjectType))
	}
	if q.Events != nil {
		names := make([]string, len(q.Events))
		for i, e := range q.Events {
			names[i] = w.arg(e)
		}
		w.add("event IN (" + strings.Join(names, ", ") + ")")
	}
	if q.Actor != nil {
		w.add("actor_type = " + w.arg(q.Actor.Type) + " AND actor_id = " + w.arg(q.Actor.ID))
	}
	if q.BatchID != "" {
		w.add("batch_id = " + w.arg(string(q.BatchID)))
	}
	if !q.From.IsZero() {
		w.add("occurred_at >= " + w.arg(q.From.UTC()))
	}
	if !q.Until.IsZero() {
		w.add("occurred_at < " + w.arg(q.Until.UTC()))
	}
	if q.After != nil {
		w.add("(occurred_at, id) < (" + w.arg(q.After.OccurredAt) + ", " + w.arg(string(q.After.ID)) + ")")
	}
	query := `SELECT ` + columns + ` FROM nvl_activity_entries` + w.where() + ` ORDER BY occurred_at DESC, id DESC LIMIT ` + w.arg(q.Limit)
	rows, err := c.QueryContext(ctx, query, w.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []activity.Entry
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *Repository) Find(ctx context.Context, id activity.EntryID) (activity.Entry, error) {
	c, err := r.conn(ctx)
	if err != nil {
		return activity.Entry{}, err
	}
	e, err := scan(c.QueryRowContext(ctx, `SELECT `+columns+` FROM nvl_activity_entries WHERE id = $1`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return activity.Entry{}, activity.ErrNotFound
	}
	return e, err
}

// expiries renders the rules as a VALUES list, which joins on the index.
func expiries(w *conditions, expired []activity.Expiry) string {
	values := make([]string, len(expired))
	for i, e := range expired {
		values[i] = "(" + w.arg(e.Event) + "::text, " + w.arg(e.Before.UTC().Truncate(time.Microsecond)) + "::timestamptz)"
	}
	return "(VALUES " + strings.Join(values, ", ") + ") AS x (event, before)"
}

func (r *Repository) Purge(ctx context.Context, expired []activity.Expiry, limit int) (int, error) {
	if len(expired) == 0 {
		return 0, nil
	}
	c, err := r.conn(ctx)
	if err != nil {
		return 0, err
	}
	var w conditions
	query := `WITH doomed AS MATERIALIZED (
    SELECT a.id FROM ` + expiries(&w, expired) + `
    JOIN nvl_activity_entries a ON a.event = x.event AND a.recorded_at < x.before
    LIMIT ` + w.arg(limit) + ` FOR UPDATE OF a SKIP LOCKED
) DELETE FROM nvl_activity_entries a USING doomed WHERE a.id = doomed.id`
	result, err := c.ExecContext(ctx, query, w.args...)
	if err != nil {
		return 0, retryable(err)
	}
	n, err := result.RowsAffected()
	return int(n), err
}

func (r *Repository) HasExpired(ctx context.Context, expired []activity.Expiry) (bool, error) {
	if len(expired) == 0 {
		return false, nil
	}
	c, err := r.conn(ctx)
	if err != nil {
		return false, err
	}
	var w conditions
	query := `SELECT EXISTS (SELECT FROM ` + expiries(&w, expired) + `
JOIN nvl_activity_entries a ON a.event = x.event AND a.recorded_at < x.before)`
	var found bool
	err = c.QueryRowContext(ctx, query, w.args...).Scan(&found)
	return found, err
}

// eventsSQL jumps from one event name to the next in the index instead of
// reading every row.
const eventsSQL = `WITH RECURSIVE names AS (
    (SELECT event FROM nvl_activity_entries ORDER BY event LIMIT 1)
    UNION ALL
    SELECT (SELECT a.event FROM nvl_activity_entries a WHERE a.event > names.event ORDER BY a.event LIMIT 1)
    FROM names WHERE names.event IS NOT NULL
) SELECT event FROM names WHERE event IS NOT NULL ORDER BY event`

func (r *Repository) Inspect(ctx context.Context) (activity.Inspection, error) {
	c, err := r.conn(ctx)
	if err != nil {
		return activity.Inspection{}, err
	}
	problems, err := inspect(ctx, c)
	if err != nil || len(problems) > 0 {
		return activity.Inspection{Problems: problems}, err
	}
	rows, err := c.QueryContext(ctx, eventsSQL)
	if err != nil {
		return activity.Inspection{}, err
	}
	defer rows.Close()
	var out activity.Inspection
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return out, err
		}
		out.Events = append(out.Events, name)
	}
	return out, rows.Err()
}
