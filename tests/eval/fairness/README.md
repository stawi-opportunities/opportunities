# Fairness eval (CI gate)

This eval is a **deterministic synthetic fixture**, not a production
measurement. It runs with the ordinary Go unit-test suite:

```bash
go test ./tests/eval/fairness -count=1
# or
make eval-fairness
```

`fixture.json` contains invented group counts and exposure counts. The test
expands them into the aggregate `pkg/fairness` input shape and checks:

- match and verified-interview gap computation against the transparent
  reference rule, including the strict >5 percentage-point threshold;
- k>=5 suppression of small cells, small positive numerators, and the
  complementary-suppression rule that removes every cell and the pooled
  occupation row for an occupation with a withheld proxy cell;
- email-only interviews are reported separately and never added to the
  headline verified rate;
- exposure gaps across comparable listings and suppression of small exposure
  cells;
- the report format is deterministic, aggregate-only, includes methodology,
  coverage and limitations, and never leaks internal candidate or listing
  keys.

It makes no live database query and never claims production numbers. The live
report is computed by `GET /_admin/fairness/report` and published by
`GET /public/fairness-report` (and the `/fairness/` page) from real aggregate
queries; when suppression or missing evidence prevents a measurement the
report says `insufficient_data` with the summary prefix **"Insufficient data /
no gaps measurable yet"**.
