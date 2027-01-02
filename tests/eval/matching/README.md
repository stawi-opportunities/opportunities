# CV-to-role matching eval

Measures what a new user sees after uploading a CV: 41 realistic CVs
(`cvs/`, Kenya, Nigeria, Ghana, Uganda, South Africa and remote-only seekers,
from recent graduates to senior managers) run through the production upload
and refresh code against a snapshot of the live catalogue, and the matches
feed each would show is graded.

```
make eval-matching-snapshot PRODUCT_DATABASE_URL=...   # read-only, matching app role
make eval-matching EVAL_AI_BASE_URL=http://<ai-gateway>  # Docker + the AI gateway
make eval-matching EVAL_AI_BASE_URL=... EVAL_FLAGS='-args -update-baseline'
make eval-matching EVAL_AI_BASE_URL=... EVAL_FLAGS='-args -only=ke-nurse-icu-senior,ng-accountant-mid'
make eval-matching EVAL_AI_BASE_URL=... EVAL_FLAGS='-args -no-judge'   # rank and report only
EVAL_DEBUG=1 make eval-matching ...   # per case: why retrieved listings were dropped
EVAL_FLOOR=0.15 make eval-matching ...  # calibration: grade what lies under the show floor
EVAL_SUPPLY=1 go test -tags 'integration eval' -run TestCatalogueSupply -v ./tests/eval/matching/
EVAL_STORED_VECTORS=1 make eval-matching ...  # use the snapshot's vectors as stored
```

Listing vectors: listings whose snapshot `embedding_version` predates
`extraction.DocumentEmbedVersion` (or snapshots without the column) are
re-embedded the way the worker embeds them now, cached next to the snapshot
(`<catalogue>.reembed.jsonl`), so the eval measures the current document
format before and after the production backfill. The snapshot script dumps
`embedding_version`, so it needs the column (the matching setup Job adds it).

With the committed sectioning and verdicts a run takes about 30 seconds and
makes no chat-model calls; only new (CV, listing) pairs are judged.

## What runs

- `cases.json`: per CV, the ground truth a person would expect, written by
  hand: home country, countries they accept on-site work in, remote
  preference, languages, seniority band and the bands they would accept,
  fields, expected roles, acceptable neighbouring roles and examples of wrong
  matches.
- `extracted/`: the CV sectioning (the production `ExtractCV` call) per case,
  committed so the ranking part is reproducible. `-refresh-extract` re-runs it.
- The catalogue snapshot (`scripts/eval-matching-snapshot.sh`, every active
  listing with its stored embedding) is loaded into a pgvector container with
  the greenfield product schema. Listing ages are shifted to the snapshot day.
- Per CV: profile merge and `candidate_profiles` row, placement rebuild and
  embedding (upload), then `candidatestore.SeekerForMatch` and
  `matching.MatchInvoke` exactly as `POST /me/matches/refresh` does, and the
  matches feed order (effective score, floor `FreeShortlistMinScore`).

## Grading

Each listing in a CV's top 10 is checked twice:

- Hard rules (`rules.go`, written independently of the matcher's own rules so
  the eval does not grade the system against itself): location against the
  case's accepted countries and remote preference, seniority band from the
  title against the acceptable bands, posting language, and the case's
  wrong-role phrases.
- The local model as judge (`judge.go`, via the AI gateway), reading the
  hand-written criteria and the start of the CV, not the system's profile:
  field match / adjacent / wrong, seniority, location, relevant.

A listing is relevant when the judge says so and no hard rule fails; it is
glaring when any hard rule fails or the judge calls the field wrong. Verdicts
are cached in `judgments.json` (keyed by prompt version, case criteria and
listing), so reruns only ask about new pairs.

Metrics (`baseline.json`; `baseline-main.json` is the matcher before the
seeker fit rules, on the same snapshot and judge): precision@3 and @10 over what is shown, strict
precision@3 (empty slots count as misses), glaring rate in the top 3 and 10,
location and seniority fit, coverage@3, empty cases and `empty_rate`,
`widen_cases` and `widen_matches` (automatic coverage recovery applied /
additional matches added). `thresholds.json` fails the run on regression; the
precision and glaring-match thresholds are unchanged. `max_empty_rate` is
supported for the proposed Phase 2 <=30% exit once the refreshed supply
snapshot is in place.

The judge is the same model family the product uses for CV sectioning, so its
verdicts were spot-checked by hand; read the report (`EVAL_REPORT_DIR`,
default `$TMPDIR/stawi-eval`) when a number moves.

## Widen coverage recovery

`matching.MatchInvoke` recovers an empty or thin shortlist (`< 3` matches) with
`pkg/matching/widen.go`: it ranks the existing reverse-KNN hits under the
offered widenings and applies only the automatic ones, which keep the seeker's
stated location/remote eligibility (`remote` roles for an on-site-only seeker
and one-level seniority widenings). `nearby` and `onsite` stay opt-in offers on
the empty-state / `POST /me/matches/widen`, because silently showing roles the
seeker said they cannot take would be a location mismatch. Widened matches
keep the show floor, occupation, language and eligibility gates, persist the
fit explanation/why reason (P1-15), record their widen kinds in
`candidate_matches.metadata.widened`, respect daily/weekly caps and obey the
existing not-for-me suppression on every read.

