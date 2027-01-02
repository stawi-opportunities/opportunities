# WhatsApp on Stawi CV — owner checklist

Everything for WhatsApp is built and switched **off**. It goes live once the items
below exist. Steps 1–8 happen in Meta's tools and only you (the business owner) can do
them; steps 9–11 are for whoever operates the cluster. Design:
`docs/superpowers/specs/2026-12-03-whatsapp-assistant-design.md`.

What users get once it is on:

- Message the Stawi CV number on WhatsApp (English or Swahili): search jobs, see their
  matches, post a job (free), turn job alerts on/off, help.
- Match alerts are the normal ones (the site's match alerts setting, same timing and
  free-tier delay); the assistant's "Job alerts" turns that same setting on or off. The
  matching service addresses the seeker's profile and names no channel:
  service-notification picks it from the contact. A seeker reached by phone gets the alert
  on WhatsApp as the approved template `stawi_job_matches` ("new job matches (N)"); one
  reached by email gets the email. `STOP` / `ACHA` stops all WhatsApp messages from the
  platform to that number (service-notification's opt-out; their match alert setting is
  unchanged, so they still get alerts on another contact, e.g. email); `START` / `ENDELEA`
  turns WhatsApp back on.

## Code readiness vs operator blockers (P1-09, 2026-01-02)

The WhatsApp and Swahili-assistant code is built and tested, and stays **off by
default**. P1-09 shipped the first Swahili UI strings and language switch
independently. No production WhatsApp/Meta flag was turned on and no safety gate
was removed; the steps below remain the go-live gate.

Ready in code (default off, nothing switched on):

- **Swahili assistant:** `pkg/whatsappbot` detects Swahili from the first message
  (`habari`, `mambo`, `jambo`, `kazi`, …) or the `Lugha` / `Language` menu item,
  keeps the language on the session, and has Swahili copy for the menu, job
  search, matches, post-a-job, alerts, help, `ACHA`/`STOP` and
  `ENDELEA`/`START`. It is a deterministic menu, not an LLM chat; there is no
  model prompt to configure. Covered by `go test ./pkg/whatsappbot`.
- **Assistant flags:** `WHATSAPP_ASSISTANT_ENABLED=false` and
  `WHATSAPP_ASSISTANT_POSTS_ENABLED=false` by default. `setupWhatsApp` leaves the
  assistant off with a warning if its queue URL, search API URL, notification
  client or database are missing.
- **Channels and templates:** `WHATSAPP_ENABLED`, `NOTIFY_WHATSAPP_LIVE`,
  `AUTH_PHONE_LOGIN_ENABLED`, `POSTS_INTAKE_ENABLED` and every
  `WHATSAPP_TEMPLATE_*` stay off/empty in code unless an operator sets them;
  P1-09 changed none of them.
- **Swahili UI:** `ui/app/src/i18n` supports `en` and `sw` with English fallback.
  The UI language selector is in Settings → Payments & language, persists in the
  browser (`stawi-lang`), and works with WhatsApp off.

Still operator-only before go-live:

1. **Meta Business verification** (section 1) — only the business owner can
   complete it; without it only test recipients can be messaged.
2. **Meta app, WhatsApp Business Account and payment method** (section 2).
3. **Real phone numbers and ids** (section 3) — a real `Stawi CV` number,
   display name, two-step PIN and the ids used in deployment (current ids are
   Meta test numbers).
4. **Credentials** (sections 4, 5, 6, 9) — permanent system-user access token,
   app secret, verify token and the `whatsapp-meta` Secret in the deployment
   repo. Never paste secrets into chat or tickets.
5. **Webhook** (section 7) — set the callback URL and verify token in Meta, then
   subscribe to `messages` after the integration runs.
6. **Meta template approval** (section 8) — approve `stawi_login_code`,
   `stawi_new_applicant` and `stawi_job_matches` in English before turning on
   routes (section 10.5); approve later templates before setting their
   `WHATSAPP_TEMPLATE_*` variables. Templates stay English (`en`) only for now;
   the assistant's free-form Swahili replies inside the 24-hour window need no
   template.
