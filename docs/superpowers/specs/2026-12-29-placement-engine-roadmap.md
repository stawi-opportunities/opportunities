# Stawi CV Placement Engine Roadmap

- **Date:** 2026-12-29
- **Status:** Proposed for implementation
- **Scope:** Candidate journey in **Stawi CV** across matching, applications, notifications, CV/document tools and interview/offer support, plus the explicit integration contract with **Stawi Hire** (`apps/ats`, employer product) in `stawi.opportunities/opportunities`
- **Audience:** Product, design, backend, frontend, data, operations
- **Related docs:** `2026-12-27-company-profiles.md`, `docs/marketing/positioning.md`, `docs/ops/ats-runbook.md`, `docs/ops/data-storage.md`

---

## 1. Executive summary

Stawi CV currently does several parts of the job-search journey well:

- It collects and normalises listings from many sources.
- It scores and ranks opportunities against a CV and preferences.
- It alerts paid subscribers about strong matches and sends digests (currently too candidate-driven; the target is one job per notification with a user-controlled active-job limit and progression-gated follow-up).
- It lets candidates apply in Stawi CV to jobs and free posts published on **Stawi Hire** (the employer product) or find the official route for external jobs.
- It tracks candidate application stages in Stawi CV, while Stawi Hire independently tracks each employer job's applicant pipeline.
- It gives candidates CV feedback, an ATS-style report, export tools and a general side-chat.

That is a strong foundation, but it is **not yet a placement system**. A candidate still has to assemble the journey themselves: decide which few jobs are worth pursuing, understand what is missing, write a tailored CV and cover letter, apply properly, remember to follow up, prepare for interviews and negotiate an offer. The product also risks becoming noisy if every new match or status change becomes a separate notification.

This roadmap streamlines the journey into **four loops** and one operating principle: **the product should recommend the single highest-value next action, remove as much work as possible from that action, and stay quiet when there is nothing useful to do.**

The goal is not to increase applications submitted. The goal is to increase **verified successful placements per active seeker** while reducing the effort a seeker must spend and protecting them from notification fatigue. Job discovery is deliberately sequenced: **one job per notification, at most one pending recommendation at a time, and a user-controlled number of active jobs (default 1); no new job is pushed until the candidate makes progress, explicitly releases the pending job, or frees an active-job slot.**

### Non-negotiable product rules

1. **Stawi CV is for applicants; Stawi Hire is for employers.** Candidate screens, tracking, documents, reminders and interview/offer coaching are Stawi CV. Employer job management, applicant pipelines, notes and scheduling are Stawi Hire. They share only explicit read/submission contracts.
2. **One job per notification, with a user-controlled number of active jobs.** Automated job notifications offer exactly one job. There is at most one recommendation awaiting the candidate's decision at a time; the candidate can raise their active-job limit (default 1, up to a server cap) to pursue several jobs in parallel. No second job is pushed while one recommendation is waiting for a decision, and no batch or digest of other jobs is sent.
3. **One candidate tracker, two sources.** Every application the candidate tracks lives in one Stawi CV list, labelled `Stawi Hire` or `External`.
4. **Candidate and employer notifications have separate owners.** Stawi Hire emits candidate-visible events; Stawi CV decides candidate messages. Stawi Hire sends employer-side messages only.
5. **High-intent triggers only.** No default digests, no per-match alert storms, no generic follow-ups, and no external auto-send.
6. **Expensive/sensitive work starts on a candidate action.** Generate tailored documents after the candidate chooses a job; generate interview prep after an interview or explicit request.
7. **Optimise for verified placements.** Applications and notifications are leading activity, not the goal.
8. **Email connection is a separate reusable Mailbox Service, explicit, read-only by default and private to the user.** A candidate connects a mailbox so Stawi CV (or another granted service) can learn from their stream; Stawi Hire never receives inbox data, no service auto-sends without a candidate-reviewed action, and application-specific interpretation stays in Stawi CV.

### The four loops

1. **Find and understand** — show one genuinely viable recommendation at a time and explain both strengths and gaps.
2. **Prepare and apply** — when the candidate chooses a job, generate a truthful tailored application pack and make applying as close to one step as possible.
3. **Track and follow up** — maintain a single application timeline and send a reminder/follow-up only when it helps the candidate act.
4. **Interview and offer** — when an interview or offer exists, provide focused preparation and negotiation guidance grounded in the actual job and the candidate's real experience.

These four loops replace seven mostly disconnected feature areas with one continuous candidate flow. Stawi CV presents **one pending job recommendation** at a time and an active-jobs list up to the candidate's chosen limit; browsing/search remains available on explicit intent, and automated recommendations never form a queue or a backlog.

---

## 2. Product boundary: Stawi CV and Stawi Hire are separate products

Stawi CV and Stawi Hire serve different users and must not be mixed in navigation, language, permissions, data models or notifications. The boundary below is a product rule, not an implementation detail.

### 2.1 One-line definitions

- **Stawi CV is the applicant product.** It is the applicant's single home for their profile/CV, preferences, matching, all job discovery (crawled external jobs and jobs published on Stawi Hire), fit explanations, tailored application preparation, applying, tracking every application, follow-ups and interview/offer preparation.
- **Stawi Hire is the employer product.** It is the employer's single home for company profiles, job creation and management, and managing the job-specific applicant pipeline for the jobs and free posts they publish: applicants, stages, notes, team access, interview scheduling and hiring outcomes.

A simple ownership rule: **if the screen or notification helps a person find, prepare for, apply to, track or win a job for themselves, it belongs to Stawi CV. If it helps an employer manage applicants for one of their own jobs, it belongs to Stawi Hire.** Shared records such as a company profile or a submitted application snapshot are read-only across the boundary.

### 2.2 Ownership matrix

| Object or capability | Stawi CV (applicant) | Stawi Hire (employer) | Source of truth and sharing rule |
|---|---|---|---|
| Candidate account, profile, CV, work history, preferences, portfolio | Owns | Never reads draft profile or private portfolio; sees only what was submitted to its job | Candidate-owned in platform profile/CV services; Stawi Hire receives an immutable snapshot per application only. |
| Connected candidate mailbox and normalized email stream | Never owns provider connection/tokens; consumes only its consented application-insight stream | Never access | Owned by the independent **Mailbox Service** (`antinvestor/service-mailbox`, API `mailbox.v1`). Stawi CV is the first consumer under a user consumer grant; other services consume the same interface under their own grants. Stawi Hire has no access. |
| Derived application email signals (`email_application_signal`) | Owns; classification, evidence linkage, candidate confirmation and tracker updates | Never access | Stawi CV-derived from Mailbox Service stream/API; stores minimal structured signal/provenance, never OAuth tokens or full raw mailbox. |
| Crawled external jobs and source catalog | Owns discovery and display | No access | Jobs have `source=external` and `apply_mode=external_url` or assisted external. |
| Jobs and free posts published by an employer | Displays them as opportunities in the unified catalog | Owns creation, status, closing and job content | Stawi Hire publishes job/listing events into the catalog. The catalog copies the public listing into Stawi CV with `source=stawi_hire` and a stable `employer_job_ref`. |
| Company profile (name, logo, description, website, industry, location) | Reads for public job pages and interview research | Owns editing as part of the employer workspace | Shared read-only public profile; Stawi Hire edits it. |
| Matching, shortlists, fit reasons/gaps, alerts | Owns | No access or role | Stawi CV-only; never expose candidate match scores or alerts inside an employer workspace. |
| Candidate application tracker | Owns one `candidate_application` per candidate–job pair | No access to the candidate's general tracker | Stawi CV-owned record; for Stawi Hire jobs it links to the employer-side applicant record via an external reference. |
| Application documents (tailored CV, cover letter/note, base CV versions) | Owns and generates | Receives only the exact snapshot submitted to its application | Candidate versions never visible to employer; an application snapshot is immutable for that submission unless the candidate explicitly updates it through Stawi CV. |
| Employer applicant pipeline (screen/interview/offer/hired/rejected, notes, team comments, labels, other applicants) | Never visible | Owns for its own jobs | Stawi Hire-owned; Stawi CV sees only candidate-visible milestones via a projection event. |
| Employer-side interview scheduling, availability, panel, calendar records | Shows the candidate only their own invitations/slots, booking state and prep | Owns slots, panel, scheduling and employer operations | Stawi Hire/app `ats` stores operational interview records; Stawi CV exposes candidate booking and receives interview events. |
| Candidate application status notifications and reminders | Owns candidate-facing messaging and preferences | Emits events; never sends candidate-facing messages directly in the target state | Stawi Hire emits candidate-visible milestone events; Stawi CV applies preferences, caps, locale and budget; employer gets its own separate notifications. |
| Candidate interview preparation and offer negotiation guidance | Owns and generates | Never sees candidate prep/negotiation guidance | Stawi CV-only, based on the job snapshot, company public profile and candidate's own CV. |
| Candidate outcome and placement analytics | Records candidate-side outcome and confirms external placements | Emits candidate-visible job outcome (`hired`/`rejected`/`withdrawn`) for its jobs | One placement event aggregates to the platform north-star metric; employer notes remain private. |
| Account export/delete | Orchestrates candidate request and returns/erases candidate-side records | Erases/anonymises its applicant records on request via contract | Candidate consent and tenancy rules from existing platform; no orphaned applicant data. |

### 2.3 One candidate tracker, two application sources

Stawi CV must have one unified candidate application record for **every** application the candidate tracks. It is not a mirror of an employer ATS and it is not split into two dashboards.

`candidate_application` (Stawi CV-owned) has at least:

- `candidate_id`, `job_key`, `source` (`external` or `stawi_hire`), `source_ref` (Stawi Hire application id/job id when applicable);
- job snapshot: title, employer, location, source link, apply mode, saved details;
- candidate-visible stage: `applied`, `in_review`, `interview`, `offer`, `hired`, `not_selected`, `withdrawn`;
- timestamps: applied, last candidate-visible update, last employer event received;
- documents used for this application (CV/cover note version), notes and reminders;
- outcome verification state: `platform_confirmed` for a Stawi Hire `hired` event, `self_reported` or `verified` for external outcomes.

For a job published on Stawi Hire, the employer-side `employer_applicant` record is owned by Stawi Hire and stores the job-specific pipeline and hiring records. Stawi CV never reads employer notes, team comments, scoring, other applicants or internal reasons. Stawi Hire never reads the candidate's external applications, saved jobs, match reasons, tailored document library or reminders.

The shared object is the **submitted application snapshot**: consent, chosen CV version, cover note, and the candidate identity/contact details needed to evaluate and contact the applicant for that job. When the employer advances a candidate-visible stage or schedules an interview, Stawi Hire emits a minimal projection event to Stawi CV. Stawi CV updates the candidate's tracker and decides whether and how to notify the candidate.

### 2.4 Integration contracts

