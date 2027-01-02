# Outcome evidence: ATS events and the mailbox

Two-source outcome design from the roadmap. Existing behaviour is marked **exists**. Designs that are not built are marked **proposed**. Confidence values are **proposed** defaults.

Stawi CV will use both sources as needed. ATS events are the most direct record when the employer uses Stawi Hire or connects another ATS. The mailbox service covers seekers whose applications go to employers that send no ATS events, and cross-checks the ATS events that do arrive. Both feed one outcome ledger, and neither depends on the other being present.

## Two-source outcome detection

| Source | What exists today | Planned use |
|---|---|---|
| Stawi Hire stage changes (**exists, not streamed**) | Every transition is written as an append-only row in `ats_stage_events` by `applicationRepository.Transition`, in the same versioned transaction as the application update (`apps/ats/service/business/applications.go`, `Advance` and `Hire`; `apps/ats/service/repository/application.go`). The seeker only gets a notification when rejected or hired (`notifyApplication`). | Write a candidate-visible outcome event into a transactional outbox in the same `Transition`, and publish it to a new Frame queue subject, **proposed** name `svc.opportunities.ats.application.stage_changed.v1`. A Frame consumer in matching records it in the outcome ledger within minutes. |
| Stawi Hire to seeker ledger (**exists, pull only**) | `syncHireApplications` (`apps/matching/service/http/v1/me_tracker.go`) pulls Hire milestones when the seeker lists the tracker and records them as `platform_confirmed`. | Replace with the pushed stream. Keep the pull only as an idempotent fallback while the stream is introduced. |
| Stawi Hire hire billing (**exists, reference only**) | `LedgerBillingEmitter.EmitHire` returns a deterministic reference. Production wiring uses prefix `result_hire`, so the ref is `result_hire_{job}_{application}` (see [path-verification.md](path-verification.md)). `HireOutcome` uses the idempotency key `hire:{application}`. It does not publish a stage stream or charge a success fee. | Reuse the deterministic hire key so a future employer success fee is charged at most once per application. |
| Stawi Hire listing stream (**exists, listings only**) | `FrameListingPublisher` (`apps/ats/service/business/listing_publisher.go`) publishes job listing changes from an outbox to `svc.opportunities.catalog.employer_listing.v1` through the Frame queue, and the consumer ignores older revisions. | Reuse this outbox-and-revision pattern for the new application stream. No existing NATS subject carries application stage changes. |
| External ATS systems (**proposed**) | Greenhouse, Lever, Workable, SmartRecruiters and BambooHR appear only as public job-posting sources (`pkg/destination/ats.go`) or as destinations for which `pkg/applyengine` prepares an application pack. There is no integration that receives candidate status from them. | Build a generic normalised ATS-event adapter, onboarding employers with their consent. Start with two providers the employer base already uses. |
| Mailbox service (**exists**) | `antinvestor/service-mailbox` and `pkg/emailinsight` detect outcomes in seekers' mail, as described below. | Write detected and confirmed email outcomes to the same ledger. |

The Hire event payload should carry only what the seeker is allowed to see: event id, tenant and partition, ATS application id, seeker profile id, job id, from and to stage, revision and occurrence time. Employer notes and internal scores stay in the ATS. Only applications where the seeker applied themselves or consented to discovery are sent, consistent with `notifyApplication`.

The generic external adapter, which does not exist yet, would accept webhooks or partner API pulls per employer connection. The employer connects its ATS account, chooses which events to share and can revoke access. Each provider-specific translator verifies the provider's signature or credentials and rejects stale replays, then maps the event to one normalised shape: provider, connection, external event id, external candidate and job ids, mapped Stawi application, stage, occurrence time and confidence of the link. Events that cannot be linked confidently go to the seeker to confirm rather than being guessed. The same normalised event enters the matching service through the proposed queue. Anything the platform has no connection for continues to rely on the mailbox.

