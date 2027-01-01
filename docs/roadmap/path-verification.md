# Path verification against current main

Checked on 1 Jan 2027 against `main` at commit `649df741`, the same commit the audit named.

Every repository path cited in the audit exists on this commit. Symbols named with those paths were present unless a row below says otherwise.

## Paths confirmed

| Cited path | Status |
|---|---|
| `pkg/crawlaccept/accept.go` | Present |
| `pkg/crawlaccept/hold.go` (`HoldReason`, `lipa ada`) | Present |
| `pkg/jobqueue/employer_post.go` | Present |
| `pkg/domain/dedupe.go` (gender markers stripped for dedupe) | Present |
| `pkg/jobqueue/identity.go` | Present |
| `pkg/freshness/scheduler.go` | Present (`NextCrawlAt`) |
| `pkg/jobqueue/expire.go` (`DefaultExpiryPolicy`: unseen 7 days and missed by 2 crawls, or unseen 30 days) | Present |
| `pkg/postreview/postreview.go` | Present |
| `pkg/domain/flag.go` (3 open scam flags hide a listing) | Present |
| `apps/api/cmd/flags_admin.go` | Present |
| `apps/matching/service/business/cvupload` | Present |
| `pkg/placement/summary.go` (`buildQualifications` embeds up to 6,000 characters of CV) | Present |
| `pkg/placement/persona.go` | Present |
| `pkg/matching/fit.go` (`Fit`, `matchWhy`, `homeLanguages`, unknown location ×0.9) | Present |
| `pkg/matching/invoke.go` | Present |
| `pkg/matching/explanation.go` (`BuildFitExplanation`) | Present |
| `pkg/matching/location_nudge.go` | Present |
| `pkg/matching/score.go` (`Result`) | Present |
| `pkg/matching/receipts.go` (`PaidAlertMaxMatches = 1`) | Present |
| `pkg/matching/widen.go` | Present |
| `pkg/matching/metrics.go` | Present |
| `pkg/matching/feedback.go` | Present |
| `apps/matching/service/alerts/alerts.go` | Present |
| `apps/matching/service/http/v1/me_tracker.go` (`syncHireApplications`, `recordStageOutcome`) | Present |
| `definitions/trustage` | Present |
| `pkg/notify/channels.go` | Present |
| `docs/ops/whatsapp-owner-checklist.md` | Present |
| `pkg/applyengine` | Present |
| `docs/ops/auto-apply.md` | Present |
| `apps/ats/service/models/stages.go` | Present |
| `apps/ats/service/business/applications.go` (`Advance`, `Hire`, `ApplyRateLimit = 20`, `notifyApplication`) | Present |
| `apps/ats/service/repository/application.go` (`Transition` writes `ats_stage_events`) | Present |
| `apps/ats/service/business/listing_publisher.go` (`FrameListingPublisher`) | Present |
| `apps/ats/service/business/interviews.go` (`AddTalent`) | Present |
| `apps/ats/service/repository/workspace.go` | Present |
| `pkg/applications/outcome_models.go` (`platform_confirmed`, `candidate_reported`) | Present |
| `pkg/applications/outcome_store.go` (advisory lock in `Record`) | Present |
| `pkg/emailinsight` (`models.go`, `classify.go`, `worker.go`, `service.go`) | Present |
| `ui/app/src/components/settings/SettingsEmail.tsx` | Present |
| `pkg/destination/ats.go` (Greenhouse, Lever, Workable, SmartRecruiters, BambooHR as posting sources) | Present |
| `pkg/jobqueue/store.go`, `pkg/frontier/postgres.go`, `pkg/leasedoutbox` | Present |
| `apps/crawler/cmd/main.go` line 701 (detached boot reconcile) | Present |
| `pkg/definitions/r2.go`, `pkg/memconfig/memconfig.go`, `pkg/analytics/client.go` | Present |
| `pkg/sourcediscovery`, `pkg/background` | Present |
| `tests/eval/matching` (`baseline.json`, `baseline-main.json`, `README.md`, `TestSupplementCatalogue`) | Present |
| `ui/data/plans.json`, `ui/data/free_tier.json` (`visibleMatches` 0), `ui/content/refunds.md` | Present |
| `ui/app/src/i18n/strings.ts` (English only) | Present |
| `docs/ops/matching-pipeline.md`, `docs/marketing/positioning.md` | Present |
| `pkg/freetier` | Present |
| `GET /_admin/applications/outcomes/metrics`, `GET /_admin/matches/supply-gaps` | Present |
| `svc.opportunities.catalog.employer_listing.v1` | Present; no existing subject carries application stage changes |
| `antinvestor/service-mailbox` commit `173469c` (31 Dec 2026) | Still the latest commit on that repo's default branch |