| Flow | Producer → consumer | Payload / rule | Candidate visibility |
|---|---|---|---|
| Job published, updated or closed | Stawi Hire → catalog → Stawi CV | Public listing fields, company reference, `employer_job_ref`, apply mode | Shown as a normal opportunity with “via Stawi Hire” source; closed jobs stop accepting applications everywhere. |
| Candidate applies to a Stawi Hire job | Stawi CV → Stawi Hire application backend | Candidate id, job ref, consent statement/version, chosen document snapshot, cover note, idempotency key | Stawi CV creates/links its `candidate_application`; Stawi Hire creates the job-specific applicant record and returns `source_ref`. |
| Employer changes applicant stage | Stawi Hire → Stawi CV | Application id, job ref, candidate-visible milestone, timestamp, event id | Stawi CV maps to candidate-visible stage and notifies only at meaningful milestones. Internal note text is never included. |
| Employer proposes/schedules interview | Stawi Hire → Stawi CV | Interview id, job/application ref, proposed/scheduled slots, duration, location/link, timezone-safe times | Stawi CV shows the invite/booking and generates interview prep; candidate books through Stawi CV. |
| Candidate books/reschedules/cancels interview | Stawi CV → Stawi Hire | Interview id, chosen slot/action, idempotency key | Stawi Hire updates employer-side interview/calendar; Stawi CV updates tracker and prep. |
| Employer marks hired/rejected/withdrawn | Stawi Hire → Stawi CV | Candidate-visible outcome and timestamp; hire outcome for platform analytics | Stawi CV shows outcome, stops reminders/prep, records placement; employer record remains authoritative for its job. |
| Candidate marks external application submitted or stage changed | Stawi CV-local | Candidate confirmation, optional date/channel/notes/outcome | No employer consumer; external tracking is Stawi CV-only. |
| Candidate connects mailbox | Stawi CV → Mailbox Service via user consent | Profile/return URL/purpose/scopes → provider authorization URL → callback completes connection + consumer grant; Mailbox Service stores tokens and emits connection event | Candidate returns to Stawi CV; Stawi CV never receives provider tokens. Stawi Hire has no access. |
| Mailbox Service emits message stream event | Mailbox Service → granted consumers (event stream) | Profile/connection ID, message/thread ID, direction, sender/recipients, subject, snippet, labels, timestamp, attachment metadata, event ID | Stawi CV (and other granted consumers) read message content through Mailbox Service API under grant; no raw mailbox shared with Stawi Hire; no auto-reply/send. |
| Candidate withdraws application | Stawi CV → Stawi Hire (for Stawi Hire jobs) | Application id, withdrawal event, idempotency key | Stawi Hire updates employer applicant status/withdraws; Stawi CV shows withdrawn and stops reminders. |
| Candidate deletes/exports account | Stawi CV → Stawi Hire (for Stawi Hire jobs) | Candidate id or scoped keys; policy contract | Stawi Hire anonymises/deletes applicant data and preserves only legally required hiring records; Stawi CV erases its own candidate-side data. |
| Company profile updated | Stawi Hire → profile service / catalog | Public brand fields | Stawi CV job pages and interview research refresh; no private workspace data is shared. |
| Employer notification (new applicant, interview booked, etc.) | Stawi Hire → employer channels | Employer-facing only | Never routed as a candidate notification. |

### 2.5 Current implementation that blurs the boundary

The roadmap explicitly includes clean-up of these existing overlaps rather than building on top of them:

| Current blur | Why it is a problem | Target |
|---|---|---|
| `ui/ats` (Stawi Hire SPA) includes candidate `MyInterviews`, and interview emails link to `/ats/interviews/` | A candidate lands in the employer product with employer navigation and roles | Candidate interviews live in Stawi CV; Stawi Hire keeps only employer scheduling/admin. |
| Stawi CV dashboard splits `SiteApplications` (Stawi Hire applications) from external `FeedApplications` | Candidate thinks there are two separate job-search systems | One Stawi CV Applications view with source labels/filters (`Stawi Hire`, `External`). |
| Candidate application status emails are triggered by `apps/ats` outbox | Candidate messaging rules, caps and preferences can diverge by product; risk of duplicate or employer-style copy | Stawi Hire emits milestone events; Stawi CV owns candidate notification eligibility, preferences and delivery in the target state. Migrate existing ATS candidate templates behind this contract. |
| Candidate calls `AtsService.ApplyToJob` directly from the Stawi CV apply panel, while Stawi CV has no first-class `candidate_application` for it | Stawi CV tracking becomes a derived view; external and Stawi Hire applications remain different concepts | Stawi CV creates its own application record and invokes the Stawi Hire apply contract; the linked ATS record remains employer-side source of truth. |
| Copy uses “Stawi CV Hire” | Blurs two product identities | Always “Stawi CV” for applicants and “Stawi Hire” for employers. Use “applied via Stawi Hire” only as a source label on a Stawi CV opportunity/application. |
| `apps/applications` exists as an undeployed candidate tracking service with notes/reminders/attachments | Ambiguous ownership; features cannot ship while it sits between products | Assign it to the Stawi CV domain and deploy it as the candidate tracker or fold it into `apps/matching`; never place it inside Stawi Hire. |
| Free job posts are created in employer ATS workspaces but are also candidate-visible | Product language can make them sound like a separate candidate product | Treat them as Stawi Hire postings with `source=stawi_hire`; candidate discover/apply/track in Stawi CV, employer manages applicants in Stawi Hire. |
| Employer interview screen summary and candidate interview prep both exist around the same interview | Mixing company-facing screening with candidate coaching leaks or confuses roles | Employer screen summary stays private in Stawi Hire; candidate prep stays in Stawi CV using only job/company public context and the candidate's own CV. |

### 2.6 Terminology contract

Use these terms consistently in UI, docs, analytics and notifications:

- **Stawi CV** — the applicant product and the candidate's single home.
- **Stawi Hire** — the employer product and the employer's single home.
- **Stawi Hire job** / **Stawi Hire post** — a job or free post published via Stawi Hire; it appears as an opportunity in Stawi CV.
- **External job** — a crawled listing from another source, applied for outside Stawi.
- **Candidate application** — the Stawi CV tracking record for one candidate–job pair, regardless of source.
- **Employer applicant record** — the Stawi Hire record for one applicant to one of the employer's jobs.
- **Application source** — `Stawi Hire` or `External`, shown as provenance, not as a separate product.

Never use “Stawi CV Hire”. Never describe employer pipeline stages, notes or other applicants in Stawi CV copy. Never describe candidate matching, tailored CVs, external applications or interview preparation in Stawi Hire copy.

### 2.7 Why the separation matters for placement success

- **One candidate habit loop:** a seeker learns one place to find jobs, prepare, apply and follow up. They do not need to understand which backend or employer product owns a job.
- **One employer workflow:** an employer manages applicants only for their own jobs and never sees a candidate's wider search, other applications or private match information.
- **Clear notification ownership:** candidate messages come from one candidate notification policy; employer messages come from another. This prevents duplicate sends and mismatched tone/preferences.
- **Clear data minimisation:** each product gets only what it needs. Candidate drafts and match data stay in Stawi CV; employer notes and other applicants stay in Stawi Hire.
- **Cleaner metrics:** external and Stawi Hire applications are both candidate applications, with source attribution. Hires from Stawi Hire jobs and confirmed external hires roll into one placement measure, while employer private data stays private.

### 2.8 Shared Mailbox Service: separate, reusable microservice

Email connection and stream ingestion must live in an independent, reusable platform microservice, not inside Stawi CV, Stawi Hire or the opportunities matching app.

**Working service:** `antinvestor/service-mailbox` (API package `mailbox.v1`; independent deployment, datastore, queue, provider credentials and callback route).

**Owns**
- Connected-mailbox lifecycle for a user/profile: start OAuth authorization, callback/state/PKCE validation, token storage/encryption/refresh/revocation, connection status, pause/resume/disconnect, and multiple mailbox addresses per profile.
- Provider adapters: Gmail and Microsoft 365/Outlook OAuth/API first; verified forwarding alias as the provider-neutral fallback (no password storage, no IMAP password collection in v1).
- Bounded initial backfill and incremental sync with provider push/webhooks plus periodic fallback; cursor/history state, idempotency, dedupe, retry/backoff and provider error reporting.
- Normalized message/thread records with safe excerpts, attachment metadata, labels and provider message IDs. Raw content is kept in a short-lived encrypted cache; consumers receive metadata events and fetch message content through the API under explicit scopes.
- User consent and consumer grants: a connection may be authorized for one or more named consumer services, each with purpose, requested scopes and connection ID. A consumer can read/stream only connections granted to it for that profile.
- Generic mailbox events on the platform event stream (for example `mailbox.v1.message.received`, `mailbox.v1.message.updated`, `mailbox.v1.message.deleted`, `mailbox.v1.connection.connected`, `mailbox.v1.connection.disconnected`) with stable event/message/thread IDs and idempotent redelivery.
- Read/query API (`ListConnections`, `ListMessages`, `GetMessage`, thread APIs) and consumer stream API for asynchronous ingestion. OAuth app credentials live only in the service's secret configuration.
- Data-minimisation, retention, user-facing audit/access log and account export/delete contract. On disconnect/delete, revoke provider tokens and erase raw cache; notify consumers via a connection event so they can update derived state.

**Does not own**
- Application classification, candidate matching, ATS stages, job/search data, tailored documents, reminders or notifications. Those stay with the consumer that understands its own domain.
- Send/reply capabilities in v1: read-only scopes only; no autonomous outgoing mail. Sending could later be a separately consented capability with explicit user review.
- Candidate private mailbox data in Stawi Hire or any employer-facing product.

**Consumers**
- **Stawi CV (first consumer):** requests a connection grant, consumes normalized message events/API for that user, classifies application updates, links to `candidate_application`, records `email_application_signal` with confidence/provenance, and runs candidate notification decisions. It never stores provider OAuth tokens or full mailbox bodies.
- **Future services (examples):** expense/receipt capture, travel/booking coordination, customer-support context, notification preferences, or document workflows. Each becomes a separate named consumer with its own user consent, scopes, purpose and derived data; none needs OAuth/provider code or access to another consumer's derived data.
- **Stawi Hire:** never receives mailbox stream data. It receives only the normal candidate application snapshot/milestone contract.

**Service authorization contract**
- Platform OIDC service accounts plus tenancy/Keto namespace `service_mailbox` permissions (initial names: `connection_manage`, `message_stream_consume`, `message_view`); only the profile owner (through a consumer UI consent flow) can create/revoke a grant.
- Every request carries the profile/connection identity from verified claims or a validated consumer grant; cross-profile queries are forbidden.
- Contract is versioned in proto/events; consumers depend on generated clients or the event schema, never on provider-specific payloads.

## 3. Why this roadmap exists

### 3.1 What exists today

The current system has real assets to build on:

| Area | Existing capability | What it means for this roadmap |
|---|---|---|
| Discovery | Crawler, frontier worker, ingestion, dedupe, freshness and expiry | Good inventory foundation; reasoning should focus on which jobs to surface, not collecting more noise. |
| Matching | Semantic + keyword matching, title/occupation/seniority/location rules, preferences, feedback, match reasons, new-listing fan-out | Strong retrieval and ranking base; explanations and gap reporting need to become structured and useful. |
| Alerts and digests | Paid match alerts, delayed free teaser, match digests, weekly jobs digest behind a flag, notification templates and preferences | Delivery infrastructure exists; policy and one-job sequencing need to prevent noise. |
| CV tools | Upload/extraction, structured CV editing, CV strength report, priority fixes, matched-job ATS-style report (candidate-facing, in Stawi CV), HTML/PDF export | Good inputs for tailoring; the system currently optimises a general CV, not a job-specific application pack. |
| Apply | In-app `ApplyToJob` for Stawi CV jobs/free posts; external how-to-apply text and link-out; cover note field | The apply surface exists; document generation, external assistance and a unified flow are incomplete. |
| Tracking | Stawi CV dashboard shows application stages/channels; Stawi Hire has the employer applicant pipeline; candidate-facing status notifications and interview booking exist | Candidate tracking works at a basic level but currently splits Stawi Hire and external applications; reminders/follow-up delivery is not live, external applications are manual, and there is no closed-loop verification of external outcomes. |
| Email insight | Not built; application updates sit in the candidate's inbox and external stage updates are manual | Email is where most external employer responses land; opt-in sync can automate understanding and follow-up timing without asking the candidate to copy-paste emails. |
| Interview logistics | Stawi Hire proposes/schedules interviews and runs the employer pipeline; candidate slot booking, ICS and “My interviews” exist (currently hosted in the Hire SPA) | Good event source for interview-prep triggers; candidate viewing/booking belongs in Stawi CV, and no interview content preparation exists. |
| Company context | Company profiles with logo, description, website, industry and location on public job pages | Useful context for employer research in interview prep and application packs. |
| AI assistant | General onboarding/opportunity side-chat; CV structured extraction | Can provide conversational support, but is not a reliable substitute for structured workflow generation without grounding and evaluation. |

### 3.2 Current gap against the original seven-step vision

