# Stawi CV Placement Engine Roadmap

- **Date:** 2026-12-29
- **Status:** Proposed for implementation
- **Scope:** Candidate journey across matching, applications, notifications, ATS hand-off, CV/document tools and interview/offer support in `stawi.opportunities/opportunities`
- **Audience:** Product, design, backend, frontend, data, operations
- **Related docs:** `2026-12-27-company-profiles.md`, `docs/marketing/positioning.md`, `docs/ops/ats-runbook.md`, `docs/ops/data-storage.md`

---

## 1. Executive summary

Stawi CV currently does several parts of the job-search journey well:

- It collects and normalises listings from many sources.
- It scores and ranks opportunities against a CV and preferences.
- It alerts paid subscribers about strong matches and sends digests.
- It lets candidates apply to Stawi CV Hire jobs or free posts in-app.
- It tracks application stages and lets employers move candidates through a hiring pipeline.
- It gives candidates CV feedback, an ATS-style report, export tools and a general side-chat.

That is a strong foundation, but it is **not yet a placement system**. A candidate still has to assemble the journey themselves: decide which few jobs are worth pursuing, understand what is missing, write a tailored CV and cover letter, apply properly, remember to follow up, prepare for interviews and negotiate an offer. The product also risks becoming noisy if every new match or status change becomes a separate notification.

This roadmap streamlines the journey into **four loops** and one operating principle: **the product should recommend the single highest-value next action, remove as much work as possible from that action, and stay quiet when there is nothing useful to do.**

The goal is not to increase applications submitted. The goal is to increase **verified successful placements per active seeker** while reducing the effort a seeker must spend and protecting them from notification fatigue.

### The four loops

1. **Find and understand** — show a small number of genuinely viable opportunities and explain both strengths and gaps.
2. **Prepare and apply** — when the candidate chooses a job, generate a truthful tailored application pack and make applying as close to one step as possible.
3. **Track and follow up** — maintain a single application timeline and send a reminder/follow-up only when it helps the candidate act.
4. **Interview and offer** — when an interview or offer exists, provide focused preparation and negotiation guidance grounded in the actual job and the candidate's real experience.

These four loops replace seven mostly disconnected feature areas with one continuous candidate flow.

---

## 2. Why this roadmap exists

### 2.1 What exists today

The current system has real assets to build on:

| Area | Existing capability | What it means for this roadmap |
|---|---|---|
| Discovery | Crawler, frontier worker, ingestion, dedupe, freshness and expiry | Good inventory foundation; reasoning should focus on which jobs to surface, not collecting more noise. |
| Matching | Semantic + keyword matching, title/occupation/seniority/location rules, preferences, feedback, match reasons, new-listing fan-out | Strong retrieval and ranking base; explanations and gap reporting need to become structured and useful. |
| Alerts and digests | Paid match alerts, delayed free teaser, match digests, weekly jobs digest behind a flag, notification templates and preferences | Delivery infrastructure exists; policy and batching need to prevent noise. |
| CV tools | Upload/extraction, structured CV editing, CV strength report, priority fixes, matched-job ATS report, HTML/PDF export | Good inputs for tailoring; the system currently optimises a general CV, not a job-specific application pack. |
| Apply | In-app `ApplyToJob` for Stawi CV jobs/free posts; external how-to-apply text and link-out; cover note field | The apply surface exists; document generation, external assistance and a unified flow are incomplete. |
| Tracking | Application stages and channels on the dashboard; ATS status notifications; interview invitations and booking | Tracking works at a basic level; reminders/follow-up delivery is not live, external applications are manual, and there is no closed-loop verification of external outcomes. |
| Interview logistics | Interview proposals, slot selection, scheduling, ICS, “My interviews”, ATS employer pipeline | Good event source for interview-prep triggers; no interview content preparation exists. |
| Company context | Company profiles with logo, description, website, industry and location on public job pages | Useful context for employer research in interview prep and application packs. |
| AI assistant | General onboarding/opportunity side-chat; CV structured extraction | Can provide conversational support, but is not a reliable substitute for structured workflow generation without grounding and evaluation. |

### 2.2 Current gap against the original seven-step vision

| Original step | Today | Gap that hurts placements |
|---|---|---|
| 1. Find the right job | Mostly implemented | Too much of the burden is still on browsing/filtering; shortlist quality and “worth my time” judgement need to be sharper, especially across free/paid tiers. |
| 2. Explain the match and gaps | Partial | One-line match reasons and generic suggestions do not tell a candidate what to do next or whether a gap is fatal, learnable or irrelevant. |
| 3. Prepare tailored CV and cover letter | Missing | The candidate must rewrite documents for every job, which causes delay, generic applications and drop-off. |
| 4. Apply | Partial | In-app apply works, but external applications are manual link-outs and there is no application pack or guided submission. |
| 5. Track applications | Partial | Stages exist, but reminders, follow-up nudges, notes/attachments and response detection are missing or not deployed. |
| 6. Prepare for interviews | Logistics only | Candidates can book a time, but receive no employer brief, likely questions or grounded answer preparation. |
| 7. Follow up and negotiate | Missing | No follow-up drafting, employer communication support or offer negotiation guidance. |

