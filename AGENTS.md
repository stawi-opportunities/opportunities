# Agent instructions

This repository is the Stawi opportunities platform (Stawi CV for seekers, Stawi Hire for employers).

## Source of work

The agent-ready backlog is [`docs/roadmap/backlog.md`](docs/roadmap/backlog.md).

Read [`docs/roadmap/README.md`](docs/roadmap/README.md) first, then the backlog item you are taking. Supporting context:

- [`docs/roadmap/execution-plan.md`](docs/roadmap/execution-plan.md) — train order, first PRs, owner gates, and mapping to the `AU-01`…`AU-15` applicant audit
- [`docs/roadmap/audit.md`](docs/roadmap/audit.md)
- [`docs/roadmap/roadmap-to-5.md`](docs/roadmap/roadmap-to-5.md)
- [`docs/roadmap/outcome-evidence.md`](docs/roadmap/outcome-evidence.md)
- [`docs/roadmap/trust-signals.md`](docs/roadmap/trust-signals.md)
- [`docs/roadmap/pricing.md`](docs/roadmap/pricing.md)

Pick one open item unless the item names a dependency that must land first. One item is one pull request unless the item says otherwise. Use `execution-plan.md` for sequencing, the pre-allowlist hardening slices, and owner-confirmation gates; do not start an AU-only extension as core roadmap work.

When you ship an item, update that item's status in `docs/roadmap/backlog.md` (`[ ] Open`, `[~] In progress`, `[!] Blocked`, `[x] Done`) and add the PR link. Update the corresponding AU item in `docs/superpowers/specs/2027-01-01-applicant-usefulness-audit.md` when it shares the same acceptance criteria.

Do not invent product behaviour. Keep proposed work marked as proposed. Keep estimates marked as estimates.

## Before touching Go

Load Peter's skills from [pitabwire/agents](https://github.com/pitabwire/agents) and follow them:

- [`skills/golang-patterns`](https://github.com/pitabwire/agents/tree/main/skills/golang-patterns)
- [`skills/testing-go`](https://github.com/pitabwire/agents/tree/main/skills/testing-go)

## Hard rules

- No ad-hoc goroutines or tickers. Use frame-managed background work (`pkg/background`).
- Periodic work goes through Trustage schedules registered idempotently at setup (`definitions/trustage`).
- No database locks of any kind: no advisory locks, no `SELECT FOR UPDATE`. Use portable GORM with idempotency keys and conditional updates.

Existing locks, bare goroutines, and in-process tickers are inventoried in the audit. New code must not add more. Replacing the existing ones is backlog work, starting in Phase 0.
