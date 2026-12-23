package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nicolasvlachos/nvl-activity-go/activity"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/memory"
	"github.com/nicolasvlachos/nvl-activity-go/activity/database/postgres"
)

func benchService(b *testing.B, r activity.Repository) *activity.Service {
	b.Helper()
	s, err := activity.New(activity.Config{Repository: r,
		Authorizer: activity.AuthorizerFunc(func(context.Context, activity.Actor, activity.Action, activity.Target) error { return nil }),
		Events: []activity.Event{{Name: "order.updated", SubjectTypes: []string{"order"}, ChangeFields: []string{"name", "price", "status"},
			ContextFields: []string{"reason"}, Retention: activity.Forever()}}})
	if err != nil {
		b.Fatal(err)
	}
	return s
}

var benchInput = activity.RecordInput{Event: "order.updated", Subject: &order, Context: map[string]any{"reason": "customer called"},
	Changes: []activity.Change{{Field: "name", Old: "Lamp", New: "Desk lamp"}, {Field: "price", Old: 4900, New: 5900}, {Field: "status", Old: "draft", New: "published"}}}

// BenchmarkRecord without a database shows the cost of the package itself.
func BenchmarkRecord(b *testing.B) {
	s := benchService(b, memory.New())
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Record(b.Context(), alice, benchInput); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPostgres measures one transaction per entry and pages of 100.
func BenchmarkPostgres(b *testing.B) {
	dsn := os.Getenv("NVL_TEST_POSTGRES_DSN")
	if dsn == "" {
		b.Skip("set NVL_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		b.Fatal("NVL_TEST_POSTGRES_DSN is not a valid connection string")
	}
	pool := stdlib.OpenDB(*cfg)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.ExecContext(b.Context(), "CREATE TEMPORARY TABLE pg_temp_starts_here (); SET search_path TO pg_temp; SET synchronous_commit TO off"); err != nil {
		b.Fatal(err)
	}
	if err := postgres.Migrate(b.Context(), pool); err != nil {
		b.Fatal(err)
	}
	s := benchService(b, postgres.New(pool))
	b.Run("record", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := s.Record(b.Context(), alice, benchInput); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("timeline", func(b *testing.B) {
		for range 100 {
			in := benchInput
			in.OccurredAt = time.Now()
			if _, err := s.Record(b.Context(), alice, in); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportAllocs()
		for b.Loop() {
			if p, err := s.Timeline(b.Context(), alice, order, activity.PageInput{Limit: 100}); err != nil || len(p.Entries) != 100 {
				b.Fatal(len(p.Entries), err)
			}
		}
	})
}