All of this follows Peter's engineering rules: Frame queue consumers process events with retries and a dead-letter path, idempotent inserts use unique dedupe keys, projections change by conditional updates on a version column, and there are no advisory or row locks and no bare goroutines. Polling an external ATS that offers no webhooks, and the daily reconciliation between ATS stage history and the ledger, run as Trustage schedules registered at setup.

## Evidence ladder: fusing ATS and email per application

The ladder is kept per application and per milestone, so an application can have a corroborated interview and a later corroborated rejection. The ledger now defines the five verification levels per event and per application (`pkg/applications/outcome_models.go`), with existing `platform_confirmed` records normalized and migrated to `ats_reported`; the fusion adds a per-milestone evidence record without removing history. Confidence values below are **proposed** defaults.

| Level | Meaning | Confidence rule (proposed) |
|---|---|---|
| `candidate_reported` | The seeker says what happened, with no supporting ATS or email evidence. | 0.40 |
| `email_detected` | `pkg/emailinsight` classified a message and linked it to the application; the seeker has not confirmed it. | The classifier confidence, capped at 0.70. Dropped below the current 0.45 floor. |
| `email_confirmed` | The seeker confirmed the email signal, or the signal has confidence of at least 0.90, comes from a sender whose domain is authenticated, and links strongly to the application. | 0.80. A seeker correction records the corrected outcome instead. |
| `ats_reported` | An authenticated Stawi Hire event, or a signed event or authorised API result from an external ATS the employer connected, linked to the application. | 0.90. An external event with an ambiguous link stays at candidate confirmation level until linked. |
| `corroborated` | ATS and email independently agree on the same application and milestone, or the employer explicitly confirms the outcome through Stawi Hire or a signed confirmation request. | 0.98. Two emails, or two events from the same ATS, do not count as two sources. |

Fusion is idempotent. Each incoming item uses a unique dedupe key: provider, connection and external event id for ATS; mailbox connection and message id for email, which `email_application_signals` already enforces. Adding evidence never creates a second milestone: the milestone itself is unique on application and outcome. When new evidence arrives, the fused level is recomputed from all active evidence and written with a conditional update on the record's version, retrying if another writer changed it. `OutcomeStore.Record` now uses optimistic compare-and-set on `last_event_id` without advisory or row locks; fusion builds on that ledger. Later weaker evidence cannot lower a stronger level unless it is an explicit correction.

| Conflict | Resolution |
|---|---|
| Different stages at different times | Not a conflict: interview followed by rejection is a normal progression. Earlier milestones stay in the history; the current stage follows the latest valid event. |
| Email and ATS disagree on the same milestone | Mark the milestone disputed, show both to the seeker, and pause money and public counts for it. The ATS event sets the provisional seeker-facing stage. |
| Seeker report contradicts ATS or email | Keep the stronger evidence, record the seeker's report, and open a dispute if the seeker asks for a review. |
| Interview cancelled | An email or ATS cancellation that is not followed by a rescheduled interview removes that interview from the counted milestones. The cancellation is recorded as its own event. |
| Employer or ATS retracts an event | Append a correction event, recompute the level, and reverse any unpaid fee. Fees already paid are reversed as a billing credit note, which also reverses affiliate commissions through `credit_note.issued`. |
| Duplicate or out-of-order delivery | Ignore duplicate dedupe keys. Apply current-stage changes only when the revision is newer; still keep older events as milestone history. |

Only corroborated and undisputed ATS-confirmed outcomes count toward money and public claims. ATS-confirmed means an `ats_reported` or corroborated milestone from an authenticated source, correctly linked, with no open dispute. Email-only evidence still helps the seeker track applications and is shown to them privately.