Auto-widen is gated by a deterministic synthetic fixture in the exact
feedback-export shape (`testdata/feedback_cases.jsonl`); it is fixture
evidence, not a production measurement:

```
go test ./tests/eval/matching -run TestFeedbackFixture -v
```

The gate asserts the fixture starts above 30% empty and ends at or below 30%
empty, observes widen recovery of empty and thin shortlists, keeps precision
>= 0.90 and glaring@10 <= 0.05, never shows the wrong-field decoy, preserves
reasons on widened rows, and leaves the remote-only on-site widening opt-in.

Real production eval on the committed 2026-11-29 snapshot (6722 listings,
measured 2 Jan 2027 with the cached snapshot and AI gateway; no new judge
calls): precision@3 0.95, precision@10 0.931, glaring@10 0, empty cases 29/41
(`empty_rate` 0.707), widen cases 0. That snapshot predates the P1-08 East
Africa supply and has no supply at all for 7 cases (`TestCatalogueSupply`:
nurses, pharmacist, farm manager, electrician, teacher and two others), so the
<=30% Phase 2 exit is **not** claimed on it; the widen suggestions that did add
matches were all opt-in nearby/on-site location changes, which the precision
and glaring rules correctly reject if applied silently. Re-run once the
refreshed catalogue/P1-08 supply exists:

```
EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue.csv.gz \
EVAL_AI_BASE_URL=http://<ai-gateway> \
go test -tags 'integration eval' -count=1 -run TestMatchingEval ./tests/eval/matching/
```

and add `"max_empty_rate": 0.30` to `thresholds.json` only when the refreshed
run meets it.

## Feedback-derived set

Real seekers' "Good match" / "Not for me" votes grade the matcher too. Export
them anonymised from the matching service and pass the file:

```
curl -H "X-Admin-Token: $ADMIN_SHARED_SECRET" -H "X-Export-Salt: $SALT" \
  "$MATCHING/_admin/matches/feedback/export?days=180" > ~/.cache/stawi-eval/feedback-cases.jsonl
make eval-matching EVAL_AI_BASE_URL=... EVAL_FEEDBACK_CASES=~/.cache/stawi-eval/feedback-cases.jsonl
```

Each case (one seeker) carries the matcher's features only (no personal
details) and labelled listing ids; seekers whose occupation and home
country fewer than 5 exported seekers share are left out. The seeker profile is rebuilt from the
features, its query text embedded (as `SeekerForMatch` does) and ranked
against the snapshot; the seeker's own votes are not applied, so the numbers
measure the matcher, not the hiding. Reported after the CV set
(`feedback-metrics-<stamp>.json` and the report's last section):

- precision@10: relevant / labelled among the listings the top 10 shows;
- not-for-me leak@10: not-relevant votes whose listing still reaches the top 10;
- good recall@10: relevant votes whose listing reaches the top 10;
- labels in catalogue: votes on listings the snapshot still has (only these
  are graded; take the snapshot soon after the export);
- empty cases and empty rate (empty / ranked; skipped seekers excluded);
- widen cases and widen matches (automatic widen recovery usage);
- glaring@10: shown labelled listings a seeker marked not-for-me with a hard
  reason (wrong location, field or level), over shown labelled listings.

The feedback set has no production thresholds yet: record a baseline from a few
weeks of votes first. Never commit an export; the committed
`testdata/feedback_cases.jsonl` is a deterministic synthetic fixture in the
same schema, used by the unit gate above.

## Catalogue supply

`TestCatalogueSupply` estimates, per case, how many live listings pass the
eval's location and language rules and have a title close to one of the
case's expected roles. Cases with no supply (nurses, pharmacist, farm
manager, electrician, teacher in the 2026-11 snapshot) can only be served by
sourcing more listings, not by matching; an empty shortlist is the honest
answer for them.

## Supplemented catalogue

`TestSupplementCatalogue` appends the listings a dry crawl of new sources
accepted (`cmd/recipe-verify -sample-out`, `EVAL_SUPPLEMENT_DIR`) to the
snapshot, so a source's effect on coverage and precision is measured before
it is seeded:

```
EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue.csv.gz EVAL_CATALOGUE_OUT=~/.cache/stawi-eval/catalogue-supp.csv.gz \
EVAL_SUPPLEMENT_DIR=<samples> EVAL_AI_BASE_URL=... go test -tags 'integration eval' -run TestSupplementCatalogue ./tests/eval/matching/
make eval-matching EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue-supp.csv.gz EVAL_AI_BASE_URL=...
```

Report both catalogues when calibrating: more supply brings more adjacent
roles (a school driver for a truck driver, a receptionist for a front-office
manager), which the plain catalogue never shows.