### 2.3 The failure mode to avoid

Two failure modes are equally harmful:

1. **Under-delivery:** the product finds jobs but leaves the candidate to do the hard work alone. Applications never get sent, or are sent with a generic CV and no follow-up.
2. **Over-notification:** the product proves it is “working” by sending more alerts, digests and reminders. Users ignore them, disable notifications or associate Stawi CV with noise. Once that happens, even high-value alerts stop being read.

The roadmap is designed to prevent both: **higher placement outcomes per unit of candidate effort and per notification sent.**

---

## 3. Goals, metrics and principles

### 3.1 North-star goal

**Increase verified placements per 100 active job seekers per month.**

A placement is a hire (Stawi CV ATS `hired`, or a verified/confirmed external hire where integration is not possible). Secondary outcomes — interviews and offers — are leading indicators, not the final goal.

### 3.2 Supporting goals

- **Quality over volume:** fewer, better applications per candidate and fewer, more relevant notifications.
- **Lower effort:** each recommended action should take minutes, not an evening; the application pack should be reviewable and editable in one flow.
- **Trustworthy guidance:** every match, gap, generated document and prep answer must be grounded in the candidate's real profile/CV and the actual opportunity.
- **Closed loop:** learn from outcomes (view, save, apply, response, interview, offer, hire, rejection) and feed those outcomes back into matching, alert eligibility and coaching.
- **Privacy and control:** candidates own their data, choose channels/cadence, can dismiss, snooze, correct or delete, and know when AI is generating text.

### 3.3 Non-goals

- Mass auto-application or spraying applications to many jobs.
- Auto-sending messages to employers without explicit user approval.
- Inventing skills, experience, degrees, employers or achievements in a CV, cover letter or interview answer.
- Replacing the candidate's judgement or guaranteeing employment.
- Turning every strong match into an individual notification.
- Building seven separate mini-products before the core placement loop works.

### 3.4 Product principles

1. **One next action:** every screen and notification answers “what should I do now?”
2. **Explain the why:** match reasons, gaps, notifications and generated documents state the evidence and the trade-off.
3. **Earn the notification:** if there is no concrete action, do not send anything. A missed opportunity is better than repeated low-value interruptions.
4. **Ask before doing expensive or sensitive work:** generate a tailored CV, cover letter or interview brief only when the candidate has chosen that job or has an interview.
5. **Make the safe path the default:** edits are easy, generated content is marked, submissions are idempotent, and the user confirms external actions.
6. **Mobile and data conscious:** the journey must work on a phone, low bandwidth, intermittent connectivity and multiple languages/currencies.
7. **Measure placement, not activity:** success is not an email opened or an application submitted; it is a hire.

---

## 4. Streamlined user journey and state model

### 4.1 Four loops

| Loop | Candidate question | Included work | Primary outcome |
|---|---|---|---|
| **A. Find & understand** | “Is this job worth my time?” | Matching, ranking, shortlist, fit explanation, gaps, freshness/eligibility | Candidate chooses a small number of viable jobs |
| **B. Prepare & apply** | “Can I send a strong application quickly?” | Tailored CV, cover letter/note, review/edit, in-app apply, external apply assist, tracking | Submitted application with the best truthful presentation |
| **C. Track & follow up** | “Where does each application stand and what should I do next?” | Unified tracker, ATS sync, status updates, reminders, follow-up drafting, snooze/dismiss | Timely follow-up without nagging |
| **D. Interview & offer** | “How do I prepare and negotiate?” | Employer brief, likely questions, grounded answer outlines, logistics, offer guidance | Better interview/offer conversion |

### 4.2 Candidate placement state machine

The product should reason about one continuous lifecycle per candidate–job pair:

```text
discovered
  → shown / shortlisted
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
  expired / job_closed
  external_application_unverified → user_confirmed_external
```

Rules:
- A job in a terminal state (`hired`, `rejected`, `withdrawn`, `closed`, `dismissed`, `expired`) never generates discovery alerts again unless the user explicitly opts into similar roles.
- “Preparing” is a first-class state: generated documents are drafts until the candidate confirms.
- External applications are labelled unverified until the candidate confirms they submitted them; notification/measurement logic must not treat clicking an external link as a hire signal.
- Every state transition can be audited and exported for the user.

### 4.3 Candidate effort budget

The product should respect explicit effort budgets as design constraints:

