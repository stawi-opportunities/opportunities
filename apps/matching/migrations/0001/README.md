# Product database (matching setup Job)

The gorm models in `migrate.Models()` own the schema: tables, columns
(including the pgvector `embedding` and generated `search_tsv` columns),
indexes (including HNSW and partial indexes) and CHECK constraints. A fresh
database sets itself up from them through AutoMigrate.

`migrate.Run` creates the `vector` extension first (the vector columns need
the type), then runs AutoMigrate, then this directory's SQL, which holds only
what gorm cannot express: the append-only triggers on the event tables, the
optional lakebase BM25 index and the row-level security policies on
`candidate_match_feedback` (each seeker sees only their own match feedback)
and `candidate_portfolio_items` (each seeker reaches only their own
portfolio; the service scope reads, the admin scope moderates). `tests/schema` pins the resulting schema.
