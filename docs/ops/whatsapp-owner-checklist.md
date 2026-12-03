# WhatsApp on Stawi CV — owner checklist

Everything for WhatsApp is built and switched **off**. It goes live once the items
below exist. Steps 1–8 happen in Meta's tools and only you (the business owner) can do
them; steps 9–11 are for whoever operates the cluster. Design:
`docs/superpowers/specs/2026-12-03-whatsapp-assistant-design.md`.

What users get once it is on:

- Message the Stawi CV number on WhatsApp (English or Swahili): search jobs, see their
  matches, post a job (free), turn job alerts on/off, help.
- Seekers who turn alerts on get at most one "N new job matches" WhatsApp a day, never
  between 21:00 and 07:00 (Nairobi time). `STOP` / `ACHA` stops all WhatsApp messages
  from the platform; `START` / `ENDELEA` turns them back on.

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

Submit them on the WhatsApp Business Account; they are sent from the "Stawi CV" number. Replies to someone who messaged us in the last 24 hours need no template. Messages we
start (the daily match alert) must use an approved template. Submit this one in
WhatsApp Manager → **Message templates** → **Create template**, once per language,
same name:

| Field | English (`en`) | Swahili (`sw`) |
|---|---|---|
| Name | `stawi_job_matches` | `stawi_job_matches` |
| Category | Utility | Utility |
| Language | English | Swahili |
| Header | none | none |
| Body | `Hi! You have {{1}} new job matches on Stawi CV.` | `Habari! Una kazi mpya {{1}} zinazokufaa kwenye Stawi CV.` |
| Body sample for {{1}} | `3` | `3` |
| Footer | `Reply STOP to stop these messages` | `Jibu ACHA kusitisha ujumbe huu` |
| Button | Visit website — text `See my matches`, static URL `https://stawicv.com/dashboard/#matches` | Visit website — text `Ona kazi zangu`, static URL `https://stawicv.com/dashboard/#matches` |

And the sign-in code template, on the same account (sent from the "Stawi" number). There is no
SMS provider, so without it a phone sign-in code only arrives for someone who messaged us in
the last 24 hours:

| Field | Value |
|---|---|
| Name | `stawi_login_code` |
| Category | Authentication |
| Languages | English (`en`) and Swahili (`sw`) |
| Body | Meta's fixed authentication text ("{{1}} is your verification code."), with the security recommendation on |
| Code expiry | 10 minutes |
| Button | Copy code |

The operator then attaches it to the platform's contact verification template (service-notification README,
"Sign-in codes"). A phone number that is not on WhatsApp cannot get a code at all: that person signs in with email.

Notes:

- `{{1}}` is filled with the number of new matches; nothing else is a variable.
- The user asked for these alerts (they turned them on), which is why *Utility* is the
  right category. If Meta re-categorises it as *Marketing*, accept: it still works, it
  costs more per message, and users who block marketing messages will not get it
  (we treat that as "stopped").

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
   opportunities (PR stawi-opportunities/opportunities#336), and bump the
   `service-notification`, `service-notification-whatsapp`, matching and ATS image tags.
2. Secrets: done (step 9).
3. Remove the 0-replicas post-renderer patch on `service-notification-whatsapp`; check
   `/readyz`.
4. Matching: `WHATSAPP_ASSISTANT_ENABLED=true` (creates the inbound stream's consumer).
5. `WHATSAPP_ENABLED=true` in `envs/prod/vars.env`, then
   `flux reconcile kustomization prod-communications-bootstrap --with-source`: the Job
   writes the WhatsApp routes. From this moment phone contacts are reached on WhatsApp
   (there is no SMS provider; a number not on WhatsApp gets nothing and must use email).
6. Save the webhook in Meta (step 7) — Meta calls our verify URL.
7. If free posting is on (`POSTS_ENABLED=true` on ATS): `POSTS_INTAKE_ENABLED=true` and
   `POSTS_INTAKE_PARTITION_ID=d7gi6lkpf2t67dlsqreg` on ATS, and
   `WHATSAPP_ASSISTANT_POSTS_ENABLED=true` on matching.
8. After the template is **Approved** in both languages: `WHATSAPP_ALERTS_ENABLED=true`
   on matching.

## 11. Smoke test (operator + owner)

From a phone with WhatsApp:

1. Send `hi` → the menu arrives (a list with "Search jobs" …).
2. Search: `1` → `house help` → `Nairobi` → results with links; `more` → next page.
3. Send `habari` → Swahili menu.
4. On a phone number that signed in to stawicv.com: My matches shows your matches.
5. Alerts → Turn on; the next day after a new match you get one alert (not at night).
6. `STOP` → confirmation; no alert arrives after; `START` turns it back on.
7. Post a job (if posting is on): answer the questions, Send → a link arrives; open it,
   sign in with the same number, publish.

## Turning it off

Set `WHATSAPP_ENABLED=false` and reconcile the communications bootstrap (the routes are
removed; phone contacts then have no channel), set `WHATSAPP_ALERTS_ENABLED=false` and
`WHATSAPP_ASSISTANT_ENABLED=false` on matching, then put the 0-replicas patch back on
the integration. Messages people send meanwhile are kept in the queue
for a while; nothing is lost on the user side except replies.

## Costs and limits to know

- Meta charges per message for templates we start (alerts); replies to users inside 24
  hours are free for service conversations. One alert a day per opted-in seeker caps
  the cost.
- New numbers start at a messaging limit (about 250 business-initiated conversations a
  day) that rises with good quality ratings. Keep the alert opt-in only.
- Each user can send 20 messages per 10 minutes and 150 a day to the assistant; beyond
  that they get one "slow down" reply.