- **Discovery notification:** read + decide in under 60 seconds.
- **Application preparation:** generated pack reviewed/edited in under 5 minutes.
- **Application submission:** under 2 minutes for Stawi CV jobs.
- **Follow-up:** review/send under 2 minutes.
- **Interview prep:** first useful prep brief in under 5 minutes.
- **Notification volume:** default non-transactional cap of 2–3 touches per user per week, tunable by the user.

If a feature cannot fit the budget, it should be simplified before launch.

---

## 5. Functional specifications

Each requirement below is written to be buildable and testable. IDs are stable for tickets/traceability. “MUST” means required for the phase; “SHOULD” can be refined during implementation.

### 5.1 Loop A — Find and understand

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
4. Show a **shortlist of top 1–5 actionable jobs** (not an infinite feed) with:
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
| A3 | **MUST** keep the default candidate shortlist small and ranked; no infinite “all matches” page without an explicit user action. |
| A4 | **MUST** suppress closed/expired/duplicate listings and jobs already applied to or dismissed. |
| A5 | **MUST** show freshness/deadline and the source/employer of every opportunity. |
| A6 | **MUST** expose a clear “why am I seeing this?” explanation, including whether it came from a shortlist, digest, saved search or similar-role suggestion. |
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

- Top-3 match apply/start rate and “good match” rate.
- Percentage of candidates with at least one above-floor match in a 7-day window.
- Gap-explanation comprehension (user test) and feedback coverage.
- Reduction in “not for me” rate on supported match cards.
- Interview rate per application originating from shortlist vs older baseline.

---

### 5.2 Loop B — Prepare and apply

#### Why this matters

This is where many job seekers lose the opportunity: they find a good role but cannot quickly produce a relevant CV, a convincing cover note, or the required application materials. Generic documents lower interview rates; slow document writing causes missed deadlines. At the same time, automatically applying to many jobs creates low-quality applications that damage employer trust and candidate outcomes. The right design is **high intent, low effort**: the candidate chooses a job, the system prepares a truthful job-specific draft, and the candidate confirms the submission.

#### How it works

1. Candidate clicks **Prepare application** on a job (from shortlist, saved job or job page).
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
   - **Stawi CV Hire jobs / free posts:** call `ApplyToJob` with consent, selected CV document/version and note; support idempotent retry and rate limits.
   - **External jobs:** show the source-specific how-to-apply instructions, let the candidate download/copy the tailored CV/note, open the official application URL, and record the application only after explicit confirmation.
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
| B7 | **MUST** make in-app apply one idempotent submission with consent and optional note, and store the submitted CV/note version. |
| B8 | **MUST** label external applications as “opened” vs “confirmed submitted”; never claim success if the candidate did not confirm. |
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

### 5.3 Loop C — Track and follow up

#### Why this matters

Applications do not end when submitted. Candidates forget to follow up, miss interview invitations, lose track of which portal/account they used, or apply to a role with no response and keep reapplying to the same employer. A unified tracker with carefully timed reminders gives the candidate control without making them maintain a spreadsheet. The current reminders/notes/attachments tables and endpoints exist in `apps/applications`, but the service is not deployed; that functionality needs to become part of the live product or be reimplemented in the main service.

#### How it works

1. **Unified application record:**
   - Stawi CV Hire/free-post applications sync automatically from ATS status/stage changes.
   - External applications are created when the candidate confirms they applied; details (job title, employer, URL, date, documents used) are captured at creation.
   - Candidate can correct stage/channel/source at any time.
2. **Timeline:** each application shows applied date, last update, current stage, next step, documents used, notes and scheduled reminders.
3. **Status notifications:**
   - Immediate transactional updates when an employer updates a Stawi CV application (received, interview proposed/scheduled, rejected, hired, etc.).
   - No duplicate notification for the same stage event or across channels.
4. **High-intent reminders:**
   - Candidate can set a reminder (“follow up in 7 days”) optionally with a note.
   - System may suggest a reminder at a sensible default (e.g. 7 days after applying with no response) if the candidate has enabled follow-up reminders; it must be easy to snooze/disable.
   - Reminder delivery includes one action: view draft follow-up, mark response received, snooze, or dismiss.
   - Stop automatically when the application advances or is closed/withdrawn.
5. **Follow-up drafting:**
   - On request, generate a short, polite follow-up message referencing the real role, application date and any relevant new context; candidate edits and sends/copies it themselves.
   - Never send employer messages automatically in this phase.
6. **External response capture:** allow one-tap stage updates from the reminder/email/dashboard; optionally parse replies/email in a later phase only with explicit user consent and clear provider constraints.

#### Requirements

