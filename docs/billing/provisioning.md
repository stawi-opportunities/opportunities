# Billing provisioning

Opportunities collects every payment on the **hosted checkout page**
(`pay.stawi.org`, service-payment checkout). The page picks the payment method
and provider; matching names none. There is no geo-routing and no direct
prompt fallback. Subscription entitlement is flipped free→paid on
`candidate_profiles` after payment confirms.

New checkouts carry `route: "CHECKOUT"`. Older stored checkouts may still say
`"FLUTTERWAVE"`; that label is read, never written (Flutterwave and Stripe are
retired platform-wide).

## Required steps (happy path)

```
1. SPA  POST /matching/billing/checkout  { plan_id, email? }
2. matching
     • validate plan (starter|pro|managed)
     • CheckoutService session (order_ref = chk_…, methods = [card])
     • persist candidate_checkouts (pending)
     • return { status: redirect, redirect_url: https://pay.stawi.org/c/…, prompt_id: chk_… }
3. SPA  window.location → hosted checkout page
4. User pays on the hosted checkout page
5. Checkout redirects →
     /dashboard/?billing=success&prompt_id=chk_…
6. Activation (any one is enough; all are idempotent)
     • POST /billing/webhook  (HMAC)
     • GET  /billing/checkout/status  (inline Activate on paid)
     • POST /_admin/billing/reconcile  (Trustage sweep)
7. SPA celebrates + refreshes subscription → dashboard active
```

Without `CHECKOUT_SERVICE_URI` checkout is refused (`status: failed`).

### Recovery only (not the happy path)

| Case | Behaviour |
|------|-----------|
| Pay failed | `?billing=failed` + Retry (new checkout) |
| Webhook delayed on return | Poller uses `prompt_id` from success URL and status endpoint until paid |

## Matching env

```yaml
BILLING_SERVICE_URI: http://service-payment.finance.svc:80
CHECKOUT_SERVICE_URI: http://service-payment-checkout.finance.svc:80
CHECKOUT_INTERNAL_TOKEN: <vault>   # same value as checkout's CHECKOUT_INTERNAL_TOKEN
CHECKOUT_PUBLIC_BASE_URL: https://pay.stawi.org
BILLING_WEBHOOK_SECRET: <vault>
PUBLIC_SITE_URL: https://stawicv.com
```

Provider credentials (Dodo Payments for cards, pawaPay/Fincra for mobile
money) live on the payment platform, not in matching.

Prices are static and ours: `ui/data/plans.json` is the one price list for the
site, the API and checkout, on both rails. Card is charged in USD through Dodo
at the amount we send (one pay-what-you-want product per mode, configured on
the Dodo integration as `DODO_AMOUNT_PRODUCTS`; see service-payment
docs/provider-subscriptions.md). Nothing here reads Dodo's product catalogue
and no product id is sent from this service.

## Local prices

US dollar prices are the only prices kept. A payer in a country listed in
`ui/data/plans.json` → `mobileMoney.countries` (read from the edge's
`CF-IPCountry` header: Cloudflare sets it and overwrites any client value; the
API is reachable only through the Cloudflare tunnel, deploy repo docs/edge.md)
pays by mobile money the US dollar price × the day's rate, rounded to the
nearest whole unit, while the provider's live capability
(`MOBILE_MONEY_CAPABILITY_URL`) says mobile money collects there and the rate
is usable. Otherwise, and always by card, the charge is in US dollars. Job
posts convert the purchase's US dollar total, not the price of one post.
`mobileMoney.marginPercent` (0) is the one place to add a margin.

### Exchange rates (`pkg/fx`)

One table, `fx_rates` in the matching database, filled once a day by
`definitions/trustage/fx-rates-refresh.json` (`POST
/_admin/billing/rates/refresh`); the setup Job stores the first rates. ats
reads the same table over HTTP (`GET /billing/rates`).

