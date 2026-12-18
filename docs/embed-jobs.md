# Embed a company's open jobs

Employers who publish jobs through Stawi Hire can list those open roles on
their own website. The list is public catalog data for one workspace: title,
place, employment type, posted date, and the link to the job page on
stawicv.com. It does not include applicants, scores, or anything else from
the ATS.

The key is the **company id**, the workspace's partition id. It is stable:
renaming the company does not change it, and it is not a match on the
employer name. Hire shows it under **Settings → Embed jobs**, next to the
snippet.

Public URLs (gateway prefix `/opportunities` on `api.stawi.org`):

| | |
|---|---|
| JSON | `GET https://api.stawi.org/opportunities/api/companies/{company_id}/jobs` |
| Script | `https://api.stawi.org/opportunities/embed/jobs.js` |
| iframe | `https://api.stawi.org/opportunities/embed/companies/{company_id}` |

A company id is one path segment of letters, digits, `_` and `-` (up to 80
characters). An unknown id and a company with nothing open both return
`200` and `"jobs": []`. The embed then shows **No open roles right now**.
A failed read shows **Open roles are unavailable right now.**

Only jobs that are open on the board are included: published through Hire
(`source_id` `stawi-hire`), still listed, not hidden, not expired. At most
100 roles, newest first. `"truncated": true` means there are more.

```json
{
  "company_id": "dc6h9ujfukkqbc4s8a2g",
  "company": "Stawi Labs Limited",
  "jobs": [
    {
      "id": "d0example",
      "title": "Platform engineer",
      "location": "Nairobi",
      "remote": false,
      "type": "Full-time",
      "posted_at": "2026-06-10T09:00:00Z",
      "url": "https://stawicv.com/jobs/platform-engineer/#apply"
    }
  ]
}
```

## Snippet

Replace the company id with the one from Settings → Embed jobs. `data-accent`
is optional (`#` plus 3 or 6 hex digits; anything else uses `#0f8534`).

```html
<div id="stawi-jobs"></div>
<script
  src="https://api.stawi.org/opportunities/embed/jobs.js"
  data-company="COMPANY_ID"
  data-container="stawi-jobs"
  data-accent="#0f8534"
  async></script>
```

The container should be empty. The script fills it, and links go to the job
page. `data-target` is accepted as another name for `data-container`.

The same list as an iframe, for a page that should not run the script. Job
links open in the top window (`target="_top"`). Encode `#` in the accent as
`%23`, or the colour is dropped as a URL fragment.

```html
<iframe
  src="https://api.stawi.org/opportunities/embed/companies/COMPANY_ID?accent=%230f8534"
  title="Open roles"
  style="width:100%;border:0;min-height:320px"
  loading="lazy"></iframe>
```

## Headers and caching

These three routes, and their `OPTIONS` preflight, send
`Access-Control-Allow-Origin: *` and do **not** send
`Access-Control-Allow-Credentials`. No other API route is opened up.

The iframe document sends:

```
Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src 'none'; script-src 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors *
```

`frame-ancestors *` is what lets any employer site frame the list. The edge
must not add `X-Frame-Options: DENY` or `SAMEORIGIN` on
`/opportunities/embed/companies/*`, and must not replace this policy or the
wildcard CORS header on the embed routes. A second
`Access-Control-Allow-Origin` (for example an echoed origin plus `*`) makes
the browser reject the response.

Responses use the public listing cache (`max-age=30`, `s-maxage=60`,
`stale-while-revalidate=120`). A credentialed request is `private, no-store`.
A 5xx is `no-store`. A bad company id is cached for 30 seconds.

## Deploy

The JSON, script and iframe are part of `apps/api` (the opportunities API
image). The Settings panel is part of the Hire SPA (`ui/ats`, built into the
site). No new environment variable is required: the snippet defaults to
`https://api.stawi.org/opportunities`. A non-production Hire build can set
`VITE_PUBLIC_API_URL` (the origin plus the gateway prefix, no trailing
slash) at build time.

New routes, after the existing `/opportunities` strip prefix:

- `GET` and `OPTIONS /api/companies/{company_id}/jobs`
- `GET` and `OPTIONS /embed/jobs.js`
- `GET` and `OPTIONS /embed/companies/{company_id}`

No migration and no new config on the API process. Listings already store
the partition id.
