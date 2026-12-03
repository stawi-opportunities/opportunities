# WhatsApp assistant for Stawi CV — design

Date: 2026-12-03. Owner request: "Incorporate WhatsApp messaging so we can send out
messages and at the same time our end users can interact with our system just via
WhatsApp, for example post a job or start a search for jobs." The owner was away; every
decision below is the builder's call and is marked so the owner can overturn it.

## Intent

Most Stawi CV users are East African job seekers and small employers / households, many
on cheap phones with patchy data, writing English or Swahili. WhatsApp is the app they
already have open. The assistant lets them search jobs, see their matches, turn alerts
on or off and start a job post without opening the site, and lets Stawi CV reach them
with match alerts on WhatsApp.

Success: a seeker who never installed anything finds a job near them by typing two
words; a household posts a job from WhatsApp; seekers who asked for WhatsApp alerts get
them, at sensible hours, and `STOP` always works.

### Goals

- Two-way WhatsApp on the existing Meta Cloud API integration in service-notification.
- A stateful EN/SW conversation in opportunities: Search jobs, My matches, Post a job,
  Alerts on/off, Help.
- Match alerts on WhatsApp for seekers with `comm_whatsapp` on, via Meta-approved
  templates, respecting quiet hours, opt-out and the free tier.
- Everything off by default until the owner provides Meta credentials.

### Non-goals

- No new messaging provider (Meta Cloud API only), no SMS conversation (the ATS SMS post
  intake stays as is).
- No account creation from WhatsApp, no payments, no CV upload over WhatsApp.
- No contact numbers ever shown (owner decision for free posts: seekers apply in the
  site, posters manage applicants in Hire).
- No free-text AI chat: a small, predictable menu that works on any phone.

### Anti-goals (failure even if it "works")

- Showing a free-tier user more than the site would (paywall bypass).
- Messaging someone who said STOP, or at night.
- A spoofed or replayed webhook creating posts or changing settings.
- Phone numbers or message text in logs.
- Double replies when Meta or NATS redeliver.

## Constraints found in the code

