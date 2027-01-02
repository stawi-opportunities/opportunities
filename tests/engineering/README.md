# Engineering guards (P0-02)

`go test ./tests/engineering` fails when non-test Go code adds:

- database locks: `pg_advisory*`, `FOR UPDATE`, `FOR NO KEY UPDATE`,
  `SKIP LOCKED`, or GORM `clause.Locking`;
- bare goroutines (`go` statements);
- in-process periodic tickers (`time.NewTicker` / `time.Tick`).

Comments are stripped before scanning, while string literals are retained so
SQL lock clauses are still detected. The current inventory is the allowlist in
[`docs/roadmap/engineering-guard-allowlist.json`](../../docs/roadmap/engineering-guard-allowlist.json),
which comes from the P0-01 inventory documented in
[`docs/roadmap/engineering-inventory.md`](../../docs/roadmap/engineering-inventory.md). Counts are per file and category:

- a higher count than the allowlist fails as a new violation;
- a lower count fails as a stale allowlist entry so fixes must burn it down;
- deleting an entry is allowed only after the code site is fixed (never add a
  new allowance without maintainer approval).

After intentionally removing existing sites, regenerate the exact inventory:

```bash
UPDATE_ENGINEERING_ALLOWLIST=1 go test ./tests/engineering -run TestEngineeringGuards
```