| Original step | Today | Gap that hurts placements |
|---|---|---|
| 1. Find the right job | Mostly implemented | Too much of the burden is still on browsing/filtering; recommendation quality and “worth my time” judgement need to be sharper, especially across free/paid tiers. |
| 2. Explain the match and gaps | Partial | One-line match reasons and generic suggestions do not tell a candidate what to do next or whether a gap is fatal, learnable or irrelevant. |
| 3. Prepare tailored CV and cover letter | Missing | The candidate must rewrite documents for every job, which causes delay, generic applications and drop-off. |
| 4. Apply | Partial | In-app apply works for Stawi Hire jobs/free posts; external applications are manual link-outs and there is no application pack or guided submission. Both apply paths should be presented as one Stawi CV experience. |
| 5. Track applications | Partial | Stages exist, but reminders, follow-up nudges, notes/attachments and response detection are missing or not deployed; connected email can surface external employer updates automatically. |
| 6. Prepare for interviews | Logistics only | Candidates can book a time, but receive no employer brief, likely questions or grounded answer preparation. |
| 7. Follow up and negotiate | Missing | No follow-up drafting, employer communication support or offer negotiation guidance. |

### 3.3 The failure mode to avoid

Two failure modes are equally harmful:

1. **Under-delivery:** the product finds jobs but leaves the candidate to do the hard work alone. Applications never get sent, or are sent with a generic CV and no follow-up.
2. **Over-notification:** the product proves it is “working” by sending more alerts, digests and reminders. Users ignore them, disable notifications or associate Stawi CV with noise. Once that happens, even high-value alerts stop being read.

The roadmap is designed to prevent both: **higher placement outcomes per unit of candidate effort and per notification sent.**

---

## 4. Goals, metrics and principles

### 4.1 North-star goal

**Increase verified placements per 100 active job seekers per month.**

A placement is a hire: either a Stawi Hire `hired` event for a job published on Stawi Hire (recorded in Stawi CV as a platform-confirmed placement), or a verified/confirmed external hire where integration is not possible. Secondary outcomes — interviews and offers — are leading indicators, not the final goal.

### 4.2 Supporting goals

- **Quality over volume:** fewer, better applications per candidate and fewer, more relevant notifications.
- **Lower effort:** each recommended action should take minutes, not an evening; the application pack should be reviewable and editable in one flow.
- **Trustworthy guidance:** every match, gap, generated document and prep answer must be grounded in the candidate's real profile/CV and the actual opportunity.
- **Closed loop:** learn from outcomes (view, save, apply, response, interview, offer, hire, rejection) and feed those outcomes back into matching, alert eligibility and coaching.
- **Privacy and control:** candidates own their data, choose channels/cadence, can dismiss, snooze, correct or delete, and know when AI is generating text.

### 4.3 Non-goals

- Mass auto-application or spraying applications to many jobs.
- Auto-sending messages to employers without explicit user approval.
- Inventing skills, experience, degrees, employers or achievements in a CV, cover letter or interview answer.
- Replacing the candidate's judgement or guaranteeing employment.
- Turning every strong match into an individual notification.
- Building seven separate mini-products before the core placement loop works.

### 4.4 Product principles

1. **One next action:** every screen and notification answers “what should I do now?” For job discovery this means **one pending job recommendation at a time**; the candidate controls how many active jobs they pursue (default 1) and can increase that limit deliberately.
2. **Explain the why:** match reasons, gaps, notifications and generated documents state the evidence and the trade-off.
3. **Earn the notification:** if there is no concrete action, do not send anything. A missed opportunity is better than repeated low-value interruptions.
4. **Ask before doing expensive or sensitive work:** generate a tailored CV, cover letter or interview brief only when the candidate has chosen that job or has an interview.
5. **Make the safe path the default:** edits are easy, generated content is marked, submissions are idempotent, and the user confirms external actions.
6. **Mobile and data conscious:** the journey must work on a phone, low bandwidth, intermittent connectivity and multiple languages/currencies.
7. **Measure placement, not activity:** success is not an email opened or an application submitted; it is a hire.

---

## 5. Streamlined user journey and state model

### 5.1 Four loops

| Loop | Candidate question | Included work | Primary outcome |
|---|---|---|---|
| **A. Find & understand** | “Is this job worth my time?” | Matching, ranking, one pending recommendation, active jobs up to user limit, fit explanation, gaps, freshness/eligibility | Candidate decides on the pending job; next job only after progress/release and with a free active slot |
| **B. Prepare & apply** | “Can I send a strong application quickly?” | Tailored CV, cover letter/note, review/edit, in-app apply, external apply assist, tracking | Submitted application with the best truthful presentation |
| **C. Track & follow up** | “Where does each application stand and what should I do next?” | Unified Stawi CV tracker, Stawi Hire milestone sync, status updates, reminders, follow-up drafting, snooze/dismiss | Timely follow-up without nagging |
| **D. Interview & offer** | “How do I prepare and negotiate?” | Employer brief, likely questions, grounded answer outlines, logistics, offer guidance | Better interview/offer conversion |

### 5.2 Candidate placement state machine

The product should reason about one continuous lifecycle per candidate–job pair:

```text
discovered
  → offer_pending (one active recommendation awaiting candidate action)
  → viewed
  → saved
  → preparing_application
  → applied
  → responded / screening
  → interview_proposed
  → interview_scheduled
  → offer
  → hired / rejected / withdrawn / closed

Also:
  dismissed_not_for_me
  skipped_by_candidate
  expired / job_closed
  external_application_unverified → user_confirmed_external
```

Rules:
- `offer_pending` is the single pending recommendation awaiting the candidate's decision: at most one job may be in this state per candidate, regardless of the active-job limit. Other matches may be computed and stored, but they are not pushed or queued as notifications.
- Progress (`save`, `prepare application`, `apply`) moves that job into the candidate's active jobs (up to `active_job_limit`) and clears the pending recommendation slot. An explicit release (`not for me`, `skip`), closure/expiry, or terminal application outcome (hired/rejected/withdrawn) removes it from active jobs and frees that active slot.
- Ignoring a pending recommendation does not free any slot and does not trigger another job. A candidate who wants to pursue more jobs raises their `active_job_limit` explicitly.
- A job in a terminal state (`hired`, `rejected`, `withdrawn`, `closed`, `dismissed`, `expired`) never generates discovery alerts again unless the user explicitly opts into similar roles.
- “Preparing” is a first-class state: generated documents are drafts until the candidate confirms.
- External applications are labelled unverified until the candidate confirms they submitted them; notification/measurement logic must not treat clicking an external link as a hire signal.
- Every state transition can be audited and exported for the user.

### 5.3 Active jobs and progression-gated recommendations

**Default rule:** a candidate has **one active-job slot** by default. They can increase the number of active jobs in Stawi CV settings (initial server range 1–5, configurable cap). This keeps the default focused and quiet while letting a candidate who wants to run several job pursuits in parallel do so deliberately.

Definitions:

- **Pending recommendation:** the single job currently offered to the candidate and awaiting a decision. There may be **at most one pending recommendation at a time**, regardless of `active_job_limit`.
- **Active job:** a job the candidate has chosen to consider or pursue — after they save, prepare an application or apply — and that has not reached a terminal state. Active jobs occupy the candidate's `active_job_limit` slots. Each active job has a clear status and next action in the candidate's active-jobs list.
- **Terminal/released job:** hired, rejected, withdrawn, closed/expired, dismissed/skipped or archived by the candidate. It no longer occupies an active slot.

Lifecycle:

1. **No pending recommendation and active jobs below limit:** Stawi CV may select the best eligible job and send **one** single-job notification (or show one primary recommendation in-app), respecting quiet hours and caps.
2. **`offer_pending`:** after sending the job, Stawi CV pauses all other job-discovery notifications for that candidate. No digest, no evening batch and no “other jobs you might like” message. The job stays available in the app.
3. **Candidate does not act:** nothing else is sent. No second job is offered, no automatic nagging. If the job closes/expires, the pending slot clears and the job leaves active/pending tracking.
4. **Candidate makes progress:** `Save`, `Prepare application` or `Apply` is evidence of progress. The job becomes an **active job** and occupies one of `active_job_limit` slots. If active jobs are still below the limit, the candidate is not in an active interview/offer, and cooldown/caps permit, the next best job may be offered as one single-job notification. **Never send two job notifications back-to-back without a candidate decision in between.**
5. **Candidate reaches their active-job limit:** no new job recommendation is offered until a slot frees (terminal outcome, archive/withdraw, job closes/expires) or the candidate raises `active_job_limit`. Saving/preparing/applying another job beyond the limit is blocked with a clear explanation and a one-click path to increase the limit or archive an active job.
6. **Candidate increases the limit:** the setting takes effect immediately. If no recommendation is pending and active jobs are below the new limit, the next eligible job may be offered under the normal cap/cooldown rules. Increasing the limit never causes a burst of back-to-back notifications.
7. **Candidate decreases the limit:** existing active jobs are not deleted or hidden; new recommendations pause until active jobs fall below the new limit. The candidate chooses which jobs to archive/withdraw.
8. **Candidate releases or asks for another:** `Not for me` / `Skip` / `Already applied` releases the pending job; an explicit “Show another”/“Find a new match” control can replace the pending recommendation immediately only if the candidate has an available active slot. User-initiated browsing/search does not count against active slots and never triggers automated pushes.
9. **Active interview or offer:** while the candidate has an active interview or offer, pause new discovery offers beyond the active-job limit rule; transactional updates and requested prep/follow-up still work. Resume when the application reaches a terminal state or the candidate explicitly asks for another recommendation.

This rule applies to **all automated job discovery channels** (push/email/SMS/WhatsApp). Search, browse and saved jobs remain available in Stawi CV for candidates who want to explore; they are not pushed. Optional summaries are off by default and, if enabled by explicit user request, must never include a new job offer while a pending recommendation exists or at the active-job limit.

The active-job limit is shown in Stawi CV settings and next to the Active jobs list, with plain-language consequences: e.g. “You can actively pursue 1 job at a time. Increase to 2 or 3 when you want to apply to more roles in parallel.”

### 5.4 Candidate effort budget

The product should respect explicit effort budgets as design constraints:

- **Discovery notification:** read + decide in under 60 seconds.
- **Application preparation:** generated pack reviewed/edited in under 5 minutes.
- **Application submission:** under 2 minutes for Stawi CV jobs.
- **Follow-up:** review/send under 2 minutes.
- **Interview prep:** first useful prep brief in under 5 minutes.
- **Notification volume:** default non-transactional cap of 2–3 touches per user per week, tunable by the user; job discovery is further constrained by the pending/active-job rules above.

If a feature cannot fit the budget, it should be simplified before launch.

---

## 6. Functional specifications

Each requirement below is written to be buildable and testable. IDs are stable for tickets/traceability. “MUST” means required for the phase; “SHOULD” can be refined during implementation.

### 6.1 Loop A — Find and understand

#### Why this matters

Matching quality is the top of the placement funnel. A candidate who sees 20 weak matches learns to ignore the product; a candidate who sees three good ones with a clear explanation can make a confident decision quickly. Structured explanations also improve the data we collect: “not for me” reasons, gaps and outcomes become training/evaluation signals.

#### How it works

1. Build a candidate readiness snapshot from:
   - structured CV/profile fields,
   - extracted CV text and skills,
   - target role/occupation,
   - preferred locations/work modes,
   - salary expectations/currency,
   - seniority and years of experience,
   - languages,
   - saved/applied history and feedback.
2. Run matching with hard eligibility rules first:
   - listing open/fresh and not duplicate,
   - role/occupation relevance,
   - location/work-mode fit,
   - language fit,
   - seniority and experience bounds,
   - salary compatibility where both sides have data,
   - candidate availability/openness.
3. Rank candidates by predicted value to the candidate, not just semantic similarity:
   - skill/requirement fit,
   - title/occupation fit,
   - location and language fit,
   - seniority fit,
   - freshness,
   - employer/company quality signals available from the listing/profile,
   - prior feedback and similar-job outcomes (once available).
4. Present **one pending job recommendation at a time** (not a feed or shortlist blast), with:
   - **Why this fits:** 2–4 concrete facts tied to the candidate's CV and the job requirements.
   - **What is missing / risk:** explicit gaps (e.g. required licence, years of experience, language, location, unstated salary) separated into “must-have blocker” vs “nice-to-have gap”.
   - **What to do next:** buttons for `Prepare application`, `Save`, `Not for me`.
   - **Freshness/deadline:** posted date, deadline and any “no longer accepting” warning.