7. **Deployment switches and smoke test** (sections 10–11) — release the bumped
   images, remove the 0-replicas patch, set `WHATSAPP_ASSISTANT_ENABLED=true` on
   matching, set `WHATSAPP_ENABLED=true` and its matching/ATS/auth companions
   only after approval and routes are ready, save the Meta webhook, and run the
   smoke test including `habari` → Swahili menu. Keep all flags off until then.

## 1. Meta Business verification

1. Go to <https://business.facebook.com> → **Settings** → **Business info**. Make sure
   the legal name and address match your registration documents.
2. **Security Center** → **Start verification**. Upload the business registration
   certificate (and KRA PIN certificate if asked), and verify a domain you control
   (`stawicv.com` or `stawi.org`: Business Settings → Brand safety → Domains → add, then
   the DNS TXT record Meta shows).
3. Wait for "Verified" (usually 1–5 working days). Without it you can only message a
   few test numbers.

## 2. Meta app and WhatsApp Business Account (WABA)

1. <https://developers.facebook.com> → **My Apps** → **Create app** → type **Business**,
   name e.g. `Stawi CV WhatsApp`, owned by the verified business.
2. In the app, **Add product** → **WhatsApp** → **Set up**. Choose (or create) the
   WhatsApp Business Account `Stawi CV`.
3. In the WABA (Business Settings → Accounts → WhatsApp accounts → `Stawi CV`) add a
   **payment method** (needed for template messages).

## 3. Phone numbers