| Use | Required level | Rule |
|---|---|---|
| Seeker tracker and interview notices | Any level | Show the level to the seeker and let them confirm or correct it. |
| Interview Pass refund decision | `ats_reported` or corroborated, undisputed | Only such an interview within 30 days stops the automatic refund. Email-only or self-reported interviews never cause a seeker to lose the refund. An open dispute delays the decision by at most 7 days; if unresolved, the seeker is refunded. |
| Employer success fee | corroborated or `ats_reported` hire | Charge the employer once per application, after a **proposed** 30-day period in which the hire stands. An email-only offer or hire is never billed. |
| Affiliate outcome bonus | corroborated or `ats_reported` interview or hire | Send the bonus conversion to `antinvestor/service-affiliate` once per referred seeker, after the 30-day dispute window. Paid-invoice commissions still come from `svc.billingevents.invoice.paid` and reverse on `credit_note.issued`. |
| Public transparency stats | corroborated or `ats_reported` | Publish these counts, with a separate two-source count for corroborated outcomes. Email-only outcomes may be shown only as a separately labelled figure, never added to the headline numbers. |

## The mailbox service and what Stawi CV already does with it

| Question | What exists | Evidence |
|---|---|---|
| Where it lives | `antinvestor/service-mailbox`, commit `173469c` (31 Dec 2026). `https://api.stawi.org/mailbox/healthz` answered 200 on 1 Jan 2027. | service-mailbox `README.md` |
| How mail comes in | Gmail and Microsoft OAuth (read-only scopes), generic IMAP with an app password, and per-user forwarding aliases on `mailbox.stawi.org`. Forwarding needs an internal inbound bridge, which this repo does not run. | `proto/mailbox/v1/mailbox.proto` (`StartConnection`, `ConnectImap`, `IngestForwardingMessage`); `docs/DESIGN.md` v1 limits |
| Events | `connection.connected`, `paused`, `resumed`, `disconnected` and `message.received`, `updated`, `deleted`, on a durable ordered outbox readable with `ListEvents`, plus queue topics. Sync runs through `MailboxSyncService.RunSync`, meant for a scheduler such as Trustage. | `apps/default/service/business/events.go`; README configuration |
| Consent and privacy | Per-consumer grants bound to the requesting service with scopes `connections.read`, `messages.read`, `events.consume` and optional `drafts.write`. Bodies are fetched on demand and cached encrypted for 24 hours. Disconnect revokes grants and deletes credentials. Export and erase exist. Stawi Hire never gets mailbox access. No send API. | README; `docs/DESIGN.md` |
| Known v1 limits | Provider push is only a sync trigger; signature verification is incomplete. No access audit log yet. | `docs/DESIGN.md`, Deliberate v1 limits |
| Stawi CV consumer | `pkg/emailinsight` classifies application mail into acknowledgement, screening, assessment, interview_invite, interview_change, interview_cancel, offer, rejection, recruiter_reply and unrelated, with a confidence score, and links it to one of the seeker's applications. Settings, Email lets seekers connect a mailbox. | `pkg/emailinsight/models.go`, `classify.go`, `worker.go`; `ui/app/src/components/settings/SettingsEmail.tsx` |
| Sender check | `SenderVerified` is true when the sender domain is a known ATS platform or resembles the employer name. | `pkg/emailinsight/classify.go`, `VerifiedSender` |
| What happens next | At confidence 0.90 or more, a linked signal sets the seeker's tracker stage only if the seeker has not set one. Confirming a signal also sets the tracker stage; tracker evidence rows show one-tap confirm/correct controls for `email_detected` updates. Linked interview, offer and rejection signals write the outcome ledger: unconfirmed signals record `email_detected`, auto-applied or seeker-confirmed signals record `email_confirmed`, and seeker corrections record a `correction` event at `candidate_reported` level. A weaker correction against a stronger `ats_reported` projection stays in ledger history without overwriting the ATS projection. | `pkg/emailinsight/worker.go` `maybeAutoApply`; `pkg/emailinsight/outcomes.go`; `service.go` `ConfirmSignal`, `CorrectSignal`; `apps/matching/service/http/v1/me_tracker.go`; `ui/app/src/components/dashboard/ApplicationsPanel.tsx` |
| Outcome ledger today | The five verification levels are defined in `pkg/applications/outcome_models.go`; Stawi Hire sync and the Hire stage stream record `ats_reported`, email signals record `email_detected`/`email_confirmed`/corrections, and the tracker list/detail exposes the fused verification level, milestone rows, candidate-safe ledger rows and confirm/correct controls. Per-milestone fusion now exists in `application_outcome_milestones` and `application_outcome_evidence`: independent ATS and email agreement fuses to `corroborated`, duplicate/replay writes once by unique source keys, weaker evidence never downgrades a stronger level, same-time ATS/email disagreement marks the milestone disputed with the ATS stage provisional and pauses verified metrics, cancellations remove counted interviews until rescheduled, and retractions recompute the level from remaining active evidence. Older events stay history. | `pkg/applications/outcome_models.go`, `pkg/applications/outcome_fusion.go`, `pkg/applications/outcome_store.go`, `pkg/emailinsight/outcomes.go`, `apps/matching/service/matching/v1/application_stage_consumer.go`, `apps/matching/service/http/v1/me_tracker.go`, `ui/app/src/components/dashboard/ApplicationsPanel.tsx` |