- Source: Frankfurter (api.frankfurter.dev), central bank rates, free for
  commercial use, no key and no attribution. Checked against currency-api
  (CC0). Both are plain GETs that carry no user data.
- A rate is stored only when both sources have it, they are within 5% of each
  other, it moved less than 10% since the last accepted one (or the day
  before showed the same level), and it is at most 7 days old at the source.
  A held rate is logged at error level for the currencies we charge in; the
  last accepted one stays in use.
- A currency's rate older than 72 hours is not used: mobile money in it stops
  and the payer is offered card in US dollars. Nothing is charged from a guess.
- A price sent to a page carries its `rate_id`. Checkout charges the amount of
  that rate while it is current or was replaced less than 24 hours ago;
  otherwise it starts nothing and answers 409 `price_changed` with the new
  price. A local checkout without a `rate_id` opens the pay page, never a
  prompt on the phone.
- Each purchase keeps the rate, its id and time, and the US dollar amount
  (`candidate_checkouts`, and the ats post payments).

### Adding a country

Add it to `mobileMoney.countries` once the provider serves it: our account
collects there (`PAWAPAY_ALLOWED_MARKETS` on the payment service, and the
capability endpoint lists the currency), checkout has a `CHECKOUT_METHODS`
entry for the currency, the operators' maximum per payment covers the largest
purchase, and both rate sources carry the currency. No price is entered.

Ledger rows (`candidate_checkouts.amount_cents`, `currency`) record
what was charged, in hundredths of the currency unit. Receipts and
invoices are service-billing's; the product sends none of its own.

Checkout sessions are opened in the Stawi CV partition (`tenant_id` /
`partition_id` on `POST /internal/v1/sessions`). The deployment's checkout
must offer `mobile_money` for each `mobileMoney` currency and `card` for USD.
A currency's mobile money is offered only while the live capability lists it.

## Monthly seeker subscriptions (service-billing)

With `BILLING_SUBSCRIPTIONS_URI` set, the seeker plans (Starter, Managed) by
card are monthly subscriptions kept in service-billing, which is the source of truth;
`candidate_profiles` mirrors them (`subscription`, `billing_subscription_id`,
`current_period_end`, `cancel_at_period_end`). One-time items (CV ATS report,
job posts) keep the hosted checkout path above. Unset, seeker plans are still
sold as one-month passes. People holding a one-month pass keep it until it
ends; nothing is migrated.

By mobile money a plan is bought one month at a time: each month is a one-off
invoice in service-billing for that day's local amount, and gives the same
access as a card subscription. Nothing renews by itself. `billing-pass-reminders`
tells the buyer 3 days before the end, with the US dollar price and that day's
local amount; the next month can be paid in the last 7 days and is added after
the running one; otherwise access ends at the period end. One payable checkout
at a time covers months and card subscriptions together. Local-currency
subscriptions sold before this keep renewing at their agreed amount from their
own catalog version, which is never changed.

