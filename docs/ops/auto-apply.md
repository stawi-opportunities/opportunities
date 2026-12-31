# Consent-first auto-apply foundations

`pkg/applyengine` adds an explicit, adapter-based foundation for preparing and
submitting job applications from Stawi CV. It is opt-in, never submits without
an explicit candidate confirmation, never stores third-party ATS secrets, and
never uses scraping or browser automation. External adapters that cannot submit
server-side return an honest `assisted_prepare` / `external_deeplink` plan and
pack instead of claiming success.

## Target detection and registry

Core endpoints never branch on provider names. `applyengine.Registry` holds
registered `Adapter`s and one fallback adapter:

1. `InternalAdapter` (`stawi_cv`) matches Stawi CV posted jobs: listing
   `attributes.apply_channel` of `stawi_hire` or `stawi_post`, or source
   `stawi_hire`.
2. Detected ATS adapters (`ATSAdapter`) match using
   `pkg/destination.ATSPlatform(apply_url)`, an explicit `ats_platform`, or a
   destination/apply method attribute (`ats:<platform>`). The default wiring
   registers Greenhouse, Lever, Workable, Ashby, SmartRecruiters and Workday.
3. `ExternalAdapter` (`external`) is the fallback for every other external job
   with a valid http(s) apply URL; no URL yields `unsupported`.

`Registry.Resolve` also annotates closure from listing status, hidden state and
deadline. Closed jobs still produce a plan with `eligible: false`,
`blocked_reason: "job_closed"` and `mode: "unsupported"`, and submission is
refused.

## Modes and capability discovery

Every adapter returns `Capabilities`:

- `modes`: `auto_submit`, `assisted_prepare`, `external_deeplink`,
  `unsupported`;
- `supports_server_submit`, `requires_consent`, `requires_confirmation`;
- `third_party_credentials` (always false) and `browser_automation` (always
  false).

`auto_submit` means the server can submit **after** explicit candidate consent
and confirmation (Stawi CV / Stawi Hire jobs through `ApplyToJob`). It does not
mean background unattended submission.

`Plan` is the preview/consent surface: what will be submitted, required
candidate info/documents, missing profile items, warnings, mode, official apply
URL/instructions and a grounded `CandidatePack` built only from real candidate
profile fields.

## Adapter contract (`pkg/applyengine/types.go`)

```go
type Adapter interface {
    Capabilities(Opportunity) Capabilities
    Matches(Opportunity) bool
    Plan(context.Context, PlanRequest) (Plan, error)
    Submit(context.Context, SubmitRequest) (AdapterResult, error)
    Status(context.Context, StatusRequest) (SubmissionStatus, error)
}
```

Implementations must:

- match only the targets they genuinely own (or register the generic fallback);
- return an honest mode and warnings; never return `Submitted: true` unless a
  real submission happened;
- be idempotent with respect to the provided `IdempotencyKey` and the existing
  Stawi Hire `ApplyToJob` contract (which returns the active application with
  `created=false`);
- never ask for or persist third-party passwords/secrets and never claim to
  scrape or automate a browser;
- avoid employer-private data in plans/results.

### Adding an adapter

1. Implement `applyengine.Adapter` in a new file (for example a future
   provider with a documented server-side API and candidate token consent).
2. Register it in `buildAutoApplyRegistry` (`apps/matching/cmd/main.go`) with a
   unique capability key. Do not add provider `if` statements in handlers or
   `Service`.
3. Add unit tests for detection, plan modes/missing items, honest non-submitting
   behaviour (if applicable), closed jobs and error mapping, plus a service
   integration test for idempotency and consent if it can submit.

Example adapters in the tree:

- `InternalAdapter` + `AutoApplyInternalSubmitter` (fully functional internal
  path: calls the ATS `ApplyToJob` contract with the seeker's own bearer token,
  links the `candidate_application` tracker row via
  `SyncHireApplication`, writes timeline and platform-confirmed outcome events);
- `ATSAdapter` (detected ATS helper using `pkg/destination` metadata);
- `ExternalAdapter` (generic external deeplink/pack route).

## Persistent preferences, consents and attempts

Three tables (`pkg/applyengine/store.go`):

- **`application_submit_preferences`** — per-candidate opt-in (`enabled`,
  default false), consent statement version `application_submit_v1`, consent
  timestamp. Enabling requires `accept: true` for the current version;
  disabling clears active consent.