| ID | Requirement |
|---|---|
| C1 | **MUST** show one unified application view covering Stawi CV ATS applications and confirmed external applications. |
| C2 | **MUST** sync ATS stage/status changes into the candidate's application view and notify only on meaningful changes. |
| C3 | **MUST** deploy or reimplement notes, reminders and attachment metadata in the live application service; no hidden tables with unreachable endpoints. |
| C4 | **MUST** let candidates opt into/out of follow-up reminders and set per-application reminder dates/notes. |
| C5 | **MUST** stop reminders after response/hire/rejection/withdrawal or when the job closes. |
| C6 | **MUST** include snooze, dismiss and “I already followed up” actions; track their effect. |
| C7 | **MUST** generate follow-up drafts on explicit request, grounded in application/role facts; never auto-send. |
| C8 | **MUST** allow marking an external application as submitted, interviewing, offer, hired or rejected so external outcomes are measurable. |
| C9 | **MUST** expose export/delete behaviour covering application notes, reminders, attachments and generated documents (consistent with existing account delete/export). |
| C10 | **SHOULD** capture rejection/feedback outcome and optional reason without requiring it, so the system can learn. |
| C11 | **SHOULD** offer an optional follow-up reminder for external applications only after explicit confirmation that the application was submitted. |

#### Failure modes and handling

- **ATS/webhook delayed:** show “awaiting employer update” rather than stale false certainty; last-synced timestamp visible.
- **Candidate applied through employer without confirming:** keep label “opened, not confirmed”; do not schedule follow-up reminders until confirmed.
- **Reminder delivery fails:** retry with idempotency; fall back to one channel; never duplicate on retry.
- **Candidate has active offer/hired stage:** suppress all discovery and generic follow-up nudges; keep only necessary transactional updates.

#### Success measures

- Percentage of applications with a next step or reminder where appropriate.
- Follow-up action rate and snooze/dismiss rates.
- Interview conversion on applications with timely follow-up vs baseline.
- Stale applications (no update after N days) identified and resolved.
- Unsubscribe/complaint rate on reminder notifications.

---

### 5.4 Loop D — Interview and offer

#### Why this matters

The final conversion is won or lost after the application. Candidates often receive an interview invitation without knowing how to research the employer, which questions are likely, or how to answer using their own experience. Offering a concise, grounded prep pack at the moment an interview is proposed/scheduled has high perceived value and low spam risk because it is strictly triggered by a real event. Similarly, offer negotiation support is valuable only when an offer exists; sending negotiation content earlier is noise.

#### How it works

1. Trigger prep when:
   - an employer proposes or schedules an interview through Stawi CV Hire,
   - the candidate marks an external application as interview stage (with optional date/role),
   - the candidate explicitly opens “Prepare for interview”.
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
| D5 | **MUST** handle both Stawi CV ATS interviews and manually recorded external interviews. |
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

## 6. Notification and messaging contract

This is a first-class product system, not an afterthought. The purpose is to deliver the smallest number of messages that cause useful action.

### 6.1 Notification classes

| Class | Purpose | Examples | Default timing |
|---|---|---|---|
| **P0 — Transactional** | Required state change with high user value | Interview proposed/scheduled/changed/cancelled; application received/rejected/hired; offer; security/account | Immediate |
| **P1 — High-confidence opportunity** | One or a small number of strong matches worth attention | New top match above calibrated threshold; saved job deadline approaching | Batched or near-immediate within budget |
| **P2 — Digest / scheduled** | Summarise actionable activity when opted in | Match digest, weekly summary | Only when there are qualifying items |
| **P3 — Marketing/lifecycle** | Product updates, upgrades, re-engagement | Pricing, feature announcements | Separate consent/opt-in; never mixed into placement alerts |
| **P4 — Reminder** | Candidate-requested or high-intent follow-up | Follow up on application; interview in 24h | Only after user opt-in or explicit high-intent trigger |

### 6.2 Eligibility rules (all must pass)

For any P1/P2/P3/P4 message:

1. **Actionable:** includes a valid deep link to a live action (`prepare`, `view`, `follow up`, `confirm`, `book`).
2. **Relevant:** fit above the configured floor, or tied to a saved application/interview/deadline.
3. **Fresh and open:** job is still open, not applied to, not dismissed, not expired.
4. **Not duplicate:** dedupe per `(user, event/job, stage)`, with cross-channel suppression.
5. **Within budget:** respects per-user daily/weekly caps, quiet hours and channel preference.
6. **Respects engagement:** if the user ignores or dismisses repeated discovery notices, reduce frequency or pause; never respond to silence by sending more.
7. **Respects current state:** pause discovery alerts while the user has an active interview/offer or has paused job search.
8. **Respects consent and locale:** channel, language, timezone and opt-out are honoured.

### 6.3 Initial configurable defaults

Values are starting points to calibrate; they must be configuration, not hard-coded assumptions.

