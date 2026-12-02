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