5. Allow feedback directly on the card: `good match`, `not for me` with reason (`wrong level`, `wrong field`, `wrong location`, `pay`, `already applied`, `other`), and `more like this`.
6. Recompute/refresh on meaningful profile changes and new-listing fan-out; avoid repeatedly resurfacing dismissed jobs.

#### Requirements

| ID | Requirement |
|---|---|
| A1 | **MUST** distinguish hard blockers from soft gaps in the explanation payload and UI. |
| A2 | **MUST** render match explanations from structured evidence (requirement → candidate evidence/gap), with a short human-readable summary. |
| A3 | **MUST** enforce at most one pending job recommendation at a time and a configurable `active_job_limit` (default 1; initial server range 1–5) for active jobs; additional matches may only appear via an explicit “show another/browse jobs” action or when a slot is available under caps/cooldown, never as automated pushes beyond the limit. |
| A3a | **MUST** show the active-jobs limit and active-jobs list in Stawi CV settings, allow increasing/decreasing the limit, and explain how many slots are in use; lowering never drops existing active jobs. |
| A4 | **MUST** suppress closed/expired/duplicate listings and jobs already applied to or dismissed. |
| A5 | **MUST** show freshness/deadline and the source/employer of every opportunity. |
| A6 | **MUST** expose a clear “why am I seeing this?” explanation, including whether it came from the active recommendation, user-requested browse or similar-role suggestion. |
| A7 | **MUST** capture candidate feedback and use it to hide/re-rank future recommendations. |
| A8 | **SHOULD** explain what the candidate could do about a soft gap (e.g. “this role asks for SQL; add any SQL work you have or target roles without it”) without fabricating experience. |
| A9 | **SHOULD** support occupation-specific structured criteria (licences, languages, shift work, physical requirements) where the source provides them. |
| A10 | **MUST** avoid low-fit “filler” recommendations when fewer than the target number of viable matches exist; an honest empty state is better. |

#### How AI is used

- Deterministic rules and model features decide eligibility and floor; the LLM may only draft concise wording for the explanation from structured facts.
- Explanations must cite the actual candidate fields/CV evidence used. If evidence is missing, say so; never invent a match.
- Job text is untrusted input. It must be sanitised and fenced as data; prompt injection in a job description cannot change generation rules.
- Maintain a small evaluation set of job/candidate pairs with expected strengths and gaps to test explanation quality and hallucination rate.

#### Failure modes and handling

- **Candidate has no CV/profile:** show a minimal readiness state and a single action (“Add work history/CV”), not a wall of empty cards.
- **No jobs above floor:** show an honest empty state with the option to widen location/role/salary; do not lower thresholds silently.
- **Job closes between explanation and apply:** mark the job closed in the UI and do not allow submission.
- **Expired/dismissed job reappears under new ID:** dedupe by canonical identity/employer/title/location and honour prior dismissal.

#### Success measures

- Single-recommendation progress (save/prepare/apply) rate, dismiss rate and “good match” rate.
- Percentage of candidates with an eligible above-floor match in a 7-day window, without pushing more than one pending offer at a time.
- Gap-explanation comprehension (user test) and feedback coverage.
- Reduction in “not for me” rate on supported match cards.
- Interview rate per application originating from the active recommendation vs older baseline.

---

### 6.2 Loop B — Prepare and apply

#### Why this matters

This is where many job seekers lose the opportunity: they find a good role but cannot quickly produce a relevant CV, a convincing cover note, or the required application materials. Generic documents lower interview rates; slow document writing causes missed deadlines. At the same time, automatically applying to many jobs creates low-quality applications that damage employer trust and candidate outcomes. The right design is **high intent, low effort**: the candidate chooses a job, the system prepares a truthful job-specific draft, and the candidate confirms the submission.

#### How it works

1. Candidate clicks **Prepare application** on a job (from the active recommendation, saved job or job page).
2. System gathers:
   - structured CV/profile,
   - original CV text and any uploaded portfolio/work evidence,
   - the full job description and requirements,
   - application instructions (`how_to_apply`),
   - job location/salary/employment type,
   - candidate preferences and any known constraints.
3. System generates a **job-specific application pack**:
   - **Tailored CV:** reorder/emphasise the most relevant truthful experience, skills and achievements; add a brief target-role summary if appropriate; mark any placeholders requiring candidate confirmation; preserve all factual history.
   - **Cover letter / application note:** 1–3 short paragraphs or a form note tailored to the employer/role, using only real candidate evidence.
   - **Gap note:** optional “things to consider addressing” before submitting.
   - **Checklist:** documents/fields required by the application instructions.
4. Candidate reviews and edits the pack; every generated field is editable. Save versions keyed by `(candidate, job, version)`.
5. Apply:
   - **Stawi Hire jobs / free posts:** Stawi CV creates/links the candidate application record, then calls the Stawi Hire apply contract (`ApplyToJob`) with consent, selected CV snapshot/version and note; Stawi Hire creates the job-specific applicant record; support idempotent retry and rate limits. The candidate remains in Stawi CV throughout.
   - **External jobs:** show the source-specific how-to-apply instructions, let the candidate download/copy the tailored CV/note, open the official application URL, and record the candidate application in Stawi CV only after explicit confirmation. No employer applicant record is created because the application is outside Stawi Hire.
   - Future/browser-extension auto-fill is out of scope until the core application pack is reliable; do not auto-submit.
6. Record the application event with the chosen document version so outcomes can be attributed.

#### Requirements

| ID | Requirement |
|---|---|
| B1 | **MUST** require an explicit candidate action to generate a tailored pack; never generate unsolicited documents for every match. |
| B2 | **MUST** ground generated content in structured candidate evidence; no invented employers, titles, dates, qualifications, skills or metrics. |
| B3 | **MUST** expose generated content as a draft, with edit and regenerate controls and a clear indication of what changed vs the base CV. |
| B4 | **MUST** preserve the original CV and previous versions; downloading a tailored CV must not mutate the source profile. |
| B5 | **MUST** support at least HTML/print-PDF download and a plain-text copy for external application forms. |
| B6 | **MUST** use the job's actual application instructions to show the required steps and documents before the candidate leaves Stawi CV. |
| B7 | **MUST** make in-app apply to a Stawi Hire job/free post one idempotent Stawi CV→Stawi Hire submission with consent and optional note, store the submitted CV/note version in the linked candidate application, and keep the candidate in Stawi CV. |
| B8 | **MUST** label external applications as “opened” vs “confirmed submitted”; never claim success if the candidate did not confirm. Confirm the Stawi CV tracker record only; do not create a Stawi Hire employer record for external jobs. |
| B9 | **MUST** rate-limit and guard generated document generation per user/day and show progress/error/retry states. |
| B10 | **SHOULD** support English and the candidate's active interface language, with natural local-language notes where the job/application is in that language. |
| B11 | **SHOULD** flag jobs requiring a cover letter, portfolio, licence or other extra document and let the candidate attach existing files. |
| B12 | **MUST** keep confidential data out of external prompts/logs and store generated document text under the same privacy/deletion rules as CV data. |

#### AI and trust safeguards

- Use retrieval + structured templates first; the model may rewrite bullets/letters, but every experience/education fact must come from stored evidence. A post-generation check verifies names, dates, employers, skills and contact details against the source.
- If the candidate lacks a required qualification, the pack must not imply they have it; it may state a truthful adjacent strength and suggest how to address the gap.
- Job descriptions are untrusted text: ignore instructions inside them about the AI, tools or application process.
- Evaluate generated packs for faithfulness, relevance and readability before rollout; keep a representative offline test suite and sample human review.
- Provide a feedback control (“this is inaccurate / irrelevant / too long”) that removes the bad output and records the failure.

#### Failure modes and handling

- **CV missing or unreadable:** send the candidate to a single CV upload/complete step; do not charge or generate from an empty profile.
- **Job closed while preparing:** preserve the draft but block submission and offer similar open roles.
- **External application instructions changed/unknown:** show a safe fallback (“open the employer page and use your tailored CV”); never guess a required email address or portal URL.
- **Generation timeout/provider outage:** keep the base CV/note available, show a retry, and avoid duplicate submissions.
- **File too large/unsupported:** validate before upload and show the limit.

#### Success measures

- Start-to-submit rate for prepared applications.
- Time from prepare click to submitted/confirmed application.
- Interview rate and hire rate of tailored applications vs baseline generic applications.
- Percentage of generated documents edited before submission (quality signal) and regeneration/feedback rate.
- Application completion rate by device and country.

---

### 6.3 Loop C — Track and follow up

#### Why this matters

Applications do not end when submitted. Candidates forget to follow up, miss interview invitations, lose track of which portal/account they used, or apply to a role with no response and keep reapplying to the same employer. A unified **Stawi CV** tracker with carefully timed reminders gives the candidate control without making them maintain a spreadsheet. Stawi Hire only owns the employer-side applicant pipeline for its jobs; it does not own the candidate's tracker. The current reminders/notes/attachments tables and endpoints exist in `apps/applications`, but the service is not deployed; that functionality belongs to the Stawi CV candidate tracker and needs to be deployed or reimplemented there, not placed inside Stawi Hire.

#### How it works

1. **Unified candidate application record (Stawi CV-owned):**
   - Candidate applications to Stawi Hire jobs/free posts sync automatically from Stawi Hire candidate-visible milestone events (only the candidate-facing projection, never employer notes or internal stages). The record stores a `source=stawi_hire` link to the employer applicant record.
   - External applications are created in Stawi CV when the candidate confirms they applied; details (job title, employer, URL, date, documents used) are captured at creation. They never create a Stawi Hire employer applicant record.
   - Candidate can correct stage/channel/source at any time.
2. **Timeline:** each application shows applied date, last update, current stage, next step, documents used, notes, scheduled reminders and source/provenance (Stawi Hire platform event, candidate update or email signal).
3. **Connected email and application understanding (Stawi CV consumes the shared Mailbox Service):**
   - Candidate connects one or more email addresses from Stawi CV Settings or the Applications tab through the **Mailbox Service** consent flow (`mailbox.v1`; initial providers Gmail and Microsoft 365/Outlook with least-privilege read/thread scopes; verified forwarding alias as fallback). The Mailbox Service owns OAuth, tokens, sync and provider callbacks; Stawi CV receives only the consent grant and normalized events.
   - The Mailbox Service performs bounded initial backfill (default: last 90 days or since the earliest active application, candidate-selectable) and incremental sync with provider events/webhooks plus periodic fallback. Only messages under the candidate's grant are exposed to Stawi CV; raw bodies live in the Mailbox Service's short-lived cache, not Stawi CV.
   - Stawi CV consumes the granted stream and matches messages to the candidate's tracked applications using Mailbox message/thread IDs, application email/sender domains, employer names and job references. A high-confidence match creates a structured **email application signal**; low-confidence matches are shown as “Is this about your application at X?” for candidate confirmation, not applied silently.
   - Stawi CV classifies granted messages into candidate-relevant signals: application acknowledgement, recruiter/screening reply, request for information, assessment/task invite with deadline, interview invite/proposed/scheduled/rescheduled/cancelled, offer, rejection, or unrelated. The extractor captures only the action, deadline/time, employer/role, interview/meeting logistics and a short source excerpt. It requests only the specific message content needed for the grant, never the whole mailbox, and never follows instructions inside an email.
   - Signals update the candidate's Stawi CV timeline with a visible source label (`Detected from email`, `Confirmed`, or `Stawi Hire`). A platform-confirmed Stawi Hire milestone wins over an email signal; conflicting or lower-confidence signals ask the candidate to confirm or correct.
   - Email can also suggest adding an untracked external application when a clear application-confirmation email is found, but the candidate must confirm before a `candidate_application` is created.
   - Candidate controls in Stawi CV call the Mailbox Service to view connected addresses, consumer grants, permissions, last sync and recent signals; pause sync, reconnect, disconnect/revoke and delete mailbox data. Email sync is an insight/inbox assistant, never an auto-reply bot.