```
setup Job   bootstrap step → billing.SyncCatalogs: one published catalog version
            in USD (catalog_id stawi-cv-seekers; the local ones sold before
            are left as they are) with a plan per seeker plan
            (external_id = plan code, FLAT "subscription_fee" component, tier
            flat_fee = monthly price in that currency); ids recorded in
            billing_plan_bindings (looked up by plan code + currency; a new
            version of a currency only when its price/name changes)
checkout    POST /billing/checkout → CollectionService.StartSubscription on the
            USD binding, paid by card; a local price (mobile money) is one
            month instead: CreateInvoice for the day's amount + CollectPayment
            (profile_id = JWT sub, external_entity_id = candidate id,
            external_entity_type stawi_cv_seeker, methods = card),
            return_url /dashboard/?billing=success) → redirect to page_url;
            candidate_checkouts row keyed by billing's session_ref (kind=subscription)
confirm     status poll / reconciler: session completed → ConfirmPayment(session_ref)
            → GetSubscription (currentPeriodEnd) → candidate paid to that end
lifecycle   queue consumer (BILLING_LIFECYCLE_QUEUE_URI): activated/billed → paid
            (once per invoice, billing_lifecycle_receipts); payment_failed
            (no_saved_instrument) → CollectPayment(invoice) + renewal email with
            the pay link (pass reminder template, pay_url branch), once per
            invoice; the pay session becomes a ledger row (confirmed like the
            first payment, covered by the refund watch); past_due (or
            SUSPENDED) → paused once the paid period has ended, never earlier;
            cancelled → no renewal, plan ends at period end (EXPIRED /
            CANCELLED, any cancel of a paused plan, soft or not, and
            GetSubscription NotFound release a paused plan: free, plan and
            billing link cleared, so a new subscription can start;
            /billing/renew then answers 409 plan_ended. The reconciler
            releases on NotFound only after it persists 24h
            (billing_not_found_since), and releases nothing in a run where
            most of a batch of 5+ reads is NotFound (misconfiguration);
            renew releases at once); refunded (full refund of one
            invoice) → that paid period ends now + CancelSubscription, once
            per invoice
pause       no grace: at current_period_end (with any carried pass days) an
            unrenewed subscription is paused by the period-end sweep
            (subscription='past_due', shown as "paused"): free tier and free
            match caps, plan_id and billing ids kept. GET /me/subscription →
            status "paused", kind "subscription", renews false, paused_since.
            POST /billing/renew → CollectPayment(the outstanding renewal
            invoice, GetSubscription data.lastRenewInvoiceID) → pay page,
            ledger row (kind=subscription) the status poll confirms; already
            paid → restored now; a PIN prompt in flight → 409
            payment_in_progress. On payment billing reactivates for a full
            month from the payment: activated/billed (or the reconciler's
            GetSubscription read) restore the plan at once. POST
            /billing/checkout while paused → 409 plan_paused. Billing charges
            a renewal from period end − 24h, so an on-time renewal is normally
            billed before the sweep; a payment landing after the period end
            shows a brief pause until billed (or the reconciler) restores it.
            That is intended: there is no grace
reconciler  also reads every billing subscriber with GetSubscription (events are
            best-effort) and watches refunds of seeker plan payments for 30 days
            (checkout GET /internal/v1/sessions/{ref}?include=refunds): full →
            a pass ends now (free plan), once; a subscription payment is only
            recorded (the subscription.refunded event ends its period; past
            BILLING_REFUND_EVENT_GRACE without it the reconciler applies it) and
            the refunded subscription's CancelSubscription is retried; partial →
            recorded only
cancel      POST /billing/cancel → CollectionService.CancelSubscription (end of
            period); a one-month pass only turns its reminders off
```

### Refunds: what ends access

Refunds are issued by support under the 14-day money-back policy
(`/refunds/`); cancelling never refunds. Every full refund of a billing
subscription payment (signup, a renewal paid on its hosted page, or a
renewal charged automatically) arrives as billing's
`subscription.refunded` lifecycle event (billing v0.13.5+): invoice_id =
the refunded invoice; data period_start, period_end, refund_state
`full`, refunded_amount, currency. Partial refunds are not published.
The event is the only path that ends a subscription payment's period,
because it knows which period was refunded: a late refund of the signup
after a renewal must not end the renewed period.

The refund watch reads checkout's `?include=refunds` signal on every paid
seeker plan checkout in the ledger (`candidate_checkouts`) for 30 days
after payment (a buffer past the 14-day policy for refunds issued late).
It ends one-month passes itself; on a subscription checkout it only
records `refund_state = full` and leaves the row to the event.

