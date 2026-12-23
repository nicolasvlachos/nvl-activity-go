# Operations

## Migration

With Laravel Go, set `Migrations: true` and run `migrate`. Elsewhere, call `postgres.Migrate`. Both create `nvl_activity_entries` in the current schema, or check the existing table and fail if it differs. You may add indexes, and columns that are nullable or have a default. The package never drops the table.

Entries use the same database connection as the change they describe. To capture models on another Laravel Go connection, that database needs the table too: run `postgres.Install` in one of its migrations. Then list the connection in `Options.Connections`, so that the purge and doctor commands cover it.

## Size

A typical entry with one to three changes takes about 490 bytes, of which 290 are indexes: about 490 MB per million entries. Reading a page takes the same time at any size, with one exception. If a subject has tens of thousands of entries and the reader may not see most of them, finding the rest took 0.14 seconds at a million entries.

## Purge

`nvl:activity:purge` deletes entries past their retention, counted from when they were recorded. It deletes 1,000 at a time and starts no new batch after five minutes. Change these with `--batch` and `--max-time`. Several can run at once. If a batch fails, the batches before it stay deleted and the command says how many entries that was. `SchedulePurge` runs it daily.

Entries kept forever, and entries whose event has left the catalog, are never purged.

## Doctor

`nvl:activity:doctor` changes nothing. It fails when the table, a column or an index is missing or different, or when entries expired more than 48 hours ago. It also lists stored events that are not in the catalog, without failing.

## Tests

`make check` tests every module. Set `NVL_TEST_POSTGRES_DSN` to an isolated database whose user may create schemas. Without it, the PostgreSQL tests are skipped and the script says so. `make fuzz` runs the fuzz tests. For timings, run `go test -run '^$' -bench .` in `test/integration/postgres` and `activity/present`.

Tests of the public API are in `test/api`. The few beside the source files check unexported code. `activity/database/databasetest` holds the suite that every repository must pass.