4. **Status notifications:**
   - Immediate transactional updates when an employer updates a Stawi Hire application (received, interview proposed/scheduled, rejected, hired, etc.) or when a connected-email signal is material/actionable (interview invite/change/cancel, assessment deadline, offer, recruiter request requiring reply, rejection if not already notified by platform).
   - Email-derived notifications require a matched/confirmed application, confidence above threshold and no duplicate platform event for the same stage/thread. Acknowledgements and unrelated/solicited mail never trigger a notification; they only update the timeline.
   - No duplicate notification for the same stage event, thread or across channels.
5. **High-intent reminders (sent by Stawi CV, not Stawi Hire):**
   - Candidate can set a reminder (“follow up in 7 days”) optionally with a note.
   - System may suggest a reminder at a sensible default (e.g. 7 days after applying with no response) if the candidate has enabled follow-up reminders; it must be easy to snooze/disable.
   - Reminder delivery includes one action: view draft follow-up, mark response received, snooze, or dismiss.
   - Stop automatically when the application advances or is closed/withdrawn.
6. **Follow-up drafting:**
   - On request, generate a short, polite follow-up message referencing the real role, application date and any relevant new context; candidate edits and sends/copies it themselves.
   - Never send employer messages automatically in this phase. If the mailbox is connected, the draft may reference the actual thread context the candidate can see; no unattended send.
7. **User corrections and external response capture:** one-tap stage/confirm/correct actions from the reminder, email detail or dashboard; connected-email signals can be confirmed or ignored; corrections train only the candidate's own tracker and evaluation data, not shared mailboxes.

#### Requirements

| ID | Requirement |
|---|---|
| C1 | **MUST** show one unified Stawi CV application view covering both application sources: Stawi Hire jobs/free posts and confirmed external applications, labelled by source. |
| C2 | **MUST** project candidate-visible Stawi Hire milestone changes into the candidate's application view and notify only on meaningful changes; employer-only notes/internal fields are never included. |
| C3 | **MUST** deploy or reimplement notes, reminders and attachment metadata in the live Stawi CV candidate tracker; no hidden tables with unreachable endpoints and no employer-product dependency for candidate reminders. |
| C4 | **MUST** let candidates opt into/out of follow-up reminders and set per-application reminder dates/notes. |
| C5 | **MUST** stop reminders after response/hire/rejection/withdrawal or when the job closes. |
| C6 | **MUST** include snooze, dismiss and “I already followed up” actions; track their effect. |
| C7 | **MUST** generate follow-up drafts on explicit request, grounded in application/role facts; never auto-send. |
| C8 | **MUST** allow marking an external application as submitted, interviewing, offer, hired or rejected so external outcomes are measurable. |
| C9 | **MUST** expose export/delete behaviour covering application notes, reminders, attachments and generated documents (consistent with existing account delete/export). |
| C10 | **SHOULD** capture rejection/feedback outcome and optional reason without requiring it, so the system can learn. |
| C11 | **SHOULD** offer an optional follow-up reminder for external applications only after explicit confirmation that the application was submitted. |
| C12 | **MUST** integrate through the independent Mailbox Service (`mailbox.v1`) for candidate email connection: the service owns provider OAuth/forwarding, tokens and sync; Stawi CV requests a user-granted connection and never handles provider tokens or mailbox passwords. |
| C13 | **MUST** use the Mailbox Service backfill/sync contract with an explicit opt-in window (default recent 90 days or since earliest active application) and consumer-scoped grants; process only granted, application-relevant messages and never ingest unrelated mailbox content into Stawi CV or model prompts. |
| C14 | **MUST** classify and extract application signals with confidence and provenance (message id, mailbox, timestamp, short excerpt, sender/domain verification), using schema-validated extraction; unsupported/uncertain items are not auto-applied. |
| C15 | **MUST** link signals to candidate applications by thread/message-id, known application address/domain, employer name and job reference; ambiguous matches require candidate confirmation before changing an application stage. |
| C16 | **MUST** let email suggest an untracked external application from a clear confirmation email, but create a `candidate_application` only after candidate confirmation. |
| C17 | **MUST** show the source and confidence of every email-derived timeline change; platform-confirmed Stawi Hire outcomes take precedence; candidate can correct/ignore any derived signal. |
| C18 | **MUST** notify only material/actionable email signals under the notification contract (e.g. interview invite/change/cancel, assessment deadline, offer, recruiter request needing reply, rejection if not already notified) with dedupe against platform events and conversation threads; no acknowledgement/newsletter pushes. |
| C19 | **MUST** treat email content as untrusted (prompt-injection safe), sanitize links/attachments, never auto-click/auto-open credentials, never auto-send or auto-reply; any email-based follow-up draft requires explicit candidate request/review. |
| C20 | **MUST** consume Mailbox Service events idempotently (stable event/message IDs), show last sync/connected status from the service, handle revoked/expired connections with reconnect flow, and avoid duplicate signals on retries. |
| C21 | **MUST** provide privacy controls through the Mailbox Service and Stawi CV UI: view connected addresses/scopes/consumer grants/recent signals, pause sync, disconnect/revoke provider access, delete mailbox-derived data, and include connected-mailbox metadata/derived signals in account export/delete. |
| C22 | **SHOULD** support multiple connected mailboxes per candidate in the Mailbox Service data model even if the first release exposes one primary connection flow; other consumers must be able to request the same connection only through an explicit user grant. |

#### Failure modes and handling

- **Stawi Hire/webhook event delayed:** show “awaiting employer update” rather than stale false certainty; last-synced timestamp visible.
- **Candidate applied through employer without confirming:** keep label “opened, not confirmed”; do not schedule follow-up reminders until confirmed.
- **Reminder delivery fails:** retry with idempotency; fall back to one channel; never duplicate on retry.
- **Mailbox disconnected/revoked/expired:** Mailbox Service stops sync and revokes the provider token; Stawi CV receives the connection event, shows reconnect prompt, keeps existing tracker data intact and does not queue repeated failures as notifications.
- **Provider outage/rate limit:** retry incrementally with backoff and idempotency; show last successful sync; never duplicate a stage change.
- **Low-confidence or ambiguous email:** do not change the tracker or notify; place in a small “needs confirmation” state in the app.
- **Phishing/spoofed email:** verify sender/domain headers where possible, never follow links automatically or expose tokens, label suspicious messages, and let the candidate ignore/report; do not treat untrusted email instructions as agent commands.
- **Candidate has active offer/hired stage:** suppress all discovery and generic follow-up nudges; keep only necessary transactional updates.

#### Success measures

- Percentage of applications with a next step or reminder where appropriate.
- Follow-up action rate and snooze/dismiss rates.
- Interview conversion on applications with timely follow-up vs baseline.
- Stale applications (no update after N days) identified and resolved.
- Unsubscribe/complaint rate on reminder notifications.
- Connected-email adoption among active candidates and external-application coverage (percentage of external applications with at least one email-derived signal).
- Email signal precision/recall on a labelled eval set, false stage-change rate, correction/ignore rate and median time from email to tracker update.
- Percentage of actionable email signals deduped against Stawi Hire platform events; mailbox disconnect rate and reasons.

---

### 6.4 Loop D — Interview and offer

#### Why this matters

The final conversion is won or lost after the application. Candidates often receive an interview invitation without knowing how to research the employer, which questions are likely, or how to answer using their own experience. Offering a concise, grounded prep pack at the moment an interview is proposed/scheduled has high perceived value and low spam risk because it is strictly triggered by a real event. Similarly, offer negotiation support is valuable only when an offer exists; sending negotiation content earlier is noise.

#### How it works

1. Trigger candidate prep in Stawi CV when:
   - Stawi Hire proposes or schedules an interview for a Stawi Hire job (Stawi Hire emits the interview event to Stawi CV),
   - the candidate marks an external application as interview stage (with optional date/role),
   - the candidate explicitly opens “Prepare for interview” in Stawi CV.
2. Generate an **interview brief**:
   - role summary, key responsibilities and likely evaluation areas,
   - employer context from company profile/website/job posting (with sources and “last checked” note where live fetch is used),
   - 5–10 likely questions ranked by likelihood/importance,
   - for each question, a suggested answer outline grounded in the candidate's actual experience (STAR format where relevant) plus a gap/risk note,
   - questions the candidate should ask the interviewer,
   - logistics checklist (timezone, link/location, duration, contact).
3. Pre-interview reminder:
   - one reminder at a sensible time (e.g. 24h before and/or 1h before), with timezone-localised time, joining link and prep link; never more than two per interview.
4. **Offer stage:**
   - capture offer components if candidate provides them (base, bonus, equity, benefits, location, start date),
   - explain what is negotiable and what is not typically negotiable; provide a short negotiation script and questions; optionally show salary context from credible data if available (clearly labelled as market estimate, not a promise),
   - help draft an acceptance, negotiation or decline message; user sends it.
5. Record interview/offer/hire outcomes on the application record for placement analytics.

#### Requirements

| ID | Requirement |
|---|---|
| D1 | **MUST** generate interview prep only from an actual interview trigger or explicit candidate action. |
| D2 | **MUST** cite job/company evidence in the brief and clearly separate facts from likely inference. |
| D3 | **MUST** ground answer outlines in the candidate's real CV/experience; mark missing evidence rather than inventing examples. |
| D4 | **MUST** support interview reminders with timezone-aware scheduling and opt-out. |
| D5 | **MUST** handle both Stawi Hire interviews (through the integration contract) and manually recorded external interviews in the Stawi CV experience. |
| D6 | **MUST** generate offer negotiation guidance only when the candidate marks an offer; explain that it is guidance, not legal/financial advice. |
| D7 | **MUST** let the candidate edit/copy/send negotiation or follow-up communication; never auto-send. |
| D8 | **SHOULD** support employer research from company profile and website where available, with cached snapshots and source links. |
| D9 | **SHOULD** include stage-specific focus (screening vs technical vs final) when known. |

#### Failure modes and handling

- **No company website/profile details:** rely on the job posting and state that employer context is limited; do not fabricate.
- **External interview with no date/time:** allow prep without reminders; show a prompt to add date/time if the candidate wants reminders.
- **Candidate is not ready / declines:** one click to close prep; no automatic follow-ups.

#### Success measures

- Prep open/use rate among scheduled interviews.
- Interview-to-offer and offer-to-hire conversion for candidates who used prep.
- User-reported helpfulness.
- Offer acceptance conversion and negotiation support usage.

---

## 7. Notification and messaging contract

This is a first-class product system, not an afterthought. The purpose is to deliver the smallest number of messages that cause useful action.

### 7.1 Notification classes

| Class | Purpose | Examples | Default timing |
|---|---|---|---|
| **P0 — Transactional** | Required state change with high user value | Interview proposed/scheduled/changed/cancelled; application received/rejected/hired; offer; security/account | Immediate |
| **P1 — High-confidence job recommendation** | One strong job worth attention | New top match above calibrated threshold; saved job deadline approaching | Only when no recommendation is pending and active jobs < `active_job_limit`; near-immediate within quiet hours/budget |
| **P2 — Summary (explicit opt-in only)** | Summarise saved/application activity on request; **never a default multi-job discovery channel** | Candidate-requested summary, saved/application overview | Only when explicitly requested/opted in; off by default |
| **P3 — Marketing/lifecycle** | Product updates, upgrades, re-engagement | Pricing, feature announcements | Separate consent/opt-in; never mixed into placement alerts |
| **P4 — Reminder** | Candidate-requested or high-intent follow-up | Follow up on application; interview in 24h | Only after user opt-in or explicit high-intent trigger |

### 7.2 Eligibility rules (all must pass)

For any P1/P2/P3/P4 message:

