# Email insight evaluation harness

Reproducible harness for P1-01 mailbox classification/linking quality. See
`docs/ops/email-insight-eval.md` for the full design and the outstanding
human-labelled sample blocker.

## Run the synthetic fixture

```sh
go test ./tests/eval/emailinsight -run TestEmailInsightSyntheticFixtureEval -v
```

`SyntheticSamples()` in `synthetic.go` deterministically generates 320
synthetic emails (`label_source: "synthetic_fixture"`, `human_labelled: false`)
covering every kind and positive/negative linking scenarios. The test logs
per-kind precision/recall, interview precision/recall and linking metrics.
Fixture results are reported separately and are **not** production
measurements.

## Run the real labelled sample gate

Expected sample format: one JSON object per line matching
`emailinsight.LabelledSample` (`pkg/emailinsight/eval.go`), with at least 300
lines where `label_source` is `"human"` and `human_labelled` is `true`. Do not
commit real mailbox content, raw sender addresses or bodies.

```sh
EMAIL_INSIGHT_LABELLED_SAMPLE=/secure/labelled-300.jsonl \
  go test ./tests/eval/emailinsight -run TestLoadLabelledSamplesAndRealGate -v
```

The test skips with an explanation when the env var is unset (the current
repo state); when set it fails if fewer than 300 human-labelled samples exist
or if interview detection precision is below 90% (proposed Phase 1 exit).

## Threshold sweep

`TestTuneKindThresholdsOnSyntheticFixture` exercises
`emailinsight.TuneKindThresholds` with a 90% precision target. Use the same
function on the real sample to tune per-kind thresholds, then update
`pkg/emailinsight/thresholds.go` with dated measured evidence.
