# Changelog

This project follows [semantic versioning](https://semver.org).

## v0.3.0 · 2026-12-24

The first supported release. v0.1.0 and v0.1.1 are retracted: they had a different package layout.

Coming from v0.1, only the import paths change:

| Before | Now |
|---|---|
| `nvl-activity-go` | `nvl-activity-go/activity` |
| `nvl-activity-go/present` | `nvl-activity-go/activity/present` |
| `nvl-activity-go/repository/postgres` | `nvl-activity-go/activity/database/postgres` |
| `nvl-activity-go/repository/memory` | `nvl-activity-go/activity/database/memory` |
| `nvl-activity-go/repository/repotest` | `nvl-activity-go/activity/database/databasetest` |

Included:

- Event catalog, recording with safe retries, timelines, lists, purge and doctor.
- PostgreSQL and in-memory repositories.
- Laravel Go adapter with automatic model capture, including soft deletes, restores, batches and context.
- `present` package: readable sentences and JSON for a frontend, with names, formats and translation.