Detected interviews, offers and rejections now appear as candidate-safe evidence in the tracker (verification level and ledger rows, with no raw mailbox body, sender address or tokens). Whether the mailbox integration is switched on in production (`MAILBOX_SERVICE_URI` and provider OAuth) was not checked from the cluster for this roadmap.

Path check notes: mailbox commit `173469c` is still the latest on that repo; proto RPCs and event names match; `pkg/emailinsight/models.go` also defines `info_request`. A live re-check of mailbox healthz from this environment received Cloudflare 1033. See [path-verification.md](path-verification.md).

Current emailinsight floors, confirmed in code: signals below `MinConfidence` default 0.45 are dropped; `maybeAutoApply` uses `AutoApplyThreshold` default 0.90. `SetSeekerStage` updates the tracker row and does not call `OutcomeStore.Record`.

## Mailbox-driven outcome detection: target design

This target design is **proposed**.

1. **Opt in.** The seeker connects Gmail, Microsoft or IMAP, or forwards job mail to their personal alias. The consent screen says only job-related mail is analysed, nothing is sent, and Stawi Hire never sees the mailbox. Default scopes stay read-only.

2. **Detect.** The existing relevance gate (`PotentiallyRelevant`) skips unrelated mail before any body is fetched. The classifier labels interview invitations, changes, cancellations, offers and rejections with a confidence.

3. **Match to application and employer.** **Exists (P1-01 code, pending real labelled sample):** the classifier's application guess is validated/overridden by deterministic checks — derived sender domain against the application/employer domain, thread continuity with earlier application mail, role title similarity, employer name, and timing after the application. `link_method`, `link_confidence` and privacy-safe derived `link_evidence` are stored; ambiguous or weak evidence fails closed (no guessed link). The real ≥300-email human-labelled precision measurement remains to be collected (see `docs/ops/email-insight-eval.md`).

4. **Write to the outcome ledger.** Add verification levels `email_detected` (classifier only) and `email_confirmed` (seeker confirmed, or high confidence from an authenticated sender and a strong link). Record through `OutcomeStore.Record` with a dedupe key per signal, so retries do not double count. An ATS event for the same milestone upgrades it to corroborated.

5. **Ask the seeker.** Send a one-tap confirm or correct prompt in the app and on WhatsApp: "Did Acme invite you to interview?" Confirmed signals become `email_confirmed`; corrections are recorded as corrections, as the ledger already supports. **Exists** for in-app tracker evidence rows and email settings; WhatsApp prompt delivery remains off until P1-09 enables it through the gated prompt channel.

6. **Notify.** Tell the seeker about detected interview invitations promptly, with the time, place or meeting link the classifier already extracts (`event_time`, `location`, `meeting_link` on the signal).

7. **Minimise and retain.** Keep only the derived signal: kind, confidence, employer, role, dates and a short excerpt, as today. **Proposed** retention: excerpts deleted after 90 days, structured fields kept while the account exists, everything deleted on disconnect or account deletion.