The app has two numbers in the same WhatsApp Business Account: **"Stawi"** (sign-in codes for
the whole platform; its id is `WHATSAPP_PHONE_NUMBER_ID` in the Secret) and **"Stawi CV"**
(this assistant, matches and alerts; its id goes in `WHATSAPP_PHONE_NUMBER_ID_STAWICV` in the
deployment repo's `envs/prod/vars.env` — not secret). For each number:

Current ids (2026-12-03): "Stawi" `1627852739093194` (the Secret's `WHATSAPP_PHONE_NUMBER_ID`),
"Stawi CV" `1130988706368809`. Both may be Meta test numbers for now (Stawi CV is Meta's
+1 555 test number, which only messages the few test recipients you add in API Setup). For
launch, add real Kenyan numbers to the same WhatsApp Business Account and change only the
ids (vars.env for Stawi CV, the Secret for Stawi); nothing else changes. After a deploy, the
integration's start log line `WhatsApp numbers configured` shows the ids in use, so you can
check the Secret's number without decrypting it.

1. Use a number that is **not** registered on any WhatsApp or WhatsApp Business app (or
   delete that account first). A Kenyan mobile number is best for local trust.
2. App → WhatsApp → **API Setup** → **Add phone number**. Display name: `Stawi CV`
   (Meta approves the display name; it must match your brand). Category: *Professional
   services* / *Employment*. Verify by SMS or voice code.
3. Set a **two-step verification PIN** for the number and keep it with the other secrets.
4. Copy the **Phone number ID** (API Setup page, under the number) and the
   **WhatsApp Business Account ID**.

## 4. Permanent access token (system user)

1. Business Settings → **Users** → **System users** → **Add** → name `stawi-whatsapp`,
   role **Admin**.
2. **Assign assets**: the app (`Stawi CV WhatsApp`, full control) and the WABA
   (`Stawi CV`, full control).
3. **Generate new token** → app `Stawi CV WhatsApp` → expiry **Never** → permissions
   `whatsapp_business_messaging` and `whatsapp_business_management` → Generate. Copy
   it once; this is the **access token**. (Temporary 24-hour tokens from the API Setup
   page must not be used.)

## 5. App secret

App → **App settings** → **Basic** → **App secret** → Show. Copy it. It signs every
webhook call (`X-Hub-Signature-256`); messages without a valid signature are refused.

## 6. Verify token

Make up a long random string (e.g. `openssl rand -hex 32`). You paste the same value in
Meta (step 7) and in our secret (step 9).

## 7. Webhook (one for both numbers)

App → WhatsApp → **Configuration** → **Webhook** → Edit. Meta sends both numbers' messages
and delivery statuses to this one URL; we route each message by the number it was sent to.

- **Callback URL**:
  `https://api.stawi.org/notification/whatsapp/receive/notification/route-whatsapp-rx-d7gi6lkpf2t67dlsqreg`
- **Verify token**: `WHATSAPP_VERIFY_TOKEN` from the Secret (step 9 shows how to read it).
- Click **Verify and save** only after the integration runs (step 10).
- **Webhook fields** → subscribe to **messages**.

Messages people send to the "Stawi" number are not answered (it only sends codes).

## 8. Message templates (submit for approval)

Replies to someone who wrote to us in the last 24 hours need no template. Everything we send
first — sign-in codes, new-applicant notices, match alerts, job post reminders — must be an approved template.
There is no SMS to fall back to: a message WhatsApp cannot deliver goes to the person's email
address if their profile has one, and is otherwise recorded as undeliverable. Submit 8.1 to 8.5
before launch and 8.6 onwards when you are ready, in WhatsApp Manager → **Message
templates** → **Create template** (or by API with the system-user token after merge), each in
**English (`en`) only**. Do not add a Swahili (`sw`) version: the templates are English only
for now, and the services always request the `en` template, Swahili-speaking contacts
included. Variable samples are given in brackets. (Replies inside the 24-hour window, such as
the assistant's Swahili answers, are free-form messages and need no template.)

### 8.1 `stawi_login_code` — sign-in code (from the "Stawi" number)

| Field | Value |
|---|---|
| Category | **Authentication** |
| Code delivery | **Copy code** button |
| Language | English (`en`) |
| Body | Meta's fixed authentication text: "*{{1}} is your verification code.*" (Meta writes it; you only pick the language) |
| Add security recommendation | On ("For your security, do not share this code.") |
| Code expiration | 10 minutes |
| Sample for {{1}} | `482913` |
| Button text | "Copy code" |

We send the code both as `{{1}}` and as the copy-code button value; the service already
does this (service-notification seeds it on the contact verification template).

### 8.2 `stawi_new_applicant` — someone applied to a free job post (from the "Stawi CV" number)

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Someone applied for {{1}} on Stawi CV. Open your applicants to see their profile and reply.` |
| Sample for {{1}} | `House help` |
| Footer | `Never ask an applicant for money.` |
| Button | Visit website — `See applicants`, static URL `https://stawicv.com/ats/` |

### 8.3 `stawi_job_matches` — job match alert (from the "Stawi CV" number)

The match alert templates (`template.opportunities.matches.ready`, `.free`, `.digest`) name
this template in their `extra.whatsapp`, with the alert's match count as `{{1}}`; the matching
setup Job writes them to service-notification. A match alert to a phone contact is sent as
this template, so it must be approved before WhatsApp routes are switched on (step 10.5).

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Hi! You have new job matches on Stawi CV ({{1}}).` |
| Sample for {{1}} | `3` |
| Footer | `Reply STOP to stop these messages` |
| Button | Visit website — `See my matches`, static URL `https://stawicv.com/dashboard/#matches` |

### 8.4 `stawi_post_expiring` — a job post ends soon (from the "Stawi CV" number)

The expiry reminder (`template.opportunities.post.expiring`, sent 48 hours before a post
comes down) names this template in its `extra.whatsapp`, with the post's job title as `{{1}}`;
the ATS writes it to service-notification at boot when paid posting is configured. A poster
reached by phone gets it as this template. Submit it before paid posts are switched on.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your job post {{1}} on Stawi CV ends in 2 days. Add days to keep it up; your applicants stay in your list.` |
| Sample for {{1}} | `House help` |
| Footer | `Never ask an applicant for money.` |
| Button | Visit website — `Add days`, static URL `https://stawicv.com/post-job/#mine` |

Notes:

- Names, the `en` language and the order of `{{1}}` must match exactly: the services send
  these names in `en` with these parameters.
- The utility templates are about things the user asked for (their post, their alerts).
  If Meta re-categorises one as *Marketing*, accept: it still works, costs more, and users who
  block marketing messages will not get it.
- Until `stawi_login_code` is approved, phone users get sign-in codes only if they messaged us
  in the last 24 hours; switch WhatsApp on only after it is approved.

### 8.5 `stawi_free_match` — free teaser (from the "Stawi CV" number)

Until this is approved the free teaser (`template.opportunities.matches.free`) goes out on
WhatsApp as `stawi_job_matches` (8.3) with `{{1}}` = 1. Once Meta approves it, set
`WHATSAPP_TEMPLATE_FREE_TEASER=stawi_free_match` on matching and re-run the matching setup Job:
the teaser then names this template with the job title, the count of more strong matches and the
local Starter price as `{{1}}`..`{{3}}`.

| Field | English (`en`) |
|---|---|
| Category | Utility (accept Marketing if Meta re-categorises it) |
| Header | none |
| Body | `A strong match for you on Stawi CV: {{1}}. Subscribers got it 2 days ago. You have {{2}} more strong matches waiting. Subscribe to get your best matches the moment they appear, with the fit score and the apply link, for {{3}} a month.` |
| Sample for {{1}} | `Registered Nurse` |
| Sample for {{2}} | `4` |
| Sample for {{3}} | `KES 1,429` |
| Footer | `Reply STOP to stop these messages` |
| Button | Visit website — `Subscribe`, static URL `https://stawicv.com/dashboard/?renew=starter#billing` |

"2 days" is the free-tier alert delay (`ui/data/free_tier.json` `alertDelayHours` 48); if that
changes, submit a new version of this template.

### 8.6 onwards — account, CV, application and job post notices (from the "Stawi CV" number)

These templates carry the notices a seeker gets about their account, CV and applications.
Each one is **off until you switch it on**: once Meta approves a template, set its variable
below on matching (`envs/prod` for the matching app, the same place as
`WHATSAPP_TEMPLATE_FREE_TEASER`) and re-run the matching setup Job. Until then the notice still
goes out: to a seeker with an email address by email; to a phone-only seeker on WhatsApp as
plain text, which Meta only delivers within 24 hours of their last message to us (outside it
service-notification sends it by email if the profile has one, and otherwise records the
message as undeliverable). Submit them in English (`en`) only, with the names and `{{n}}`
order exactly as below. The services fill every parameter, with a fallback such as "Starter",
"soon", "An employer" or "your area" when the data is missing; only an ATS report without a
score, an interview without a booked time and a renewal without a checkout reference skip the
template, and those go by email.

| Template | Set on matching once approved |
|---|---|
| `stawi_renewal_due` | `WHATSAPP_TEMPLATE_RENEWAL_DUE=stawi_renewal_due` |
| `stawi_pass_ending` | `WHATSAPP_TEMPLATE_PASS_ENDING=stawi_pass_ending` |
| `stawi_pass_ended` | `WHATSAPP_TEMPLATE_PASS_ENDED=stawi_pass_ended` |
| `stawi_ats_report` | `WHATSAPP_TEMPLATE_ATS_REPORT=stawi_ats_report` |
| `stawi_cv_update` | `WHATSAPP_TEMPLATE_CV_UPDATE=stawi_cv_update` |
| `stawi_interview_invite` | `WHATSAPP_TEMPLATE_INTERVIEW_INVITE=stawi_interview_invite` |
| `stawi_interview_booked` | `WHATSAPP_TEMPLATE_INTERVIEW_BOOKED=stawi_interview_booked` |
| `stawi_application_update` | `WHATSAPP_TEMPLATE_APPLICATION_UPDATE=stawi_application_update` |
| `stawi_new_jobs` | `WHATSAPP_TEMPLATE_NEW_JOBS=stawi_new_jobs` (used only while `WEEKLY_JOBS_DIGEST_ENABLED=true`) |
| `stawi_post_live` | `WHATSAPP_TEMPLATE_POST_LIVE=stawi_post_live` |
| `stawi_post_not_approved` | `WHATSAPP_TEMPLATE_POST_NOT_APPROVED=stawi_post_not_approved` |

#### 8.6 `stawi_renewal_due` — a monthly renewal could not be charged

Sent as `template.opportunities.renewal.due` when a subscription's renewal is due and no saved
payment method could pay it.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your Stawi CV {{1}} plan renews on {{2}}, and we could not take the payment automatically. Pay now to keep your matches and apply details.` |
| Sample for {{1}} | `Starter` |
| Sample for {{2}} | `29 December 2026` |
| Footer | none |
| Button | Visit website — `Pay now`, **dynamic** URL `https://pay.stawi.org/c/{{1}}`, sample `sess_d7gi6lkpf2t67dlsqre0` (the checkout reference) |

#### 8.7 `stawi_pass_ending` — a one-month pass ends in 3 days

Sent as `template.opportunities.pass.ending_soon`.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your Stawi CV {{1}} pass ends on {{2}}. Passes do not renew on their own and you will not be charged. Buy another month to keep your matches and apply details.` |
| Sample for {{1}} | `Starter` |
| Sample for {{2}} | `29 December 2026` |
| Footer | none |
| Button | Visit website — `Buy another month`, static URL `https://stawicv.com/dashboard/#billing` |

#### 8.8 `stawi_pass_ended` — a pass has ended

Sent as `template.opportunities.pass.ended`.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your Stawi CV {{1}} pass ended on {{2}} and your account is back on the free plan. Buy another month to get your full matches and apply details back.` |
| Sample for {{1}} | `Starter` |
| Sample for {{2}} | `29 December 2026` |
| Footer | none |
| Button | Visit website — `Buy another month`, static URL `https://stawicv.com/dashboard/#billing` |

#### 8.9 `stawi_ats_report` — the paid ATS report is ready

Sent as `template.opportunities.cv.ats_report`. A report without a score is sent by email only.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your Stawi CV ATS report is ready. Your CV scored {{1}} out of 100. Open it to see what to improve.` |
| Sample for {{1}} | `72` |
| Footer | none |
| Button | Visit website — `Open my report`, static URL `https://stawicv.com/dashboard/#cv` |

#### 8.10 `stawi_cv_update` — the CV has not been updated for a long time

Sent as `template.opportunities.cv.stale_nudge`, at most once every 30 days per seeker.

| Field | English (`en`) |
|---|---|
| Category | Utility (accept Marketing if Meta re-categorises it) |
| Header | none |
| Body | `Your CV on Stawi CV was last updated about {{1}} days ago. An up-to-date CV gets you stronger job matches.` |
| Sample for {{1}} | `75` |
| Footer | none |
| Button | Visit website — `Update my CV`, static URL `https://stawicv.com/dashboard/#preferences` |

#### 8.11 `stawi_interview_invite` — an employer wants to interview the seeker

Sent as `template.opportunities.ats.interview.proposed`.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `{{1}} would like to interview you for {{2}}. Choose a time that suits you.` |
| Sample for {{1}} | `Mama Oliech Restaurant` |
| Sample for {{2}} | `Cook` |
| Footer | `Never pay an employer to get a job.` |
| Button | Visit website — `Choose a time`, static URL `https://stawicv.com/ats/interviews/` |

#### 8.12 `stawi_interview_booked` — an interview is booked

Sent as `template.opportunities.ats.interview.scheduled`. `{{2}}` is the time in the seeker's
zone (their country's, from the job's location), e.g. `Mon 15 Dec 2026, 10:00 EAT`.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your interview for {{1}} is booked for {{2}}.` |
| Sample for {{1}} | `Cook` |
| Sample for {{2}} | `Mon 15 Dec 2026, 10:00 EAT` |
| Footer | none |
| Button | Visit website — `See details`, static URL `https://stawicv.com/ats/interviews/` |

#### 8.13 `stawi_application_update` — an application changed

Sent as `template.opportunities.ats.application.updated` (received, not taken forward, hired).

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `There is an update on your application for {{1}} at {{2}}. Open your applications on Stawi CV to see it.` |
| Sample for {{1}} | `Watchman` |
| Sample for {{2}} | `Acme Security` |
| Footer | none |
| Button | Visit website — `My applications`, static URL `https://stawicv.com/dashboard/#applications` |

#### 8.14 `stawi_new_jobs` — weekly new jobs (free seekers)

Sent as `template.opportunities.weekly_jobs.digest`, only while the weekly digest is switched on
(`WEEKLY_JOBS_DIGEST_ENABLED=true` on matching).

| Field | English (`en`) |
|---|---|
| Category | Marketing (Meta will treat a weekly digest as marketing) |
| Header | none |
| Body | `{{1}} new jobs this week in {{2}} on Stawi CV. See which ones fit your CV.` |
| Sample for {{1}} | `12` |
| Sample for {{2}} | `Kenya` |
| Footer | `Reply STOP to stop these messages` |
| Button | Visit website — `See jobs`, static URL `https://stawicv.com/dashboard/` |

#### 8.15 `stawi_post_live` — a held job post was approved

Sent as `template.opportunities.post.review.released` to the poster when a moderator releases a
held free post. A post without a title goes by email.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your job post {{1}} is now live on Stawi CV. Applicants can find and apply to it.` |
| Sample for {{1}} | `House help` |
| Footer | `Never ask an applicant for money.` |
| Button | Visit website — `My posts`, static URL `https://stawicv.com/post-job/#mine` |

#### 8.16 `stawi_post_not_approved` — a held job post was rejected

Sent as `template.opportunities.post.review.rejected`. `{{2}}` is the moderator's public reason,
or "it does not meet our posting rules" when there is none.

| Field | English (`en`) |
|---|---|
| Category | Utility |
| Header | none |
| Body | `Your job post {{1}} was not approved: {{2}}. You can edit it and post again.` |
| Sample for {{1}} | `House help` |
| Sample for {{2}} | `it asks applicants for a fee` |
| Footer | none |
| Button | Visit website — `My posts`, static URL `https://stawicv.com/post-job/#mine` |

## 9. Secrets (done 2026-12-03)

All WhatsApp credentials live in one SOPS Secret, `whatsapp-meta` in `prod-communications`
(`envs/prod/secrets/whatsapp-meta.sops.yaml` in `stawi-org/deployment.manifests`), created by the
owner: `WHATSAPP_APP_SECRET` (step 5), `WHATSAPP_VERIFY_TOKEN` (step 6),
`WHATSAPP_ACCESS_TOKEN` (step 4), `WHATSAPP_PHONE_NUMBER_ID` (step 3),
`WHATSAPP_BUSINESS_ACCOUNT_ID` and `META_BUSINESS_ID` (`1847239899731703`). The integration
reads them from the Secret; nothing is copied into the settings service and nobody pastes the
token anywhere. Do not paste secrets into chat or tickets.

To read the verify token back for step 7 (after Flux has applied the Secret), on a machine with
cluster access; it prints only on your terminal:

```sh
kubectl -n prod-communications get secret whatsapp-meta -o jsonpath='{.data.WHATSAPP_VERIFY_TOKEN}' | base64 -d; echo
```

## 10. Turn it on (operator)

In this order (each is a commit in the deployment repo unless noted):

1. Release service-notification (PR antinvestor/service-notification#837) and
   opportunities (PR stawi-opportunities/opportunities#336 and the follow-up that sends
   match alerts by contact), and bump the `service-notification`,
   `service-notification-whatsapp`, matching and ATS image tags. The matching setup Job
   saves the match alert templates with their `extra.whatsapp` (step 8.3).
2. Secrets: done (step 9).
3. Remove the 0-replicas post-renderer patch on `service-notification-whatsapp`; check
   `/readyz`.
4. Matching: `WHATSAPP_ASSISTANT_ENABLED=true` (creates the inbound stream's consumer).
5. Only once `stawi_login_code`, `stawi_new_applicant` and `stawi_job_matches` are
   **Approved** in English (step 8): match alerts and new-applicant notices to
   phone contacts start going out on WhatsApp as soon as the routes exist.
   `WHATSAPP_ENABLED=true` in `envs/prod/vars.env`, then
   `flux reconcile kustomization prod-communications-bootstrap --with-source`: the Job
   writes the WhatsApp routes. From this moment phone contacts are reached on WhatsApp
   (there is no SMS provider; a number not on WhatsApp gets nothing and must use email).
   The same switch must feed `NOTIFY_WHATSAPP_LIVE` on matching (alerts route to WhatsApp
   and Settings shows the WhatsApp toggle) and `AUTH_PHONE_LOGIN_ENABLED` on
   service-authentication (phone sign-in); while they are `false` alerts go to email and
   both screens say phone messages are coming soon.
6. Save the webhook in Meta (step 7) — Meta calls our verify URL.
7. If free posting is on (`POSTS_ENABLED=true` on ATS): `POSTS_INTAKE_ENABLED=true` and
   `POSTS_INTAKE_PARTITION_ID=d7gi6lkpf2t67dlsqreg` on ATS, and
   `WHATSAPP_ASSISTANT_POSTS_ENABLED=true` on matching.

## 11. Smoke test (operator + owner)

From a phone with WhatsApp:

1. Send `hi` → the menu arrives (a list with "Search jobs" …).
2. Search: `1` → `house help` → `Nairobi` → results with links; `more` → next page.
3. Send `habari` → Swahili menu.
4. On a phone number that signed in to stawicv.com: My matches shows your matches.
5. Alerts → Turn on (a seeker whose sign-in contact is this phone); after a new match the
   alert arrives on WhatsApp as `stawi_job_matches`, when the normal match alert is due.
6. `STOP` → confirmation; no WhatsApp alert arrives after; `START` turns WhatsApp back on.
7. Post a job (if posting is on): answer the questions, Send → a link arrives; open it,
   sign in with the same number, publish.

## Turning it off

Set `WHATSAPP_ENABLED=false` and reconcile the communications bootstrap (the routes are
removed; phone contacts then have no channel; `NOTIFY_WHATSAPP_LIVE` and
`AUTH_PHONE_LOGIN_ENABLED` follow it, so alerts go to email and phone sign-in says coming
soon), set `WHATSAPP_ASSISTANT_ENABLED=false` on
matching, then put the 0-replicas patch back on
the integration. Messages people send meanwhile are kept in the queue
for a while; nothing is lost on the user side except replies.

## Costs and limits to know

- Meta charges per message for templates we start (alerts); replies to users inside 24
  hours are free for service conversations. Match alerts follow the normal match alert
  cadence (on for subscribers unless turned off, free-tier delay), so that cadence sets
  the cost; there is no separate WhatsApp daily cap.
- New numbers start at a messaging limit (about 250 business-initiated conversations a
  day) that rises with good quality ratings. Alerts go only to subscribers with match
  alerts on (the default; they can turn them off) and, as the delayed teaser, to free seekers.
- Each user can send 20 messages per 10 minutes and 150 a day to the assistant; beyond
  that they get one "slow down" reply.