- **`application_submission_attempts`** — one row per attempt with unique
  `(candidate_id, idempotency_key)`; stores job snapshot, adapter, mode,
  status, linked application id, consent snapshot, request/result JSON and
  error. No third-party secrets are stored.
- **`application_submission_events`** — append-only attempt status history
  (`pending`, `submitted`, `prepared`, `external_deeplink`, `already_applied`,
  `failed`).

`Service.Submit` validates in order: idempotency key; existing-key replay
(returns stored attempt with `replayed: true` and no side effects); explicit
confirmation; explicit consent; active preferences/current consent version;
target resolution; job open eligibility; adapter plan eligibility; then creates
the attempt and calls the adapter once. Duplicate submissions to the same job
with a new key return `already_applied` with the existing application id and do
not create a duplicate tracker application. Failed adapter calls persist a
failed attempt and history.

## Candidate API (`apps/matching`, authenticated)

- `GET /me/applications/auto-apply/preferences`
- `PATCH /me/applications/auto-apply/preferences`
  body `{enabled, accept, consent_version}`
- `POST /me/applications/auto-apply/plan`
  body `{opportunity_id}` (canonical id or slug) → `Plan`
- `POST /me/applications/auto-apply/submit`
  body `{opportunity_id, confirmed, consent, cover_note?, idempotency_key?}`;
  `Idempotency-Key` header preferred → `Submission` (201 new, 200 replay /
  already applied)
- `GET /me/applications/auto-apply/submissions`
- `GET /me/applications/auto-apply/submissions/{attempt_id}`

Ownership is enforced by filtering attempts on the authenticated candidate id;
another candidate's attempt returns 404. Job eligibility uses the public
opportunity open/keepable rules (closed/hidden/held/deadline-passed refused).

## UI hook

`ui/app/src/apply/AutoApplyAssist.tsx` is a minimal, collapsed-by-default
`<details>` surface inside the existing job-page `ApplyPanel` (signed-in, open
job). It fetches nothing until the seeker clicks **Preview application plan**,
shows mode/warnings/missing items/pack, requires explicit opt-in consent
(current version) and explicit confirmation, and uses one idempotency key per
attempt. External/assisted results show the official link and state that Stawi
CV did not submit. Existing ApplyToJob UI is unchanged.

## Privacy and account lifecycle

- Account export includes auto-apply preferences, attempts and attempt events.
- Account delete hard-deletes all three tables for the seeker.
- Plans and attempts contain candidate profile/pack fields and cover note only
  under the candidate's own account; they never include ATS passwords or
  employer-private pipeline fields.

## Production caveats and limitations

- External ATS submissions are deliberately not implemented server-side: no
  credentials, no scraping, no browser automation. The ATS adapter prepares a
  pack and official link; candidates complete the employer form themselves.
- Internal Stawi CV/Stawi Hire submission requires `ATS_SERVICE_URI` and the
  candidate's bearer token. Without ATS configured the internal adapter stays
  honest: plan is `assisted_prepare` and `auto_submit` is unavailable.
- There is no background/automatic submission loop; explicit confirmation is
  required for every attempt.
- Generated tailored CV/cover-letter document packs and `application_document`
  versioning are not part of this slice; the plan includes the grounded
  profile pack and cover note.
- No automatic application-status polling against external ATS APIs is done;
  `Status` returns the adapter's honest known status, while the stored attempt
  history remains the source of truth.

## Tests

- `pkg/applyengine/engine_test.go`: detection (Stawi CV, Greenhouse, generic
  external, unsupported), plan modes, missing items, capabilities, honest
  non-submission for external/ATS, internal contract submit and closed jobs.
- `pkg/applyengine/service_integration_test.go`: consent/preferences,
  confirmation enforcement, idempotent replay, no duplicate application,
  ownership, external/ATS honest results, closed/unsupported, failure history.
- `apps/matching/service/http/v1/me_autoapply_integration_test.go`: HTTP
  preferences/plan/submit/status routes, explicit consent/confirmation
  failures, internal application link/outcome, replay and duplicate handling,
  external/ATS/closed/unsupported behaviour and ownership isolation.
- `apps/matching/service/http/v1/me_account_integration_test.go`: export and
  delete cover the new tables.
- `ui/app/src/apply/__tests__/AutoApplyAssist.test.tsx`: opt-in, preview,
  confirmation, idempotent submit and external link states.