- service-notification stores a notification's source and recipient as profile-service
  references (profile id, contact id); `ContactLink.Detail` is not stored. The WhatsApp
  (and Africa's Talking) webhooks sent only `Source.Detail`, so inbound messages reached
  consumers with no sender at all, and a send addressed to a bare number fails routing
  ("recipient contact id is empty"). Owner direction (2026-12-03): services address
  people by profile-service contact id, never by raw numbers in their own storage or
  logs; it is the integration's job to create the contact (and a profile) when a number
  is new. Fix: the integrations resolve the sender's number to a contact and profile
  and forward those ids.
- The deploy manifest of the WhatsApp integration (antinvestor/deployments) set
  `QUEUE_NOTIFICATION_AFRICASTALKING_DEQUEUE_URI`; the worker reads
  `QUEUE_NOTIFICATION_WHATSAPP_DEQUEUE_URI`, so it subscribed to its in-memory default
  and the send queue never drained. Fixed there; the Stawi k3s platform
  (stawi-org/deployment.manifests, feat/platform) has no WhatsApp integration yet and
  gets one, off.
- Profile has no API to set a contact's communication level, so opt-out lives in
  service-notification, where every send passes.
- Calls on behalf of a user need that user's token (ATS `CreatePost`, `ApplyToJob`); an
  inbound WhatsApp message carries none.
- Another change in flight removes contact numbers from free posts and makes every post
  a job in the poster's personal Hire workspace; the WhatsApp post flow must go through
  the same post APIs and must not touch contact fields.

## Approaches considered

1. **Assistant inside opportunities-matching, consuming the WhatsApp rx queue**
   (chosen). Matching already owns candidate profiles, `comm_whatsapp`, the matches feed
   with the free-tier gate, match alerts, the profile and notification clients and
   Postgres. "My matches" reuses the site's feed code in-process, so the paywall cannot
   drift. Search calls the public search API (synonyms, EN/SW, ranking unchanged).
   Post a job hands a draft to the ATS intake.
2. A new `apps/whatsapp` service. Cleanest boundary, but it would need S2S APIs into
   matching for matches/paywall/preferences that do not exist, plus a new deployment,
   database and identity. More surface, no user benefit.
3. Extending the ATS intake consumer. ATS has no access to matches, preferences or the
   free tier; it would become a second product brain.

## Decisions

### service-notification (wire contract)

- **Senders become profile contacts (owner direction, corrected 2026-12-03).** On every
  inbound message the WhatsApp integration calls profile `CreateContact` with the
  sender's E.164 number — get-or-create of a *standalone* contact, never a profile —
  then `GetByContact(contact id)` to learn whether the contact is already linked to a
  profile. It forwards `source = {contact_id, profile_id}` with `profile_id` only when
  the contact was already linked; no number. The mapping is cached briefly in memory.
  Whether to create or link a profile is the consuming product's decision (owner:
  "We don't need to auto create profiles; these can be decisions at the product
  level"). Nothing verifies the contact: the platform has no rule that an inbound
  message proves possession of a number (verification is only profile's OTP flow).
  The Africa's Talking webhook uses the same helper, which also repairs the SMS post
  intake. The integration's service account already holds `contact_manage` and
  `profile_view` on `service_profile` (service-authentication migration 20260906_05);
  no new grant is needed.
- **Outbound goes to a contact id.** Replies and alerts address
  `recipient = {profile_id, contact_id}` or a profile id; routing and the WhatsApp
  worker resolve the number through profile (unchanged paths).
- **Inbound metadata** (wamid, `reply_payload` of a button/list reply, message type,
  timestamp, profile display name) travels in the notification `payload` (persisted
  today; `extras` are not stored).
- **Interactive messages**: an outbound WhatsApp notification without a template may
  carry `payload.whatsapp_interactive`:
  ```json
  {"type":"button","header":"opt","body":"text","footer":"opt",
   "buttons":[{"id":"menu.search","title":"Search jobs"}]}
  {"type":"list","body":"text","button":"Menu",
   "sections":[{"title":"opt","rows":[{"id":"menu.search","title":"Search jobs","description":"opt"}]}]}
  ```
  Meta limits (≤3 buttons, title ≤20 chars; list ≤10 rows, row title ≤24, description
  ≤72, button ≤20, body ≤1024) are enforced by the worker; an invalid spec is sent as
  plain text (the notification's `data`), never dropped. Every interactive message's
  `data` is a complete text fallback with numbered options.
- **Templates with variables and language**: `template.extra.whatsapp` gains
  `languages` (`{"en":"en","sw":"sw"}`) mapping the notification language to the Meta
  language code; `language` stays as the fixed fallback. Variables are the existing
  ordered `params` / `header_params`.
- **Opt-out, platform-wide.** An inbound WhatsApp or SMS message whose whole text is an
  opt-out keyword (`STOP`, `STOP ALL`, `UNSUBSCRIBE`, `OPT OUT`, `OPTOUT`,
  `ACHA`, `SITISHA`, `KOMESHA`) records an opt-out for (channel, sender contact id);
  `START`, `UNSTOP`, `RESUME`, `ENDELEA`, `REJEA` removes it. The record is global (not
  per partition): a contact that said STOP gets nothing from the platform on that
  channel. (Profile's per-contact `NO_CONTACT` communication level keeps being honoured
  too, but profile has no API to set it, so the channel opt-out lives here.) Routing skips an opted-out channel (a profile-addressed OTP falls back to
  SMS); a send forced to that channel fails with `step=opt_out`, no fallback. The one
  exception is a **reply**: a notification whose `parent_id` is an inbound message from
  the same contact less than 24 hours old (Meta's customer-service window) — so the
  "you are unsubscribed" confirmation and answers to messages the user chooses to send
  still go out. Meta error 131050 (user stopped marketing messages) is permanent, no
  fallback.
- **Delivery statuses**: the existing webhook status path (sent → in process,
  delivered/read → successful, failed → failed with SMS fallback for 131026/131047)
  stays; tests cover it end to end.

### Opportunities assistant (apps/matching, package `service/whatsapp`)

- **Input**: a subscriber on the WhatsApp rx route's queue
  (`WHATSAPP_ASSISTANT_QUEUE_URL`), gated by `WHATSAPP_ASSISTANT_ENABLED` (default
  false). Messages from another partition (`WHATSAPP_ASSISTANT_PARTITION_ID`), outbound
  echoes and messages without a source contact id are dropped. The sender is
  `source.contact_id` / `source.profile_id`; the assistant never sees or stores the
  number.
- **Idempotency**: `whatsapp_inbound_messages` (message id primary key, retained 7
  days). The notification id is derived from the wamid, so Meta and NATS redeliveries
  are skipped. Replies carry deterministic ids (`inbound id` + index): if the process
  dies after sending but before commit, the rerun sends the same ids and
  service-notification stores them once.
- **Session**: `whatsapp_sessions`, keyed by contact id. Holds language, flow, step,
  answers, search cursor, rate window, expires after 30 minutes idle
  (`WHATSAPP_ASSISTANT_SESSION_TTL`). Each message is processed in one transaction
  holding the session row lock, so two messages from the same sender never
  interleave, across replicas.
- **Rate limits / abuse**: 20 messages per 10 minutes and 150 per day per sender
  (configurable); the first message over a limit gets one "slow down" reply, the rest
  are dropped silently. Text over 1,000 characters is cut. Media, stickers and
  locations get the menu. Only text and the ids of our own buttons/lists are acted on.
- **Logs**: contact id, message id, flow, step and outcome only — never the text.
- **Identity**: no `source.profile_id` → an unknown contact. With a profile id the
  sender is a **known user**: the contact (this number) is linked to that profile, and
  only the profile's owner links a number (the site's phone sign-in, which proves it
  with a code, or adding it in their account); the assistant never links or creates
  anything. The profile's `candidate_profiles` row then decides onboarded (status past
  `unverified`). Why not "the contact is verified": profile renders every contact with
  `verified=false` to callers (only the OTP flow knows), and a service account in the
  Stawi CV partition cannot read root-homed profiles, so the link is the only signal
  available; a message from the number proves possession (Meta verifies the number)
  but the platform does not count an inbound message as verification, and neither does
  the assistant. Unknown senders can Search and start Post a job; My matches / Alerts
  give the explicit sign-up path: the site's sign-in link (`<site>/auth/`), where phone
  sign-in sends the OTP to this same number and creates the account only when the user
  completes it (consent first). Known but not onboarded → the onboarding link. A seeker
  who signed up by email and never added this number on the site is unknown here until
  they add it (stated in Help).
- **Language**: English by default; Swahili when the first message is Swahili
  (habari, mambo, jambo, sasa, nataka, kazi, menyu, msaada…) or the user picks it
  (`Lugha` / `Language` / menu item). Kept in the session.
- **Menu**: an interactive list (text fallback 1–5): Search jobs · My matches ·
  Post a job (only when `WHATSAPP_ASSISTANT_POSTS_ENABLED`, set from the same value as
  ATS `POSTS_ENABLED`) · Alerts on/off · Help. `menu`/`menyu`, `hi`, `habari` etc. reset
  to the menu at any step; `0`/`back`/`rudi` go back.
- **Search**: asks the job (free text, e.g. "house help", "dereva") then the town
  ("any"/"popote" for anywhere), calls `GET <api>/api/search?q=&l=&limit=5` (the public
  search: synonyms, EN/SW roles, ranking — unchanged), returns 5 results as
  "title — company, place" + `<site>/jobs/<slug>/` and "Reply MORE for more"; MORE uses
  the API's `cursor_next`. The job page is the short link (no new shortener).
- **My matches**: the site's feed code (`me_opportunities`), factored into a function
  both the HTTP handler and the assistant call, with the same free-tier view: unpaid
  users get exactly their unlocked shortlist plus the locked count and the upgrade
  link; no fit score or direct apply link unless the plan shows them. Not onboarded →
  link to finish onboarding.
- **Post a job**: guided Q&A (job, town, pay, start, details), a summary, then
  "1 Send / 2 Change / 3 Cancel". On Send the assistant hands the draft to the ATS post
  intake (the same queue the SMS intake uses; the draft is published as a labelled
  message with the sender's contact link, so `postintake.Parse` and `HandleInbound`
  run unchanged; the intake resolves the contact's number through profile and replies
  to the contact id): ATS stores the
  draft and replies on WhatsApp with its one-time confirm link. The post is created by
  `CreatePost` when the poster opens the link, signed in with this number — the same
  post API, limits, moderation hold and POSTS_ENABLED as the site. No contact number
  is asked for or sent. (Why not create the post from WhatsApp: `CreatePost` acts for a
  signed-in user, and adding a service-to-service "create for profile" RPC would widen
  the post API while it is being reworked.)
- **Apply**: not over WhatsApp. `ApplyToJob` needs the seeker's token and consent in
  the app; the assistant sends the job link (`?apply=1`) instead.
- **Alerts on/off**: for a known, onboarded profile, sets
  `candidate_profiles.comm_whatsapp` (on also sets `match_alerts`, what the alerts are
  about, and `comm_whatsapp_lang`, the language the alert template is sent in). Turning
  on also explains STOP.
- **STOP/ACHA**: service-notification records the opt-out; the assistant replies with
  the confirmation and how to resume, and turns `comm_whatsapp` off for a known profile.

### Outbound alerts

- Hooked into `alerts.Dispatcher.deliver`, after the free-tier view is computed, so
  WhatsApp inherits the alert delay and paywall exactly. For a candidate with
  `comm_whatsapp` on, the alert is added to `whatsapp_alert_outbox`, one row per
  candidate per local day (dedupe key), counts summed: WhatsApp gets at most one
  "N new job matches" message a day — the alert and digest in one, cheap for users on
  data bundles and for template costs.
- Due time = now, pushed past quiet hours (21:00–07:00 Africa/Nairobi by default,
  `WHATSAPP_ALERTS_QUIET_START/END`, `WHATSAPP_ALERTS_TIMEZONE`). The drain loop re-checks
  `comm_whatsapp`, sends template `template.opportunities.matches.whatsapp` to the
  profile over channel whatsapp (Meta template `stawi_job_matches`, EN + SW, params
  count and dashboard link), backoff on failure. Opt-out is enforced by
  service-notification. Gated by `WHATSAPP_ALERTS_ENABLED` (default false).

### Deploy

- antinvestor/deployments: rename the env to `QUEUE_NOTIFICATION_WHATSAPP_DEQUEUE_URI`.
- stawi-org/deployment.manifests (feat/platform): a `service-notification-whatsapp`
  release at `replicaCount: 0`, its NATS stream/users, the public webhook route
  `https://api.<zone>/notification/whatsapp/receive/notification/{routeID}`, the tx/rx
  route rows documented (not applied), SOPS placeholders documented (not filled), and
  matching/ATS env with every WhatsApp flag false.

## Left to the builder

Exact copy of the EN/SW messages (short, plain, no jargon), metric names, and
test structure. Owner-facing setup is in `docs/ops/whatsapp-owner-checklist.md`.
