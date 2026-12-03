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

Provider credentials (Fincra for cards) live on the payment platform, not in
matching.

## Monthly seeker subscriptions (service-billing)

With `BILLING_SUBSCRIPTIONS_URI` set, the seeker plans (Starter, Managed) are
monthly subscriptions kept in service-billing, which is the source of truth;
`candidate_profiles` mirrors them (`subscription`, `billing_subscription_id`,
`current_period_end`, `cancel_at_period_end`). One-time items (CV ATS report,
job posts) keep the hosted checkout path above. Unset, seeker plans are still
sold as one-month passes. People holding a one-month pass keep it until it
ends; nothing is migrated.

```
setup Job   bootstrap step → billing.SyncCatalog: one published catalog version
            (catalog_id stawi-cv-seekers) with a plan per seeker plan
            (external_id = plan code, FLAT "subscription_fee" component, tier
            flat_fee = monthly price, USD); ids recorded in billing_plan_bindings
            (looked up by plan code; new version only when a price/name changes)
checkout    POST /billing/checkout → CollectionService.StartSubscription
            (profile_id = JWT sub, external_entity_id = candidate id,
            external_entity_type stawi_cv_seeker, methods [card],
            return_url /dashboard/?billing=success) → redirect to page_url;
            candidate_checkouts row keyed by billing's session_ref (kind=subscription)
confirm     status poll / reconciler: session completed → ConfirmPayment(session_ref)
            → GetSubscription (currentPeriodEnd) → candidate paid to that end
lifecycle   queue consumer (BILLING_LIFECYCLE_QUEUE_URI): activated/billed → paid
            (once per invoice, billing_lifecycle_receipts); payment_failed
            (no_saved_instrument) → CollectPayment(invoice) + renewal email with
            the pay link (pass reminder template, pay_url branch), once per
            invoice; the pay session becomes a ledger row (confirmed like the
            first payment, covered by the refund watch); past_due → past_due; cancelled → no renewal, plan ends at
            period end
reconciler  also reads every billing subscriber with GetSubscription (events are
            best-effort) and watches refunds of seeker plan payments for 30 days
            (checkout GET /internal/v1/sessions/{ref}?include=refunds): full →
            paid period ends now (free plan) + CancelSubscription, once; partial →
            recorded only
cancel      POST /billing/cancel → CollectionService.CancelSubscription (end of
            period); a one-month pass only turns its reminders off
```

Billing calls run in the Stawi CV partition: the clients set the context
tenancy and the common partition interceptor sends X-Tenant-Id /
X-Partition-Id, which service-billing adopts for an internal service account.

### Env (matching, runtime and setup Job)

```yaml
BILLING_SUBSCRIPTIONS_URI: http://service-billing.finance.svc:80   # empty = passes
BILLING_TENANT_ID: <stawi cv tenant>        # default NOTIFICATION_SENDER_TENANT_ID
BILLING_PARTITION_ID: <stawi cv partition>  # default NOTIFICATION_SENDER_PARTITION_ID
BILLING_LIFECYCLE_QUEUE_URI: nats://…        # billing's lifecycle topic/route for this product; empty = reconciler only
BILLING_LIFECYCLE_QUEUE_NAME: billing.subscription.lifecycle
```

The refund watch uses the existing `CHECKOUT_SERVICE_URI` /
`CHECKOUT_INTERNAL_TOKEN`. The setup Job needs `BILLING_SUBSCRIPTIONS_URI`
and the partition too (it publishes the catalog); a failed sync fails the Job.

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
