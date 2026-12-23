package main

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.laravel.com/laraveltest"
)

func TestDemo(t *testing.T) {
	dsn := os.Getenv("NVL_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set NVL_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	pg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("NVL_TEST_POSTGRES_DSN is not a valid connection string")
	}
	admin, schema := stdlib.OpenDB(*pg), "nvl_activity_"+strings.ToLower(rand.Text())
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	cfg := laraveltest.Config()
	cfg.Database.URL, cfg.Database.Init = dsn, []string{"SET search_path TO " + schema}
	client := laraveltest.New(t, options(cfg))
	client.Command("migrate").AssertSuccessful()
	client.Command("demo").AssertSuccessful().
		AssertOutputContains("The order is still paid").
		AssertOutputContains("Alice changed the status from new to paid").
		AssertOutputContains("Alice created this order")
}
