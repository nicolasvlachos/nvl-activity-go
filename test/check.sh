#!/usr/bin/env bash
# Checks every module. PostgreSQL tests need NVL_TEST_POSTGRES_DSN.
set -euo pipefail
cd "$(dirname "$0")/.."
bad="$(gofmt -l .)"
if [[ -n "$bad" ]]; then printf 'Unformatted files:\n%s\n' "$bad"; exit 1; fi
if [[ -n "$(go list -m all | tail -n +2)" ]]; then echo 'The core must use only the standard library'; exit 1; fi
if [[ -z "${NVL_TEST_POSTGRES_DSN:-}" ]]; then echo 'SKIPPED: PostgreSQL tests (NVL_TEST_POSTGRES_DSN is not set)'; fi
for dir in . test/integration/postgres adapters/laravel; do
  echo "== $dir =="
  (cd "$dir" && go mod tidy -diff && go vet ./... && go test -race -count=1 ./...)
done