| Setting | Initial default |
|---|---|
| Discovery alerts per user | Max 1/day and 2–3/week |
| Coalescing | One message names at most 2 best matches; do not send one message per match |
| Alert fit floor | Start at current high-confidence threshold (0.85), tune with outcomes |
| Quiet hours | 20:00–08:00 local time; queue P1/P2 until allowed window |
| Ignored discovery notices | After 2–3 ignored/dismissed in sequence, pause or switch to lower-frequency digest |
| Match digest | Only when at least one qualifying unseen match exists |
| Application reminder | Only if candidate opted in or explicitly set; default suggestion after 7 days of no response; max 1/application/week; stop on stage change |
| Interview reminders | Up to 2 per interview (e.g. 24h and 1h before), timezone-localised |
| Cross-channel | One delivery path per event unless transactional escalation is required |
| Unsubscribe/dismiss | One-tap in every non-transactional message and inside the product |

### 6.4 Message copy requirements

- Explain **why** in one sentence: “A new role fits your CV and preferences.”
- Include one clear primary action.
- Show only the minimum facts needed to decide: title, employer, fit reason, location/salary if known.
- Never claim “perfect match”, “guaranteed interview” or pressure deadlines that are not real.
- State when the candidate is seeing a digest or a paid/free-tier-limited item; keep the product's honesty promise.
- Match the user's language/timezone; use local currency where relevant.
- Do not ask the user to log in just to discover why they were notified; use action buttons that survive sign-in redirects.

### 6.5 Notification event matrix

| Event | Class | Default | Action | Suppression / stop |
|---|---|---|---|---|
| New strong match above floor | P1 | Coalesced / capped | View job, Prepare application | Dismissed/applied/closed/duplicate/low fit |
| Saved job deadline approaching | P1 | Within deadline window (e.g. 48h) | Review & apply | Already applied/closed/snoozed |
| Match digest | P2 | Opt-in cadence | Review top matches | No qualifying items; user off; active interview/offer |
| Application received/rejected/hired | P0 | Immediate | View application | Duplicate stage event |
| Interview proposed/scheduled/updated | P0 | Immediate | Choose time / view prep | Duplicate/cancelled |
| Interview reminder | P4 | User opt-in/event | View prep & joining details | Interview cancelled/completed |
| Follow-up reminder | P4 | Opt-in or explicit high-intent | Draft follow-up / snooze / dismiss | Response/rejection/withdrawal/application closed |
| Offer guidance | P2/P4 | On offer stage, user action | View guidance / draft reply | Offer closed/declined |
| CV stale | P3 | Separate preference only | Update CV | User opted out; active search not stale |

### 6.6 What we explicitly will not send

- One notification per new match when multiple matches exist.
- Daily “new jobs” blasts with low-fit or stale listings.
- Generic “you have pending applications” messages without a specific next action.
- Reminders for applications where the user has already responded or disabled reminders.
- Push/email/WhatsApp duplicates of the same event.
- Notifications generated by an LLM without passing structured eligibility policy.

---

## 7. Architecture and data model

### 7.1 Service responsibilities

| Component | Responsibility |
|---|---|
| `apps/matching` | Candidate profile/CV, preferences, match index, ranking, fit reasons/gaps, application tracking API, reminder orchestration if `apps/applications` is folded in, outcome capture, notification decision inputs. |
| `apps/ats` | Employer jobs, application stages, interviews, calendar booking, ATS status events, candidate notifications for in-app applications. |
| `apps/applications` (existing, undeployed) or equivalent module | Application notes, reminders, attachments, event log; should be deployed or absorbed into matching before reliance. |
| `apps/worker` | Ingestion/fan-out background work; may host scheduled notification/reminder evaluation or Trustage workflows may invoke endpoints. |
| `service-notification` | Templated delivery over email/SMS/WhatsApp with routing/preferences and idempotent message IDs. |
| `service-profile` / company profiles | Candidate profile/contact truth; employer brand context for job pages and interview prep. |
| `service-files` | CV files, generated document storage, portfolio/media. |
| Chat agent / LLM service | Grounded text generation (explanations, tailored documents, follow-up/prep drafts) with retrieval and prompt-injection defenses. |
| Trustage workflows | Scheduled sweeps/digests/reminders, idempotent and observable; keep schedules explicit. |

### 7.2 Proposed core entities

These can be implemented as tables/models in the product DB; names are illustrative.

1. **`job_fit_explanation`** — per candidate/job/refresh:
   - `candidate_id`, `job_id`, `match_score`, `fit_band`, `requirements_met[]`, `gaps[]` (hard/soft), `evidence_sources[]`, `why_now[]`, `generated_at`, `model_version`.
2. **`application`** — unify existing application row with:
   - `source` (`ats`, `external`), `submission_confirmed_at`, `stage`, `channel`, `job_snapshot` (title/employer/url), `documents_used[]`, `outcome` (interview/offer/hired/rejected/withdrawn), `outcome_verified`.
