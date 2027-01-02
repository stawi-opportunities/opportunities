# Connected-email linking and evaluation (P1-01)

This document describes how `pkg/emailinsight` links a classified email to one
of the candidate's own applications, how confidence thresholds are applied per
kind, and how the mailbox linking quality is evaluated. The real 300-email
human-labelled measurement is still outstanding; see the blocker section below.

## Deterministic linking

The LLM classifier still proposes a kind, a confidence and an optional
`application_id`. That guess is not trusted on its own. The worker validates,
overrides or augments it with deterministic evidence from the candidate's real
applications and the bounded message metadata:

- **Thread continuity** — an earlier signal in the same candidate + connection
  thread linked to one application. Conflicting thread links fail closed.
- **Sender domain** — the derived sender domain matches the registrable domain
  of the application's own job/apply URL or the employer's derived domain.
  Consumer mailbox domains (Gmail, Outlook, etc.) never match. Lookalike labels
  and unrelated-root subdomains (for example `acme-jobs.evil.test` or
  `acme.evil.test` for Acme Ltd) never match. A known ATS domain only matches
  when that same ATS domain is recorded on the application's URL; it does not
  identify an employer by itself.
- **Role title similarity** — tokenised role/subject similarity against the
  application title, stripping generic email wording such as "interview
  invitation" and "offer".
- **Timing after the application** — a message received before the application
  time (15 minute clock-skew tolerance) is never linked.
- **Employer name** — normalised employer match (legal suffix such as Ltd/Corp
  ignored) is supporting evidence, never enough on its own.

A link is accepted only when a single application clears the deterministic
score threshold. If multiple applications are equally or closely supported
(within the ambiguity margin), or if no deterministic evidence clears the
threshold, the signal is stored **unlinked** with an empty stage suggestion.
LLM-only guesses are recorded as ignored, not linked.

Each signal stores:

| Column | Meaning |
|---|---|
| `link_method` | `thread_continuity`, `sender_domain`, `role_title`, `employer`, or empty when unlinked |
| `link_confidence` | Deterministic link score, 0–1 (0 when unlinked) |
| `link_evidence` | Derived JSON metadata: boolean matches, role similarity, timing, counts, LLM validation/override flags, unlinked reason |

`link_evidence` never stores a raw sender address, message body, excerpt or
token. Sender matching uses only the derived domain label as privacy-safe
metadata. The existing short `excerpt` field and the rest of the signal's
approved fields are unchanged.

## Per-kind confidence thresholds

`ThresholdForKind` applies proposed per-kind defaults layered above the global
`EMAIL_INSIGHT_MIN_CONFIDENCE` floor; `Worker.KindThresholds` can override any
kind without changing the floor. A signal is stored only when its classifier
confidence clears the effective threshold for its kind. Defaults are in
`pkg/emailinsight/thresholds.go` and are fixture-tuned proposed values, not
production measurements.

## Evaluation harness

`pkg/emailinsight/eval.go` provides:

- `EvaluateSamples(samples, thresholds)` — precision and recall per kind,
  aggregate interview-detection precision/recall (proposed Phase 1 exit is
  ≥90% interview precision), and deterministic linking precision/recall/
  accuracy.
- `TuneKindThresholds(samples, targetPrecision)` — threshold sweep per kind.
- `LoadLabelledSamples(path)` — JSONL loader for labelled samples.

The sample format contains only derived metadata (`from_domain`, subject, role,
employer, timestamps), application cards, predicted labels and human labels.
It has no raw mailbox bodies or sender addresses. A real sample must set
`"label_source":"human"` and `"human_labelled":true`.

Synthetic fixture check (reproducible, **not production labelling**):

```sh
go test ./tests/eval/emailinsight -run TestEmailInsightSyntheticFixtureEval -v
```

The code-generated 320-email synthetic fixture in
`tests/eval/emailinsight/synthetic.go` exercises every signal kind and positive
/ negative linking scenarios. On the current fixture, using the proposed
thresholds, the harness reports per-kind precision/recall, interview precision
95.77% (68 TP / 3 FP / 12 FN) and link accuracy 100%. These are **synthetic
fixture results only**; they do not substitute for the human-labelled sample
and must not be reported as production precision.

## Remaining blocker: real 300-email human-labelled sample

No real human-labelled corpus is committed in this repository or available in
the environment. Until at least 300 real job emails are collected, consented,
human-labelled and evaluated, P1-01 stays `[~] In progress` and the ≥90%
interview-detection precision claim remains unverified.

Proposed collection plan (subject to privacy/owner approval):

1. Use a consented internal test mailbox/seekers who explicitly opt in to
   evaluation; strip bodies, full sender addresses, attachments and tokens
   before export. Keep derived metadata only.
2. Label each email for true relevance/kind (all signal kinds plus unrelated)
   and true linked application id (or none). Blind-label and reconcile
   disagreements; record `label_source: "human"` and `human_labelled: true`.
3. Store the JSONL outside the repo if it contains any non-synthetic data, or
   in a restricted data store; load it with:

   ```sh
   EMAIL_INSIGHT_LABELLED_SAMPLE=/secure/labelled-300.jsonl \
     go test ./tests/eval/emailinsight -run TestLoadLabelledSamplesAndRealGate -v
   ```

4. The gate requires at least 300 human-labelled samples and fails if the
   proposed interview precision is below 90%. Then retune per-kind thresholds
   with `TuneKindThresholds` and record the measured per-kind precision/recall
   and date in this document before marking P1-01 done.