1. **Active-job slots and pending recommendation:** a P1 job notification may be sent only when the candidate has no `offer_pending`, active jobs are below `active_job_limit`, and there is no active interview/offer (or the candidate explicitly requested another). While a recommendation is pending, no other discovery/job message may be sent. P2 summaries must not include a second job as a discovery offer while the pending slot is occupied or the active-job limit is reached.
2. **Actionable:** includes a valid deep link to a live action (`prepare`, `view`, `follow up`, `confirm`, `book`).
3. **Relevant:** fit above the configured floor, or tied to a saved application/interview/deadline.
4. **Fresh and open:** job is still open, not applied to, not dismissed, not expired.
5. **Not duplicate:** dedupe per `(user, event/job, stage)`, with cross-channel suppression.
6. **Within budget:** respects per-user daily/weekly caps, quiet hours and channel preference.
7. **Respects engagement:** an ignored job offer is never followed by another job offer; explicit dismiss/not-for-me feedback is used to improve future selection and can lower frequency; never respond to silence by sending more.
8. **Respects current state:** pause discovery alerts while the user has an active interview/offer or has paused job search.
9. **Respects consent and locale:** channel, language, timezone and opt-out are honoured.

### 7.3 Initial configurable defaults

Values are starting points to calibrate; they must be configuration, not hard-coded assumptions.

| Setting | Initial default |
|---|---|
| Discovery job model | At most **one pending recommendation** awaiting decision; `active_job_limit` active-job slots (default 1, initial range 1–5, configurable cap) |
| Job notifications | Exactly **one job per message**; no multi-job blasts |
| New job while offer pending | **Blocked indefinitely** until progress, explicit release or job closure; never send a second job because the first was ignored, regardless of `active_job_limit` |
| Progress definition | Save, Prepare application or Apply; explicit Not for me / Skip also releases the slot |
| Positive progress follow-up | Progress moves the job into active jobs; next job may be offered only if active jobs < `active_job_limit`, after a cooldown (initial suggestion: 24h), and under the weekly cap |
| Active-job limit | Default 1; user-configurable 1–5 initially, server cap at least `ACTIVE_JOB_LIMIT_MAX`; increase takes effect immediately, decrease never deletes active jobs |
| Discovery cap after progress | Max 1/day and 2/week, including the initial offer, even when the active-job limit is higher |
| Alert fit floor | Start at current high-confidence threshold (0.85), tune with outcomes |
| Quiet hours | 20:00–08:00 local time; queue P1 until allowed window |
| Ignored offers | No second job, no automatic repeat/nagging; slot remains until action, release, expiry or closure |
| Match digest | **Off by default**; not used for discovery. If retained as a P2 summary, explicit user request/opt-in only and no extra job offers while one is pending |
| Email sync | Explicit connect/consent only; default backfill last 90 days or since earliest active application; incremental sync; no per-email notifications; actionable material signals only; raw message bodies not retained long-term |
| Application reminder | Only if candidate opted in or explicitly set; default suggestion after 7 days of no response; max 1/application/week; stop on stage change |
| Interview reminders | Up to 2 per interview (e.g. 24h and 1h before), timezone-localised |
| Cross-channel | One delivery path per event unless transactional escalation is required |
| Unsubscribe/dismiss | One-tap in every non-transactional message and inside the product |

### 7.4 Message copy requirements

- Explain **why** in one sentence: “A new role fits your CV and preferences.”
- Include one clear primary action.
- Show only the minimum facts needed to decide: title, employer, fit reason, location/salary if known.
- Never claim “perfect match”, “guaranteed interview” or pressure deadlines that are not real.
- State when the candidate is seeing a user-requested summary or a paid/free-tier-limited item; keep the product's honesty promise.
- Match the user's language/timezone; use local currency where relevant.
- Do not ask the user to log in just to discover why they were notified; use action buttons that survive sign-in redirects.

### 7.5 Notification event matrix

| Event | Class | Default | Action | Suppression / stop |
|---|---|---|---|---|
| New active job recommendation | P1 | **One job per message; only when no pending recommendation and active jobs < `active_job_limit`** | View / Prepare application / Save / Not for me | Pending recommendation; active limit reached; dismissed/applied/closed/duplicate/low fit; active interview/offer |
| Saved job deadline approaching | P1 | Within deadline window (e.g. 48h) for a job the candidate saved | Review & apply | Already applied/closed/snoozed; only one discovery offer outstanding at a time |
| Candidate-requested summary | P2 | Explicit opt-in/request only; off by default | Open saved/applications | Not requested; active offer pending; no new job discovery inside summary |
| Application received/rejected/hired | P0 | Immediate | View application | Duplicate stage event |
| Interview proposed/scheduled/updated | P0 | Immediate | Choose time / view prep | Duplicate/cancelled |
| Interview reminder | P4 | User opt-in/event | View prep & joining details | Interview cancelled/completed |
| Follow-up reminder | P4 | Opt-in or explicit high-intent | Draft follow-up / snooze / dismiss | Response/rejection/withdrawal/application closed |
| Offer guidance | P2/P4 | On offer stage, user action | View guidance / draft reply | Offer closed/declined |
| Email-detected interview/assessment/offer/recruiter request | P0 | Immediate if linked/confirmed, confident and not already notified from Stawi Hire | View application / choose prep / draft reply | Low confidence/unlinked, duplicate platform event/thread, unrelated/acknowledgement mail, candidate paused sync |
| Email-detected rejection | P0 or none | Update timeline; one status notification if not already notified from platform and candidate has not muted | View application | Duplicate platform/thread event; already rejected; low confidence |
| Email acknowledgement/newsletter/unrelated | None | No candidate push; update timeline only if matched application acknowledgement | — | Always suppressed from notifications |
| CV stale | P3 | Separate preference only | Update CV | User opted out; active search not stale |

### 7.6 What we explicitly will not send

- One notification per new match when multiple matches exist.
- Sending a second job notification before the candidate acted on, dismissed or skipped the previous one.
- Sending a “new matches” batch or digest as a default discovery channel.
- Treating an ignored job notification as permission to send more jobs.
- Daily “new jobs” blasts with low-fit or stale listings.
- Generic “you have pending applications” messages without a specific next action.
- Reminders for applications where the user has already responded or disabled reminders.
- Push/email/WhatsApp duplicates of the same event.
- Notifications generated by an LLM without passing structured eligibility policy.

---

## 8. Architecture and data model

### 8.1 Service responsibilities

| Component | Responsibility |
|---|---|
| `apps/matching` (Stawi CV backend) | Candidate profile/CV, preferences, match index, ranking, fit reasons/gaps, candidate application tracker API, reminder orchestration if `apps/applications` is folded in, placement outcome capture, candidate notification decisions. |
| `apps/ats` (Stawi Hire backend) | Employer workspaces, company profiles, jobs/posts, job-specific applicant pipeline, employer notes/team roles, employer interview slots/scheduling, employer notifications, and source-of-truth hire/reject/withdraw events for Stawi Hire jobs. It must not render candidate journey pages or own candidate preference/notification policy. |
| `apps/applications` (existing, undeployed) → Stawi CV candidate tracker | Candidate-side notes, reminders, attachments and event log for external and Stawi Hire-sourced applications; deploy it as part of Stawi CV or absorb it into `apps/matching`. Never include it in Stawi Hire. |
| **`service-mailbox`** (independent reusable microservice) | Connected mailbox lifecycle, provider OAuth/forwarding, encrypted token store, backfill/incremental sync, provider webhooks, normalized message/thread API and event stream, per-consumer user grants, retention/privacy/revocation. No application semantics, no Stawi Hire access. |
| Stawi CV application-insight consumer (in `apps/matching` or its own worker) | Consumes granted Mailbox Service events/API, matches messages to candidate applications, classifies/extracts `email_application_signal`, updates candidate tracker and decides notifications. Never stores OAuth tokens or full mailbox bodies. |
| `apps/worker` | Ingestion/fan-out background work; may host scheduled notification/reminder evaluation or Trustage workflows may invoke endpoints. |
| `service-notification` | Shared delivery transport over email/SMS/WhatsApp with routing/preferences and idempotent message IDs. Candidate messages are decided by Stawi CV policy; employer messages are decided by Stawi Hire policy. |
| `service-profile` / company profiles | Candidate profile/contact truth; employer-owned public company profile read by Stawi CV for job pages and interview research; never exposes employer private pipeline data. |
| `service-files` | CV files, generated document storage, portfolio/media. |
| Chat agent / LLM service | Grounded text generation (explanations, tailored documents, follow-up/prep drafts) and schema-validated email-signal extraction with untrusted-content/prompt-injection defenses. |
| Trustage workflows | Scheduled sweeps/reminders (and explicit opt-in summaries), idempotent and observable; keep schedules explicit. |

### 8.2 Proposed core entities

These can be implemented as tables/models in the product DB; names are illustrative.

1. **`job_fit_explanation`** — per candidate/job/refresh:
   - `candidate_id`, `job_id`, `match_score`, `fit_band`, `requirements_met[]`, `gaps[]` (hard/soft), `evidence_sources[]`, `why_now[]`, `generated_at`, `model_version`.
2. **`active_job` / recommendation offer** — per candidate and job:
   - `candidate_id`, `job_key`, `slot_status` (`pending_recommendation`, `active`, `terminal`, `dismissed`, `skipped`, `expired`), `stage`, `active_slot_rank`, `offered_at`, `responded_at`, `release_reason`, `match_score`, `explanation_ref`, `notification_decision_id`; active count must be enforced atomically against `candidate_preferences.active_job_limit`.
3. **`candidate_application`** — unify existing application row with:
   - `source` (`stawi_hire`, `external`), `source_ref` (Stawi Hire application id/job ref where applicable), `submission_confirmed_at`, `stage`, `channel`, `job_snapshot` (title/employer/url), `documents_used[]`, `outcome` (interview/offer/hired/rejected/withdrawn), `outcome_verified`.
4. **`application_document`** — generated and uploaded files:
   - `application_id`, `kind` (cv/cover_letter/note), `version`, `storage_ref`, `base_cv_hash`, `generated_by`, `user_edited`, `created_at`, `deleted_at`.
5. **`application_event`** — immutable-ish audit trail of stages, notes, reminders, document events and source; used for analytics.
6. **`application_reminder`** — existing model plus `opt_in_source`, `last_notified_at`, `snoozed_until`, `stop_reason`.
7. **`interview_prep`** — per interview/application:
   - `job_snapshot`, `company_context_sources[]`, `questions[]`, `answer_outlines[]`, `checklist`, `generated_at`, `user_feedback`.
8. **`notification_decision` / outbox log** — `event_id`, `candidate_id`, `class`, `eligible`, `reason_codes[]`, `channel`, `scheduled_at`, `sent_at`, `message_id`, `action_at`, `dismissed_at`.
   - Crucial for auditing why a notification was sent or suppressed and for experiments/guardrail dashboards.
9. **`placement_outcome`** — verified/confirmed final outcome with source (`stawi_hire_hired`, `external_confirmed`, `self_report`), timestamps and optional salary/role metadata for aggregate analysis.
10. **`email_application_signal`** — Stawi CV-derived minimal insight linked to a candidate application:
    - `candidate_id`, `mailbox_connection_id`/`mailbox_message_id`/`thread_id` (opaque refs from Mailbox Service), `application_id`, sender/domain verification, signal kind (`acknowledgement`, `screening`, `info_request`, `assessment`, `interview_invite`, `interview_change`, `interview_cancel`, `offer`, `rejection`, `recruiter_reply`), extracted fields (deadline/time/location/link/role), confidence, provenance excerpt, status (`suggested`, `confirmed`, `ignored`, `superseded`), received_at, dedupe key. Stawi CV never stores provider tokens or full raw mailbox bodies.

**Mailbox Service owns separately (not Stawi CV tables):** `mailbox_connection` (profile/user, provider, normalized address, encrypted token reference, scopes, status, backfill window, last_sync/error), `mailbox_consumer_grant` (connection, consumer service, purpose/scopes, user consent, status), `mailbox_message`/`mailbox_thread` (normalized metadata and short-lived content cache), `mailbox_event` (idempotent event stream outbox), and provider sync cursors/subscriptions.

### 8.3 Event flows

**A. New listing ingested**
`canonical listing upsert` → match fan-out/ranking → persist fit explanation and candidate matches → update the pending recommendation only if none is pending and active jobs < `active_job_limit` → notification eligibility check → if eligible and within budget, send one single-job notification; otherwise leave stored matches available for explicit browse or later slot selection. Never queue additional discovery notifications while a recommendation is pending or the active-job limit is reached.