3. **`application_document`** — generated and uploaded files:
   - `application_id`, `kind` (cv/cover_letter/note), `version`, `storage_ref`, `base_cv_hash`, `generated_by`, `user_edited`, `created_at`, `deleted_at`.
4. **`application_event`** — immutable-ish audit trail of stages, notes, reminders, document events and source; used for analytics.
5. **`application_reminder`** — existing model plus `opt_in_source`, `last_notified_at`, `snoozed_until`, `stop_reason`.
6. **`interview_prep`** — per interview/application:
   - `job_snapshot`, `company_context_sources[]`, `questions[]`, `answer_outlines[]`, `checklist`, `generated_at`, `user_feedback`.
7. **`notification_decision` / outbox log** — `event_id`, `candidate_id`, `class`, `eligible`, `reason_codes[]`, `channel`, `scheduled_at`, `sent_at`, `message_id`, `action_at`, `dismissed_at`.
   - Crucial for auditing why a notification was sent or suppressed and for experiments/guardrail dashboards.
8. **`placement_outcome`** — verified/confirmed final outcome with source (`ats_hire`, `external_confirmed`, `self_report`), timestamps and optional salary/role metadata for aggregate analysis.

### 7.3 Event flows

**A. New listing ingested**
`canonical listing upsert` → match fan-out/ranking → persist fit explanation and matches → notification eligibility check → if eligible and within budget, enqueue coalesced alert; otherwise leave in shortlist/digest.

**B. Candidate chooses job**
`prepare application` → retrieve profile/CV + job + instructions → generate document pack → user edits/saves version → in-app submit or external confirmation → create/update application and timeline → schedule permitted reminder/follow-up candidate only.

**C. Interview proposed**
ATS event → update application stage → P0 transactional notification → on candidate view/prep click, generate interview brief from job + company profile + CV → schedule opted-in reminders.

**D. Outcome**
ATS hired/rejected or candidate-confirmed external outcome → update application and placement outcome → suppress discovery (for hired) / adjust recommendations and analytics → feed anonymised learning set.

### 7.4 AI design and safety

- **Retrieval first:** selected profile fields, CV excerpts, job requirements and company profile snippets; never send the whole account history when not needed.
- **Grounded generation:** every factual claim in a document/brief must trace to a retrieved source; post-generation checks compare entities (employer names, dates, degrees, titles, skills) against the candidate evidence.
- **Untrusted content:** sanitise and delimit job descriptions/websites; strip/ignore instructions aimed at the model or tools; treat them as data only.
- **Deterministic guardrails:** eligibility, notification caps, score floors, stage transitions and application state machine are deterministic; LLMs cannot directly send messages or change stages.
- **Human confirmation:** candidate reviews generated content and explicitly confirms external actions.
- **Fallbacks:** if the model times out/fails, preserve the base CV/note or deterministic templates and offer retry; do not block application tracking.
- **Evaluation:** maintain a test set of CV/job pairs covering different occupations, languages and edge cases; measure faithfulness, gap recall, relevance, readability and latency. Manual review before enabling new templates/categories.
- **Privacy:** redact secrets, avoid sending unnecessary identifiers, apply retention and deletion rules from account export/delete to generated text and embeddings.
- **Cost control:** quota per user/application, cache explanations/prep where safe, generate on explicit action, use smaller models for extraction/routing and larger only when justified.

### 7.5 Reliability, observability, security

- Idempotent writes for apply, notification send and reminder generation; unique constraints on `(candidate_id, job_id, event_key)`.
- Outbox pattern for notification decisions to retry safely without duplicates.
- Feature flags for each loop and notification class; kill switch for generated documents and any new notification type.
- Dashboards for funnel, notification eligibility/suppression, outbox lag, model errors, document generation success and user feedback.
- Role/permission and tenancy checks as in existing matching/ATS services; generated documents private to owner; signed access only.
- No cross-tenant leakage through job/company/profile retrieval; preserve existing `account` delete/export behaviour including new application/reminder/document entities.

---

## 8. Measurement and optimisation

### 8.1 Metric definitions

**North star**
- `placements_per_100_active_seekers` = verified placements ÷ active seekers in period × 100.
- A placement is an ATS `hired` event or a candidate-confirmed external hire that passes verification/review policy. Keep verified vs self-reported distinct in reporting.

**Funnel metrics**
- `shortlist_impressions`, `shortlist_open_rate`, `prepare_start_rate`, `apply_submit_rate`, `application_response_rate`, `interview_rate`, `offer_rate`, `hire_rate`.
- `applications_per_placement` (lower is better; avoid rewarding spray).
- `days_match_to_interview`, `days_application_to_response`.
- `candidate_effort_minutes` (survey/telemetry proxies; e.g. time on prepare/edit/submit).

