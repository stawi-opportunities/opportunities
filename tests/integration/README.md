# Integration tests

Integration tests use `pgvector/pgvector:pg16` through testcontainers, with
every statement going through a Frame pool. The schema is built the way the
setup Jobs build it: the vector extension, AutoMigrate of the gorm models,
then the capability SQL. They validate the schema, leased queue behavior, canonical identity, source reconciliation,
and append-only trigger guards.

Run the ingestion suite with:

```bash
go test -tags=integration -count=1 -timeout=5m ./pkg/jobqueue
```