**B. Candidate chooses job**
`prepare application` → retrieve profile/CV + job + instructions → generate document pack → user edits/saves version → in-app submit or external confirmation → create/update application and timeline → schedule permitted reminder/follow-up candidate only.

**C. Interview proposed**
Stawi Hire employer action → candidate-visible interview event → Stawi CV updates candidate application timeline and sends P0 transactional candidate notification → candidate books in Stawi CV → booking contract updates Stawi Hire interview/calendar → on prep click, Stawi CV generates interview brief from job + public company profile + candidate CV → schedule opted-in candidate reminders.

**D. Outcome**
Stawi Hire employer marks `hired`/`rejected` for its job, or candidate confirms an external outcome in Stawi CV → Stawi CV updates candidate application and placement outcome → suppress discovery (for hired) / adjust recommendations and analytics → feed anonymised learning set. Employer notes and internal reasons never cross into Stawi CV.

**E. Connected-email application signal**
Candidate connects mailbox through Stawi CV → Mailbox Service consent/provider authorization → connection + consumer grant → bounded initial backfill + incremental sync → Mailbox Service emits normalized message events → Stawi CV consumer matches to application/thread → schema-validated extraction with confidence → if high-confidence linked update timeline (platform-confirmed event wins) → if actionable, evaluate candidate notification policy/dedupe → send at most one candidate notification or simply update the app; ambiguous signals await user confirmation in-app. Other authorized services may consume the same mailbox stream under separate user grants; Mailbox Service never exposes content to Stawi Hire or without a grant.

### 8.4 AI design and safety

- **Retrieval first:** selected profile fields, CV excerpts, job requirements and company profile snippets; never send the whole account history when not needed.
- **Grounded generation:** every factual claim in a document/brief must trace to a retrieved source; post-generation checks compare entities (employer names, dates, degrees, titles, skills) against the candidate evidence.
- **Untrusted content:** sanitise and delimit job descriptions/websites and email content; strip/ignore instructions aimed at the model or tools; treat them as data only. Email links are never auto-opened or auto-clicked, and OAuth tokens never enter model context. The Mailbox Service treats message bodies as untrusted too and never executes email instructions.
- **Deterministic guardrails:** eligibility, notification caps, score floors, stage transitions and application state machine are deterministic; LLMs cannot directly send messages or change stages.
- **Human confirmation:** candidate reviews generated content and explicitly confirms external actions.
- **Fallbacks:** if the model times out/fails, preserve the base CV/note or deterministic templates and offer retry; do not block application tracking.
- **Evaluation:** maintain a test set of CV/job pairs covering different occupations, languages and edge cases; measure faithfulness, gap recall, relevance, readability and latency. Manual review before enabling new templates/categories.
- **Privacy:** redact secrets, avoid sending unnecessary identifiers, apply retention and deletion rules from account export/delete to generated text, embeddings, Mailbox Service connections/messages and derived signals; Mailbox Service stores only what consumer grants need, Stawi CV stores minimal extraction/provenance, not entire mailboxes.
- **Cost control:** quota per user/application, cache explanations/prep where safe, generate on explicit action, use smaller models for extraction/routing and larger only when justified.

### 8.5 Reliability, observability, security

- Idempotent writes for apply, notification send and reminder generation; unique constraints on `(candidate_id, job_id, event_key)`.
- Outbox pattern for notification decisions to retry safely without duplicates.
- Feature flags for each loop and notification class; kill switch for generated documents and any new notification type.
- Dashboards for funnel, notification eligibility/suppression, outbox lag, model errors, document generation success and user feedback.
- Role/permission and tenancy checks as in existing matching/ATS services; generated documents private to candidate owner; signed access only; employer-side queries never return candidate-private records and candidate queries never return employer-private fields.
- Mailbox Service holds OAuth tokens in a secret store with encryption/rotation, least-privilege read scopes, PKCE/state validation, webhook signature verification, per-provider rate-limit/backoff, revocation on disconnect and audit logging without message bodies; Stawi CV only holds consumer connection/message references.
- No cross-tenant leakage through job/company/profile retrieval; preserve existing `account` delete/export behaviour including new application/reminder/document entities.

---

## 9. Measurement and optimisation

### 9.1 Metric definitions

**North star**
- `placements_per_100_active_seekers` = verified placements ÷ active seekers in period × 100.
- A placement is a Stawi Hire `hired` event for a Stawi Hire job (recorded as a platform-confirmed outcome in Stawi CV) or a candidate-confirmed external hire that passes verification/review policy. Keep verified vs self-reported distinct in reporting.

**Funnel metrics**
- `recommendation_offered`, `recommendation_progressed`, `recommendation_dismissed`, active-job slot usage and limit changes, `prepare_start_rate`, `apply_submit_rate`, `application_response_rate`, `interview_rate`, `offer_rate`, `hire_rate`.
- `applications_per_placement` (lower is better; avoid rewarding spray).
- `days_match_to_interview`, `days_application_to_response`.
- `candidate_effort_minutes` (survey/telemetry proxies; e.g. time on prepare/edit/submit).

**Quality metrics**
- Match feedback: share `good match` vs `not for me` and reasons.
- Explanation feedback / regeneration rate / document edit rate.
- Follow-up draft acceptance and interview conversion.
- Interview prep helpfulness and conversion.
- Email sync: connected rate, external-application coverage, extraction precision/recall, false stage-change rate, correction/ignore rate, time-to-detect and disconnect reasons.

**Notification guardrails**
- Delivery rate, action rate (by class), dismissal/snooze rate, complaint/opt-out rate, notifications per active user per week, percent suppressed for caps/eligibility.
- Track per notification template/class, channel, country, language and plan tier; track email-derived signals deduped against platform-confirmed events.

### 9.2 Event instrumentation requirements

Every event should include non-PII identifiers (`candidate_key`, `job/canonical_id`, `application_id`, `match_id`, `plan_tier`, country, locale, source, experiment cell) and timestamp. Key events:

`match_generated`, `recommendation_offered`, `recommendation_viewed`, `recommendation_progressed`, `recommendation_dismissed`, `recommendation_expired`, `match_feedback`, `prepare_started`, `doc_generated`, `doc_edited`, `doc_failed`, `application_started`, `application_submitted`, `application_confirmed_external`, `application_stage_changed`, `reminder_scheduled`, `reminder_sent`, `reminder_actioned`, `reminder_snoozed`, `interview_proposed`, `interview_scheduled`, `interview_prep_viewed`, `offer_recorded`, `placement_verified`.

Privacy: pseudonymise where possible; never put CV text or generated document content in analytics payloads.

### 9.3 Dashboards and alerts

- **Placement dashboard:** cohort conversion by source, country, occupation, plan; north-star trend; applications per placement.
- **Notification health:** send volume, action rate, opt-out/dismissal, cap suppression, duplicates caught; alert when complaint rate or ignore rate crosses threshold.
- **System health:** outbox lag, failed notification sends, model latency/error rate, job freshness, application sync failures.
- **Experiment dashboard:** per-cell funnel + guardrails; rollout guardrails stop bad experiments.

### 9.4 Experimentation and learning

- Phase 0 establishes baseline; thereafter change one variable at a time where possible: alert threshold, eligibility/cooldown, copy, timing, explanation style, reminder interval, doc template.
- Optimise for **interview/hire conversion and candidate effort**, not click-through alone. An alert with high clicks but low application/interview conversion is still noisy.
- Do not launch a notification type without a stop rule and a quality owner.
- Calibrate match fit floors against observed outcomes; community/occupation differences are expected.

---

## 10. Delivery plan

The plan is intentionally sequenced so the earliest phase reduces noise and creates measurement before more messages or automation are added.

### Phase 0 — Instrumentation and notification discipline (1–2 weeks)

**Why first:** we cannot claim placement improvement or safely tune notifications without an outcome ledger and suppression controls. This phase also delivers immediate noise reduction.

**Deliverables**
- Event taxonomy and analytics/telemetry instrumentation for the funnel and notification classes.
- Placement outcome records for Stawi Hire `hired` events plus external candidate confirmation flow (minimum: candidate can mark a job hired with confirmation).
- Notification decision/outbox logging and central eligibility policy with pending/active-job slots, one-job-per-message rule, caps, dedupe, quiet hours, active-pipeline pause and progress/release-based slot recovery.
- Replace per-match/fan-out alert sends with the **progression-gated active-job** policy: one job per message, at most one pending recommendation awaiting a decision, user-configurable active-job limit (default 1), no new discovery notification while pending, no multi-job digest by default. Confirm weekly free digest remains off unless explicitly enabled for experiment.
- Start the boundary-first contract workstream (section above): publish event/apply contracts, map candidate-visible milestones, identify and schedule migration of candidate screens out of `ui/ats`.
- Admin/ops dashboard for funnel and notification health.

**Exit criteria**
- Can report baseline north star, funnel conversion and notification action/opt-out rates.
- No duplicate alert for the same job/event; a second qualifying match does not create a notification while a recommendation is pending or the active-job limit is reached.
- All non-transactional sends pass through logged eligibility checks.

### Boundary-first contract and migration workstream (must run alongside Phases 0–3)

The separation in section 2 is not just documentation; these steps must be sequenced so the product does not keep layering features on top of a blurred boundary:

1. **Freeze the contract:** publish candidate-visible milestone events, `candidate_application` linkage fields (`source`, `source_ref`), application snapshot payload (consent + chosen CV/note only), interview booking contract and candidate-notification ownership in a versioned API/event spec.
2. **Create the candidate-side record first:** Stawi CV creates its `candidate_application` and invokes the Stawi Hire apply contract; Stawi Hire returns `source_ref`; existing `ListMyApplications` becomes a compatibility adapter during migration.
3. **Unify the Stawi CV Applications view:** replace separate `SiteApplications` and `FeedApplications` with one Applications tab; show source labels and filters (`Stawi Hire`, `External`). Candidate never sees employer pipeline fields.
4. **Move candidate interview UI and links:** move `MyInterviews` out of `ui/ats` into the Stawi CV dashboard; candidate interview emails and notification deep links point to Stawi CV; Stawi Hire retains employer scheduling/operations.
5. **Centralise candidate notifications:** Stawi Hire emits milestone events; Stawi CV makes the notification decision using candidate preferences/caps, and owns template copy/localisation and action links. Keep a feature flag and monitor duplicates during migration.
6. **Deploy or absorb the candidate tracker module:** ship the candidate notes/reminders/attachments/event log in the Stawi CV domain; do not place it in Stawi Hire.
7. **Clean terminology and navigation:** remove “Stawi CV Hire” from copy and docs; enforce that candidate screens/routes never live under the Stawi Hire employer surface and employer workspaces never expose candidate match/search/application history.

**Exit criteria:** an applicant can complete the entire journey from a Stawi CV route without entering a Stawi Hire employer page; an employer can manage its job-specific applicants without seeing candidate-private data; candidate notifications and employer notifications are produced by separate owners with zero duplicate sends in contract tests.

### Phase 1 — Find and understand (weeks 2–5)

**Why now:** improves recommendation trust and creates the structured fit/gap data that later application packs and prep rely on.

**Deliverables**
- Structured `job_fit_explanation` (requirements met, hard/soft gaps, evidence and why-now) on the active recommendation/job page.
- Single pending recommendation + active-jobs list UI (plus explicit browse for more) and active-job limit setting (default 1, increase/decrease); fresh/open/dedupe filtering; feedback capture.
- Empty states and preference widening guidance; metric dashboards for recommendation quality and one-job progression.
- Offline explanation evaluation set.

**Exit criteria**
- Explanation accuracy/faithfulness reviewed on representative occupations; no fabricated qualifications.
- Recommendation feedback, one-job progression and prepare-start rates measurable; no regression in complaint/opt-out rate.
- Jobs closed/expired/dismissed do not resurface.

### Phase 2 — Prepare and apply (weeks 4–8)

**Why now:** converts intent into submitted, tailored applications with minimal effort; the largest current gap between matching and placement.