**Quality metrics**
- Match feedback: share `good match` vs `not for me` and reasons.
- Explanation feedback / regeneration rate / document edit rate.
- Follow-up draft acceptance and interview conversion.
- Interview prep helpfulness and conversion.

**Notification guardrails**
- Delivery rate, action rate (by class), dismissal/snooze rate, complaint/opt-out rate, notifications per active user per week, percent suppressed for caps/eligibility.
- Track per notification template/class, channel, country, language and plan tier.

### 8.2 Event instrumentation requirements

Every event should include non-PII identifiers (`candidate_key`, `job/canonical_id`, `application_id`, `match_id`, `plan_tier`, country, locale, source, experiment cell) and timestamp. Key events:

`match_generated`, `match_shown`, `match_feedback`, `match_dismissed`, `prepare_started`, `doc_generated`, `doc_edited`, `doc_failed`, `application_started`, `application_submitted`, `application_confirmed_external`, `application_stage_changed`, `reminder_scheduled`, `reminder_sent`, `reminder_actioned`, `reminder_snoozed`, `interview_proposed`, `interview_scheduled`, `interview_prep_viewed`, `offer_recorded`, `placement_verified`.

Privacy: pseudonymise where possible; never put CV text or generated document content in analytics payloads.

### 8.3 Dashboards and alerts

- **Placement dashboard:** cohort conversion by source, country, occupation, plan; north-star trend; applications per placement.
- **Notification health:** send volume, action rate, opt-out/dismissal, cap suppression, duplicates caught; alert when complaint rate or ignore rate crosses threshold.
- **System health:** outbox lag, failed notification sends, model latency/error rate, job freshness, application sync failures.
- **Experiment dashboard:** per-cell funnel + guardrails; rollout guardrails stop bad experiments.

### 8.4 Experimentation and learning

- Phase 0 establishes baseline; thereafter change one variable at a time where possible: alert threshold, batch size, copy, timing, explanation style, reminder interval, doc template.
- Optimise for **interview/hire conversion and candidate effort**, not click-through alone. An alert with high clicks but low application/interview conversion is still noisy.
- Do not launch a notification type without a stop rule and a quality owner.
- Calibrate match fit floors against observed outcomes; community/occupation differences are expected.

---

## 9. Delivery plan

The plan is intentionally sequenced so the earliest phase reduces noise and creates measurement before more messages or automation are added.

### Phase 0 — Instrumentation and notification discipline (1–2 weeks)

**Why first:** we cannot claim placement improvement or safely tune notifications without an outcome ledger and suppression controls. This phase also delivers immediate noise reduction.

**Deliverables**
- Event taxonomy and analytics/telemetry instrumentation for the funnel and notification classes.
- Placement outcome records for ATS hires plus external confirmation flow (minimum: candidate can mark a job hired with confirmation).
- Notification decision/outbox logging and central eligibility policy with caps, dedupe, quiet hours, active-pipeline suppression and ignored-alert reduction.
- Coalesce current match alert sends (best 1–2 matches per send; no per-match message storm). Confirm weekly free digest remains off unless explicitly enabled for experiment.
- Admin/ops dashboard for funnel and notification health.

**Exit criteria**
- Can report baseline north star, funnel conversion and notification action/opt-out rates.
- No duplicate alert for the same job/event; a second qualifying match within the batching window does not create a separate notification.
- All non-transactional sends pass through logged eligibility checks.

### Phase 1 — Find and understand (weeks 2–5)

**Why now:** improves shortlist trust and creates the structured fit/gap data that later application packs and prep rely on.

**Deliverables**
- Structured `job_fit_explanation` (requirements met, hard/soft gaps, evidence and why-now) on shortlist/job page.
- Top 1–5 actionable shortlist UI; fresh/open/dedupe filtering; feedback capture.
- Empty states and preference widening guidance; metric dashboards for shortlist quality.
- Offline explanation evaluation set.

**Exit criteria**
- Explanation accuracy/faithfulness reviewed on representative occupations; no fabricated qualifications.
- Shortlist feedback and prepare-start rates measurable; no regression in complaint/opt-out rate.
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

### Phase 3 — Track, reminders and follow-up (weeks 6–10)

**Why now:** keeps live applications moving and provides the closed-loop feedback (responses/interviews/offers) needed to measure placement, without over-messaging.

**Deliverables**
- Unified tracker for ATS and external applications; sync ATS status events; manual stage correction.
- Deploy/absorb `apps/applications` notes, reminders, attachments and event log into the live topology; mount endpoints and UI.
- Candidate-opt-in reminder policy, snooze/dismiss/stop rules; timezone-aware scheduling through Trustage/worker.
- Follow-up draft generation (explicit action, no auto-send).
- External outcome confirmation flow feeding placement metrics.

