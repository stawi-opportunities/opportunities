#!/usr/bin/env bash
# Prints the read-only SQL that must return no rows on a prod database before
# a release that changes how the schema is built (see docs/ops/schema-deploy.md).
#
#   scripts/schema-precheck-sql.sh crawl   | psql "$CRAWL_DATABASE_URL"
#   scripts/schema-precheck-sql.sh product | psql "$PRODUCT_DATABASE_URL"
#
# 1. no migration recorded but not applied;
# 2. every index of the recorded schema (tests/schema/testdata/<db>.schema)
#    already exists, so AutoMigrate never builds a large index on a live table.
set -euo pipefail

db="${1:?usage: $0 crawl|product}"
golden="$(dirname "$0")/../tests/schema/testdata/${db}.schema"
[ -f "$golden" ] || { echo "no recorded schema: $golden" >&2; exit 1; }

echo "-- pending migrations (expect no rows)"
echo "SELECT name FROM migrations WHERE applied_at IS NULL;"
echo "-- indexes of the recorded schema missing from the database (expect no rows)"
echo "SELECT want.indexname FROM (VALUES"
awk '$1 == "idx" { printf "%s  (\x27%s\x27)", sep, $2; sep = ",\n" } END { print "" }' "$golden"
echo ") AS want(indexname)"
echo "WHERE NOT EXISTS (SELECT 1 FROM pg_indexes i WHERE i.schemaname = 'public' AND i.indexname = want.indexname);"