## Flags and corrections

These do not change the audit's findings. They keep later agents from following a stale detail.

1. **Hire billing reference.** The audit said `LedgerBillingEmitter.EmitHire` returns `hire_{job}_{application}`. Production wiring sets `LedgerBillingEmitter{Prefix: "result_hire"}` in `apps/ats/service/business/service.go`, so the durable ref is `result_hire_{job}_{application}`. An empty prefix would default to `hire`. The Hire outcome idempotency key is `hire:{application}` (`"hire:" + a.ID` in `apps/ats/service/business/applications.go`). Docs below use the production prefix.

2. **Email signal kinds.** `pkg/emailinsight/models.go` also defines `info_request`. The audit listed acknowledgement, screening, assessment, interview_invite, interview_change, interview_cancel, offer, rejection, recruiter_reply and unrelated.

3. **Test and source file counts.** The audit recorded 788 test files against 744 source files, 183 of them integration tests. A recount on this commit found 790 `*_test.go` files, 744 non-test `.go` files including generated code, and 183 `*_integration_test.go` files. The integration count matches. Treat 788 / 744 as the audit's recorded figures.

4. **Lock, goroutine and ticker counts.** The audit said about 63 lock uses across 31 files, including 16 advisory-lock calls; about 12 bare goroutines in non-test code; and 26 periodic tickers in non-test code. A recount found 16 `pg_advisory` calls and 26 `time.NewTicker` / `time.Tick` sites in non-test Go, matching those two figures. Lock-use and file totals vary with whether comments are counted. Phase 0 still asks for an exact inventory.

5. **`/opportunities/healthz` echoing request headers.** The audit recorded this as a minor finding. On this commit, matching's `GET /healthz` writes `{"status":"ok"}` and ignores the request. Frame v3's `HandleHealthz` writes a probe JSON body and does not copy request headers. A live re-check of `https://api.stawi.org/opportunities/healthz` from this environment received Cloudflare error 1033, so the live response was not re-observed. Backlog item P0-13 is to re-check the public response and stop any header echo that is still present.

6. **Digest copy versus code.** Plans and marketing copy still promise "Your best 2 matches, the moment they appear" (`ui/data/plans.json`). Alerts and digests are capped at one match (`PaidAlertMaxMatches = 1`). `definitions/trustage/README.md` and `docs/ops/matching-pipeline.md` still say paid digests send top-3 unseen matches. The code cap is one.

7. **Path A.** Code default is off (`MATCHING_FANOUT_ENABLED` default `false` in `apps/matching/config/config.go`). `docs/ops/matching-pipeline.md` says production sets `MATCHING_FANOUT_ENABLED=true`. That production claim was not re-checked from the cluster.

8. **Mailbox production switch.** Whether `MAILBOX_SERVICE_URI` and provider OAuth are enabled in production was not checked from the cluster for the original roadmap, and was not re-checked here. `https://api.stawi.org/mailbox/healthz` returned Cloudflare 1033 from this environment.

9. **Live catalogue counts.** The 1 Jan 2027 search counts in the audit could not be re-fetched from this environment (Cloudflare 1033). They remain the recorded measurement.

10. **Apply-engine ATS adapters.** The audit listed Greenhouse, Lever, Workable, SmartRecruiters and BambooHR as public posting sources or pack destinations. `docs/ops/auto-apply.md` says the default wiring registers Greenhouse, Lever, Workable, Ashby, SmartRecruiters and Workday. BambooHR is detected in `pkg/applyengine/adapters.go` and `pkg/destination/ats.go`. There is still no integration that receives candidate status from those systems.