**Exit criteria**
- Reminders are delivered only to opted-in/high-intent candidates and stop on stage change/withdrawal/close.
- 0 duplicate reminder sends in integration tests under retries.
- Dashboard shows reminder action/snooze/opt-out; guardrails within target thresholds.

### Phase 4 — Interview and offer support (weeks 8–12)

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

## 10. Risks, mitigations and decisions

| Risk | Impact | Mitigation |
|---|---|---|
| Notification fatigue | Users ignore/disable alerts; missed placements | Central notification contract, caps, batching, suppression, action-rate dashboards, feature flags. |
| LLM hallucination in CV/cover letter/answers | Candidate embarrassment, employer harm, legal/trust risk | Grounded retrieval, fact checks, user review, editable drafts, no auto-submit, evaluation set. |
| External application tracking is inaccurate | Bad reminders/data | Explicit unverified/confirmed labels; no reminders until confirmed; user correction; optional consent-based reply/email capture later. |
| Free-tier zero automatic matching limits placement learning/reach | Product invisible to free users; biased learning from paid cohort only | Treat as an explicit owner decision; test a small high-confidence free allowance (e.g. one strong match per week) with strict caps and measure incremental placement/upgrade without noise. |
| Job feed contains scams/duplicates/stale roles | Bad recommendations and wasted effort | Existing source verification/expiry + duplicate suppression at fit/eligibility; report flow; never notify on hidden/held listings. |
| LLM/prompt injection from job text | Manipulated output or unsafe instructions | Untrusted-data fencing, ignore instructions in listings, tool permissions restricted, human confirmation. |
| Cost/latency of generation | Slow flows, high spend | Generate only on explicit action; cache/precompute where safe; quotas; async status; smaller/cheaper models for routine work; deterministic fallbacks. |
| Privacy/data deletion gaps for new entities | Trust/compliance failure | Extend account export/delete to documents, reminders, application notes/events and prep; private storage and signed access. |
| Overfitting to one country/occupation/language | Poor service for others | Stratified evaluation, country/occupation dashboards, locale-aware UX, avoid unvalidated thresholds globally. |
| Outcome bias (only successful users report) | Misleading north star | ATS verified hires + periodic verification of self-reported external placements; report both verified and self-reported separately. |

### Decisions needed before Phase 2/3

1. **Free-tier discovery policy:** confirm whether free candidates get a small high-confidence allowance (recommended for reach/learning) or remain teaser-only; define caps and measure.
2. **Managed plan scope:** positioning mentions a team applying on the subscriber's behalf; if that persists, define how it fits the candidate-consent/document workflow and avoid non-consensual auto-applications.
3. **External outcome verification policy:** what counts as a verified placement vs self-reported; whether receipts/email confirmation is required for incentives/reporting.
4. **Generated document retention and deletion period**; language coverage for generated content.
5. **Deployment ownership** for `apps/applications` vs merging reminder/notes into `apps/matching`.

---

## 11. Appendices

### A. Original seven steps → four loops mapping

- Step 1 Find + Step 2 Explain → **Loop A**
- Step 3 Prepare + Step 4 Apply → **Loop B**
- Step 5 Track + follow-up part of Step 7 → **Loop C**
- Step 6 Interview + offer part of Step 7 → **Loop D**

### B. User stories / acceptance scenarios

1. **Strong match, no noise:** A paid candidate receives at most one batched alert for 2 new qualifying matches; both match cards show evidence and gaps; a third match waits for digest/shortlist and does not create a third notification.
2. **Prepare in minutes:** A candidate opens a job, clicks Prepare application, reviews an editable tailored CV and cover note with no fabricated facts, selects a version and submits in-app.
3. **External apply honesty:** A candidate opens an external employer link, copies/downloads tailored documents and confirms submission; the application is labelled confirmed-external only after confirmation.
4. **Timely follow-up:** A candidate applies externally and opts into follow-up; 7 days later one reminder offers a grounded draft; they snooze; no further message until snooze expires; when they mark “interview”, reminders stop.
5. **Interview prep:** Employer proposes interview; candidate receives P0 notification, books slot, opens a prep brief with role/employer facts, likely questions and evidence-based answer outlines, and gets a timezone-correct reminder.
6. **Quiet when useless:** A candidate has no above-floor matches; no discovery alert is sent; the dashboard shows one actionable profile/preferences suggestion.
7. **Outcome learning:** ATS marks hire; placement outcome is recorded and feeds analytics; discovery alerts for that candidate pause; aggregate dashboard shows placements per 100 active seekers.

### C. Copy examples

- **High-confidence match (batched):**
  “Two new roles fit your CV and preferences. Top pick: Operations Supervisor at Acme Logistics — 3 of 4 core requirements matched; missing: fleet scheduling. Review and prepare your application.”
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