If the event never comes (billing older than v0.13.5, its refund checks
off, a refund billing does not publish, invoices paid before the
upgrade, a lost delivery), the reconciler applies a recorded refund
itself once it has waited `BILLING_REFUND_EVENT_GRACE` (default 52h, two
of billing's daily refund checks plus a margin; measured from
`refund_checked_at`, when the watch recorded it). It reads the
subscription with GetSubscription and takes the refunded period to be the
first monthly period end more than 7 days after the payment, then runs
the event's own path (`ApplySubscriptionRefund`, so a late event is a
no-op) and cancels the subscription. Each fallback logs an error and
counts `billing.refund_events.missed`: a steady count means the event is
not arriving and billing should be checked. Only rows the checkout watch
has seen are covered: an automatically charged renewal has no ledger row,
so its refund depends on the event alone.

**Rollout:** deploy service-billing v0.13.5 or later with its refund
checks on before (or with) this release; the fallback covers misses, not
a billing that never publishes.

A billing CancelSubscription answered FailedPrecondition (no longer
active) or NotFound (no such subscription) is done and not retried.

| Payment | In the ledger? | What ends access on a full refund |
|---|---|---|
| First month (StartSubscription hosted page) | yes (session ref) | the `subscription.refunded` event (below); the watch only records it |
| Renewal paid on the hosted page (payment_failed `no_saved_instrument` → CollectPayment) | yes (renewal pay session) | same as the first month |
| Renewal charged automatically by billing (saved instrument) | no | the `subscription.refunded` event |
| One-month pass (legacy) | yes | refund watch: pass ends now when it is the pass held |

The event, once per invoice (a paid ledger row of that invoice has its
`refund_applied_at` claimed, the watch's own marker, else a
`subscription.refunded` receipt): the period ends now when the refunded
period is the one held (not when it is over or a later renewal
followed), plan free, the refund receipt blocks every later grant of the
subscription, and billing CancelSubscription runs on every delivery
until accepted (also when no candidate holds the subscription). The
reconciler retries that cancel for claimed ledger rows.

A partial refund is recorded on the checkout (`refund_state = partial`) and
changes nothing. A refunded subscription also gets no renewal pay-link
email (`payment_failed` is skipped when its refund receipt exists).

### Scam-job guarantee refunds

The scam-job guarantee (`pkg/scamguarantee`, P2-06) issues refunds through
service-billing's `BillingService.RefundInvoicePayment` RPC (wrapped as
`pkg/billing.ConnectBilling.RefundInvoice`). It uses the idempotency
reference `scam_guarantee:refund:<hash(seeker, invoice)>`, omitting the amount
so billing refunds everything still refundable on the payment. Billing
reports `QUEUED`/`IN_PROCESS` until the provider settles, then `SUCCESSFUL`
or `FAILED`; only `SUCCESSFUL` completes a guarantee case
(`refund_queued` remains pending until rechecked with the same reference).
Billing adds the refund credit note to the invoice once confirmed, which the
guarantee case records when present. The guarantee runs on matching with the
same billing client; if it is not configured, cases stay pending and no
completed refund is claimed. Legacy paid checkouts without a billing invoice
are marked `manual_required` for support to refund through the original rail.

### Duplicate subscriptions (runbook)

Subscribe reopens the candidate's open checkout of the same plan for 20
minutes (`billing.PendingReuseWindow`, inside checkout's 30-minute session
lifetime), so a double click does not start two subscriptions. If two
subscriptions are paid anyway (two plans, two devices, an old tab), the
first one mirrored is kept and every later one:

- is not granted (the candidate row keeps the subscription it holds);
- is cancelled in billing (`CancelSubscription`, retried by queue redelivery
  or activation retry until billing accepts it);
- has its checkout flagged `activation_outcome = 'duplicate_subscription'`;
- is counted (`billing.subscriptions.duplicate` metric, reconcile result
  `duplicate_subscriptions_unrefunded`, and an error log on every
  reconcile run while one is unrefunded).

Refund each one in full from the checkout session, then check that it
dropped out of:

```sql
SELECT prompt_id, candidate_id, billing_subscription_id, paid_at
  FROM candidate_checkouts
 WHERE activation_outcome = 'duplicate_subscription'
   AND status = 'paid' AND refund_applied_at IS NULL;
```

The refund watch records the refund without touching the subscription the
candidate holds.

A checkout closed because the payer chose again, and then paid anyway, also
grants nothing: it is flagged `activation_outcome = 'refund_due'` and
counted on every reconcile run (`refunds_due`, with an error log) until it
is refunded. The same query with that outcome lists them.

### Pass holders who subscribe

A one-month pass holder who subscribes keeps the rest of the pass: the
days left become `candidate_profiles.billing_carry_seconds` and are added
to every period end of the subscription (access runs that long past
billing's period end; billing still charges at its own period end).
Buying a pass after a subscription ended clears the ended
`billing_subscription_id`, so the old subscription's late events no longer
touch the pass.

The lifecycle consumer drops events whose tenant or partition is not
`BILLING_TENANT_ID` / `BILLING_PARTITION_ID`. A `payment_failed` whose
pay-link collection or reminder fails permanently (billing or notification
answers FailedPrecondition, NotFound, InvalidArgument or PermissionDenied)
is logged and acknowledged, not redelivered. The reconciler stops reading a
billing subscription 30 days after its period ended
(`billing.BillingSyncAfterEnd`).

Billing calls run in the Stawi CV partition: the clients set the context
tenancy and the common partition interceptor sends X-Tenant-Id /
X-Partition-Id, which service-billing adopts for an internal service account.

### Env (matching, runtime and setup Job)

```yaml
BILLING_SUBSCRIPTIONS_URI: http://service-billing.finance.svc:80   # empty = passes
BILLING_PLAN_PRODUCTS: starter:USD=dodo/<product>,managed:USD=dodo/<product>
BILLING_TENANT_ID: <stawi cv tenant>        # default NOTIFICATION_SENDER_TENANT_ID
BILLING_PARTITION_ID: <stawi cv partition>  # default NOTIFICATION_SENDER_PARTITION_ID
BILLING_LIFECYCLE_QUEUE_URI: nats://…        # billing's lifecycle topic/route for this product; empty = reconciler only
BILLING_LIFECYCLE_QUEUE_NAME: billing.subscription.lifecycle
```

The refund watch uses the existing `CHECKOUT_SERVICE_URI` /
`CHECKOUT_INTERNAL_TOKEN`. The setup Job needs `BILLING_SUBSCRIPTIONS_URI`
and the partition too (it publishes the catalog); a failed sync fails the Job.

`BILLING_PLAN_PRODUCTS` names the card provider's product for each plan sold in
USD. The ids differ between test and live, so they are configuration, never
code. With `BILLING_SUBSCRIPTIONS_URI` set, the setup Job fails and publishes
nothing while it is missing, malformed or lacks a plan on sale: a USD plan
without a product could not be paid for. Changing an id publishes a new catalog
version; existing subscribers stay on the plan and product they bought.

### Grants (service-authentication tenancy, opportunities-matching SA)

`service_billing`: `subscription_manage`, `subscription_view`,
`payment_collect`, `catalog_view`, `catalog_manage`, `plan_manage`,
`component_manage` and `tier_manage` (CreateTier carries the fee; the setup
Job's catalog sync needs it).

## Smoke test

```bash
curl -s -X POST https://api.stawi.org/matching/billing/checkout \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"plan_id":"managed","email":"you@example.com"}' | jq
# expect: status=redirect, route=CHECKOUT, redirect_url=https://pay.stawi.org/c/…, prompt_id=chk_…

curl -s "https://api.stawi.org/matching/billing/checkout/status?prompt_id=$PID" \
  -H "Authorization: Bearer $TOKEN" | jq
```

## Ops

- Boot log: `billing: payment gateway enabled (hosted checkout preferred)`
- Pending rows growing → webhook / checkout or card-rail worker gap