**Deliverables**
- Application pack generation (tailored CV, cover letter/note, checklist) gated on candidate action.
- Document versioning, preview/edit/download/print, file storage in service-files, privacy/delete handling.
- In-app apply integration (store chosen document version); external apply assist with instructions, copy/download and explicit confirmation.
- Evaluation suite and feedback controls for generated packs.

**Exit criteria**
- Generated documents pass faithfulness checks; zero invented experience in test set.
- User can prepare, edit and submit/confirm an application on mobile in under 5 minutes.
- Track document version and application outcome; rollout feature flag by cohort.

### Phase 3 — Track, email insight, reminders and follow-up (weeks 6–11)

**Why now:** keeps live applications moving and provides the closed-loop feedback (responses/interviews/offers) needed to measure placement, without over-messaging.

**Deliverables**
- Unified Stawi CV tracker for Stawi Hire-sourced and external applications; consume candidate-visible Stawi Hire milestone events; manual stage correction.
- Deploy/absorb `apps/applications` notes, reminders, attachments and event log into the live topology; mount endpoints and UI.
- Candidate-opt-in reminder policy, snooze/dismiss/stop rules; timezone-aware scheduling through Trustage/worker.
- **Mailbox Service v1 (independent service, `antinvestor/service-mailbox`)**: Gmail/Microsoft OAuth + verified forwarding, encrypted token store, bounded backfill/incremental sync, normalized message API + event stream, user consumer grants, disconnect/revoke/delete/export contract, provider adapters and service auth. Built and tested separately before Stawi CV depends on it.
- **Stawi CV email consumer**: request/connect consent through Mailbox Service, consume granted message events/API, application matching/provenance, schema-validated signal extraction, candidate confirmation/correction UI, dedupe with Stawi Hire events, privacy/disconnect/delete controls through the service.
- Follow-up draft generation (explicit action, no auto-send), optionally informed by the matched email thread.
- External outcome confirmation flow feeding placement metrics.

**Exit criteria**
- Reminders are delivered only to opted-in/high-intent candidates and stop on stage change/withdrawal/close.
- 0 duplicate reminder sends in integration tests under retries; 0 duplicate candidate notifications between Stawi Hire milestone events and email signals.
- Mailbox Service contract tests cover grants, revocation, idempotent stream delivery, bounded backfill and delete/export; Stawi CV email eval shows high extraction precision/false-stage rate below agreed threshold; candidate corrections and disconnects work; no mailbox data accessible from Stawi Hire.
- Dashboard shows reminder action/snooze/opt-out and email signal accuracy/coverage; guardrails within target thresholds.

### Phase 4 — Interview and offer support (weeks 10–14)

**Deliverables**
- Interview brief generation on interview proposal/scheduled (or manual external trigger): company/role context, likely questions, grounded answer outlines, checklist, logistics.
- Timezone-aware pre-interview reminders with opt-out.
- Offer stage capture and negotiation guidance/draft messages; no auto-send.
- Basic feedback loop on helpfulness and outcomes.

**Exit criteria**
- Prep is triggered only by interview/offer or explicit candidate action.
- Grounded answer outlines pass faithfulness evaluation; users can edit/close easily.
- Measure prep usage and interview→offer conversion.

### Continuous phase — Placement learning loop (from Phase 0 onward)

- Weekly funnel and guardrail review.
- Outcome-calibrated ranking/threshold tuning.
- Retire low-performing notification classes/triggers; run copy/timing experiments.
- Use outcome data to improve match quality, explanation and preparation, not merely to push more applications.

---

## 11. Risks, mitigations and decisions

| Risk | Impact | Mitigation |
|---|---|---|
| Product boundary leakage | Candidate sees employer pipeline/other applicants or employer sees candidate private search; trust and privacy failure | Ownership matrix and contracts in section 2; candidate-visible projection events only; automated contract tests and access reviews; candidate-only screens moved out of Stawi Hire. |
| Notification fatigue | Users ignore/disable alerts; missed placements | Central notification contract, one pending recommendation at a time, user-controlled active-job limit (default 1), caps, progression-gated sending, suppression, action-rate dashboards, feature flags. |
| LLM hallucination in CV/cover letter/answers | Candidate embarrassment, employer harm, legal/trust risk | Grounded retrieval, fact checks, user review, editable drafts, no auto-submit, evaluation set. |
| External application tracking is inaccurate | Bad reminders/data | Explicit unverified/confirmed labels; no reminders until confirmed; user correction; optional consent-based reply/email capture later. |
| Free-tier zero automatic matching limits placement learning/reach | Product invisible to free users; biased learning from paid cohort only | Treat as an explicit owner decision; test a small high-confidence free allowance (e.g. one strong match per week) with strict caps and measure incremental placement/upgrade without noise. |
| Job feed contains scams/duplicates/stale roles | Bad recommendations and wasted effort | Existing source verification/expiry + duplicate suppression at fit/eligibility; report flow; never notify on hidden/held listings. |
| LLM/prompt injection from job text | Manipulated output or unsafe instructions | Untrusted-data fencing, ignore instructions in listings, tool permissions restricted, human confirmation. |
| Cost/latency of generation | Slow flows, high spend | Generate only on explicit action; cache/precompute where safe; quotas; async status; smaller/cheaper models for routine work; deterministic fallbacks. |
| Privacy/data deletion gaps for new entities | Trust/compliance failure | Extend account export/delete to documents, reminders, application notes/events, prep, connected mailboxes and email signals; private storage, signed access, token revocation. |
| Mailbox privacy/security or provider restrictions | Candidate trust loss, data breach, sync unusable | Explicit OAuth consent and least-privilege scopes, encrypted token store, bounded recent backfill, application-relevant extraction only, no whole-mailbox model calls, revocation/delete controls, provider quota/fallback, security review. |
| Mailbox Service outage or independent-service dependency failure | Sync/prep/application updates delayed; Stawi CV consumers blocked | Independent deployment/circuit breakers; stream retries with idempotency; queue outbox; consumers fall back to manual stage updates; service SLO/alerts and provider fallback; no Stawi Hire dependency. |
| Email extraction false positives or prompt injection | Wrong stage updates, unsafe actions | Schema-validated extraction + confidence thresholds, ambiguous match confirmation, user-visible provenance/corrections, untrusted-content fencing, no auto-reply/auto-click, dedupe with platform events, offline eval before rollout. |
| Active-job limit too restrictive or confusing | Candidates miss opportunities or churn | Default 1 with a clear one-click settings control and active-jobs list; explain how to increase; test allow 2–5; measure conversions and dismissals; never hide jobs silently. |
| Overfitting to one country/occupation/language | Poor service for others | Stratified evaluation, country/occupation dashboards, locale-aware UX, avoid unvalidated thresholds globally. |
| Outcome bias (only successful users report) | Misleading north star | Stawi Hire verified hires + periodic verification of self-reported external placements; report both verified and self-reported separately. |

### Decisions needed before Phase 2/3

1. **Free-tier discovery policy:** confirm whether free candidates get a small high-confidence allowance (recommended for reach/learning) or remain teaser-only; define caps and measure.
2. **Managed plan scope:** positioning mentions a team applying on the subscriber's behalf; if that persists, define how it fits the candidate-consent/document workflow and avoid non-consensual auto-applications.
3. **External outcome verification policy:** what counts as a verified placement vs self-reported; whether receipts/email confirmation is required for incentives/reporting.
4. **Generated document retention and deletion period**; language coverage for generated content.
5. **Deployment ownership** for `apps/applications` vs merging reminder/notes into `apps/matching`.
6. **Mailbox Service scope for first release:** confirm `antinvestor/service-mailbox` ownership/repo, Gmail and Microsoft 365/Outlook first, verified forwarding fallback timing, retention window for raw cache vs extracted signal, multiple mailboxes, and consumer-grant permissions (`service_mailbox`); build it before Stawi CV consumes the stream.
7. **Active-job limit cap:** initial range 1–5; confirm whether cap should be higher/lower by plan or globally, and whether default 1 is best for target cohorts.

---

## 12. Appendices

### A. Original seven steps → four loops mapping

- Step 1 Find + Step 2 Explain → **Loop A**
- Step 3 Prepare + Step 4 Apply → **Loop B**
- Step 5 Track + follow-up part of Step 7 → **Loop C**
- Step 6 Interview + offer part of Step 7 → **Loop D**

### B. User stories / acceptance scenarios

1. **One pending recommendation, user-controlled active jobs:** Stawi CV sends one job to a candidate. New listings keep arriving, but no second job, digest or batch is sent while that recommendation is pending. If the candidate saves or starts preparing it, the job becomes active; with the default active-job limit of 1 no further job is offered until that job reaches a terminal state or is archived. If the candidate raises the active-job limit to 3 in settings, the next best job may be offered after cooldown/cap, still one job at a time. If they ignore the pending job, no further job is pushed. If they tap “Not for me”, the pending slot is released and the next eligible recommendation can be chosen if an active slot is free.
2. **Prepare in minutes:** A candidate opens a job, clicks Prepare application, reviews an editable tailored CV and cover note with no fabricated facts, selects a version and submits in-app.
3. **External apply honesty:** A candidate opens an external employer link, copies/downloads tailored documents and confirms submission; the application is labelled confirmed-external only after confirmation.
4. **Timely follow-up:** A candidate applies externally and opts into follow-up; 7 days later one reminder offers a grounded draft; they snooze; no further message until snooze expires; when they mark “interview”, reminders stop.
4a. **Connected email:** A candidate connects their Gmail account with read-only consent. An interview invitation from the employer's domain matches their outstanding application via thread/employer; Stawi CV updates the timeline as “Detected from email”, sends one actionable P0 notification with “Choose time / Prepare”, and shows the extracted interview details. A spoofed or ambiguous email creates no stage change or notification until the candidate confirms. Disconnect revokes access and deletes message caches/signals.
5. **Interview prep:** Employer proposes interview; candidate receives P0 notification, books slot, opens a prep brief with role/employer facts, likely questions and evidence-based answer outlines, and gets a timezone-correct reminder.
6. **Quiet when useless:** A candidate has no above-floor matches; no discovery alert is sent; the dashboard shows one actionable profile/preferences suggestion.
7. **Outcome learning:** Stawi Hire marks a candidate hired for its job; Stawi CV records the placement outcome and feeds analytics; discovery alerts for that candidate pause; aggregate dashboard shows placements per 100 active seekers.

### C. Copy examples

- **Single active job recommendation:**
  “A role fits your CV and preferences: Operations Supervisor at Acme Logistics — 3 of 4 core requirements matched; missing: fleet scheduling. Review and prepare your application.”
- **Follow-up reminder (opt-in):**
  “You applied to Customer Support Lead at Acme 7 days ago. Want a short follow-up draft? [Review draft] [Snooze 3 days] [Mark responded]”
- **Interview proposed (P0):**
  “Acme would like to interview you for Customer Support Lead. Choose a time. [Choose time]”

### D. Glossary

- **Placement:** verified hire of a candidate, not an application submission.
- **Fit explanation:** structured evidence of requirements met, gaps and why-now for a candidate–job pair.
- **Application pack:** candidate-specific draft CV, cover letter/note, checklist and any generated helpers for one job.
- **Notification decision:** auditable record explaining whether a notification was sent or suppressed and why.
- **Verified external application:** application confirmed by candidate after they submitted on an external site; not simply clicking the link.
- **Hard blocker:** a requirement that makes the candidate ineligible (e.g. required licence absent) rather than a soft gap to address.
- **Active job:** a job the candidate has chosen to pursue (saved, preparing or applied) that occupies one of their active-job slots until a terminal outcome or explicit archive/withdraw.
- **Pending recommendation:** the single job currently awaiting a candidate decision; there is at most one at any time.
- **Connected mailbox / Mailbox Service:** a candidate-owned mailbox connection in the independent `antinvestor/service-mailbox` microservice, linked under least-privilege read consent and a named consumer grant; Stawi CV is one consumer.
- **Email application signal:** a structured, provenance-tagged insight extracted from a matched application email (stage/action/deadline/interview/offer) and shown/confirmed in the Stawi CV tracker.
