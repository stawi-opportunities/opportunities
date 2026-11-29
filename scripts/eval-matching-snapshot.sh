#!/usr/bin/env bash
# Dumps a read-only snapshot of the live catalogue for the matching eval
# (tests/eval/matching, `make eval-matching`). Every active, visible listing
# with its pgvector embedding, gzipped CSV. Runs in a read-only transaction.
#
#   PRODUCT_DATABASE_URL=... scripts/eval-matching-snapshot.sh ~/.cache/stawi-eval/catalogue.csv.gz
#
# Use the matching app role (never a superuser). The DSN is read from the
# environment and never printed.
set -euo pipefail

out="${1:?usage: $0 <out.csv.gz>}"
: "${PRODUCT_DATABASE_URL:?set PRODUCT_DATABASE_URL (matching app role)}"
psql_cmd=(psql)
if ! command -v psql >/dev/null 2>&1; then
  psql_cmd=(docker run --rm -i --network host -e PGOPTIONS postgres:18 psql)
fi
export PGOPTIONS='-c default_transaction_read_only=on'
mkdir -p "$(dirname "$out")"
"${psql_cmd[@]}" "$PRODUCT_DATABASE_URL" -v ON_ERROR_STOP=1 -c "\copy (
  SELECT canonical_id, slug, kind, title, COALESCE(description,'') AS description,
         COALESCE(issuing_entity,'') AS issuing_entity, COALESCE(country,'') AS country,
         COALESCE(region,'') AS region, COALESCE(city,'') AS city, remote,
         COALESCE(employment_type,'') AS employment_type, COALESCE(seniority,'') AS seniority,
         status, hidden, first_seen_at, posted_at, attributes::text AS attributes, embedding::text AS embedding,
         embedding_version
    FROM opportunities
   WHERE status = 'active' AND NOT hidden AND embedding IS NOT NULL
   ORDER BY canonical_id) TO STDOUT WITH (FORMAT csv, HEADER true)" | gzip > "$out"
echo "wrote $(zcat "$out" | tail -n +2 | wc -l) listings to $out"
