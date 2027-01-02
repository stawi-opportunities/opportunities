# Crawl framework — onboarding sources

Contract for adding coverage:

> **Onboarding a new source is a DATA change (recipe / seed / stock recipe), not a new Go package.**  
> Prefer free structured data (JSON API recipe, sitemap + JobPosting JSON-LD) before HTML recipes.

## Extract policy

**Structured only.** Incomplete records fail `pkg/crawlaccept` and are not stored.

| Prefer | Mechanism |
|--------|-----------|
| 1. Official JSON API | Engine type `api` + **recipe** (`acquisition: "api"`) or stock recipe |
| 2. Sitemap of job URLs | Engine type `sitemap` — detail pages should expose schema.org JobPosting |
| 3. JobPosting JSON-LD | Engine type `schema_org` |
| 4. Stable HTML listing + detail | Engine type `generic_html` + **recipe** |
| 5. Declarative feed/spec | R2 connector YAML under `definitions/connector/` |

LLM is for **recipe generation** (optional ops path), not for live job inventing.

## Politeness and honesty

The crawler takes no shortcuts round a site's signals:

- **Identity.** Every request sends only the crawler's own User-Agent
  (`USER_AGENT`, `opportunities-bot/2.0 (+https://stawicv.com)`). There is
  no browser emulation, no headless browser and no unblocker or proxy
  fallback. A site that blocks the honest bot is not crawled. One
  host-scoped exception: an authorised USAJOBS Search API request (below)
  sends the contact email registered with our USAJOBS key, because USAJOBS
  requires it ("The user-agent parameter tells USAJOBS who is originating
  the request. This value should be the email address used when requesting
  the API Key", developer.usajobs.gov/guides/authentication). It is still
  an honest identity (ours, registered with OPM), only on
  `https://data.usajobs.gov/api/search` with the configured key; every other
  request, other data.usajobs.gov paths included, sends the bot User-Agent.
- **API credentials.** A recipe never holds a secret. A header value
  `{{secret:<name>}}` names a credential the crawler holds in its own
  configuration (env, from the cluster secret); the HTTP client fills it in
  only for the HTTPS host that credential is bound to in code
  (`pkg/connectors/httpx/credentials.go`; today only `usajobs_api_key` →
  `data.usajobs.gov`, from `USAJOBS_API_KEY` with `USAJOBS_CONTACT_EMAIL`).
  A reference on any other URL, or to an unknown name, is refused; a
  credential that is not configured sends nothing at all (not even
  robots.txt) and the source waits in `authorization_pending`.
  `Recipe.Validate` refuses a malformed or unknown reference.
- **What is crawled** (owner's decision, 2026-12-09, superseding the rules
  of 2026-11-30): "as long as we can access a site we should be able to
  get its contents as it's on the open internet; the only thing we do is
  to make sure we are clear we don't sell that information: we are
  searching these opportunities for our users and uncovering for them."
  A site on the open internet that answers the crawler's honest
  User-Agent is a crawl candidate. **robots.txt does not gate crawling**
  (its `Crawl-delay` is honoured as a politeness hint, below) and **a
  site's terms of use do not gate crawling**: the former terms deny list
  (`crawlpolicy.TermsForbidden`: the brand, United Nations domain, Oracle
  site and Greenhouse board lists) and the robots.txt gate are gone. New
  sources still start paused for an operator's review (seeds of boards
  that were excluded, discovery proposals, admin-created sources).
- **Never bypassed.** A site's technical protections are its answer: no
  solving or evading Cloudflare, Incapsula, Akamai, DataDome, PerimeterX or
  Radware challenges, no captcha solving, no headless-browser stealth or
  fingerprint spoofing, no login or credential use on a site, no residential
  proxies or IP rotation. A source answering with a challenge, a captcha, a
  login wall, a 403 or a 429 ban stays blocked (the destination fetcher's
  traps `challenge`, `captcha`, `login`, `js_required`, `interstitial`; a
  403 is a failure, a 429 a back-off); seekers reach it through a link-out.
- **Opt-out list** (`pkg/optout`, table `crawl_opt_outs`, admin page
  **Opt-outs**, `GET/POST /admin/opt-outs`, `DELETE /admin/opt-outs/{id}`).
  The one list that keeps a reachable site out: sites that asked us to stop.
  An entry is a `domain` (and its subdomains), a `brand` (every country
  domain: `jobberman` covers jobberman.com and jobberman.com.gh) or a
  `url_prefix` (one employer's board on a shared host, matched on a path
  boundary), with who asked and how (`reason`, required) and when
  (`requested_at`). Every HTTP client of the crawl-plane services (crawler,
  frontier worker, source discovery, destination enrichment, admin verify,
  dry runs and recipe tests) refuses a URL on the list, and every redirect hop onto
  it, before any request (`crawlpolicy.ErrOptedOut`); the list is re-read
  lazily at most every 30 seconds per process (`optout.Provider`), and the
  api re-reads it at once after a change. Adding an entry also stops every
  source whose base or listing URL it covers (status `disabled`, schedule
  archived), in the same audited transaction. A crawl that still meets the
  list ends in the `opted_out` wait. A list that cannot be read refuses
  every fetch (`crawlpolicy.ErrOptOutUnavailable`): a crawl backs off as
  for a 429, a frontier URL is deferred, a discovery event is redelivered;
  a process that read the list once keeps its last copy through an outage.
  The developer CLIs (`cmd/ats-tenants`, `crawl-once`, `destination-probe`,
  `recipe-gen`, `recipe-verify`) have no database and do not read the
  list: check it in the admin before running one against a site. Removing an entry does not restart
  anything. **If a site asks us to stop, add it here** (see "Opt-out
  requests" below).
- **What we never do with the data.** Listings are searched and surfaced
  for our users; we never sell or resell them. Personal contact details in
  adverts (recruiters' phone numbers and email addresses) are redacted
  before anything is published (`pkg/redact`); seekers apply in-app or on
  the original posting. Every listing keeps the link to the original
  posting (`apply_url`, or the source's own posting URL), its source and
  its employer (`issuing_entity`), whatever engine read it. The scam and
  quality gates (`pkg/crawlaccept`, `pkg/opportunity.Verify`) apply to
  every source.
- **Pacing.** One request per host per `CRAWL_HOST_INTERVAL` (1s), raised
  per recipe with `delay_ms` (ReliefWeb 2s), and to the host's robots.txt
  `Crawl-delay` (applied up to 120s, `robots.MaxCrawlDelay`) from the
  request after the robots.txt read (`CRAWL_HONOUR_CRAWL_DELAY`, default
  on; robots.txt is read only for this hint). A seed whose host asks for a
  Crawl-delay sets `delay_ms` to it, so even the first request is paced
  (Jobweb Kenya 60s, Opportunities for Young Kenyans 120s). A host asking
  for more than 120s is not seeded: `delay_ms` above 120s fails recipe
  validation, since the run lease has only that much slack for a wait. The run
  lease keeps 60s plus that 120s of slack over a slice, so a page waiting
  out a Crawl-delay never loses its lease.
- **Rate limits.** A host answering 429 (robots.txt or a page, after the
  client's retries with back-off and Retry-After; Workday answers bursts
  this way) is asking the crawler to slow down: the run is released with a
  5 to 10 minute jittered lease and re-driven from its cursor; the yield
  leaves the run's attempt count and last progress as they are, and the
  source's health score, failure count and waiting state do not change
  (page-completed code `rate_limited`, counted in the source-health event
  metric). A run with no progress for more than 24 hours while a host keeps
  rate-limiting it fails as `rate_limited` (a slow board still moving keeps
  backing off). Sitemap and recipe crawls treat a robots.txt or
  sitemap 429 the same way (never a failed leaf). The frontier worker
  defers such a URL for 15 minutes.
- **Credentialed APIs.** ReliefWeb's jobs API is read with the appname
  ReliefWeb approved for us (`RELIEFWEB_APPNAME`, crawler configuration,
  never a recipe or seed; with none configured nothing is sent and the
  source waits in `authorization_pending`), and the USAJOBS Search API with
  the configured key and its registered contact email. Neither credential
  leaves its endpoint: a redirect out of `https://api.reliefweb.int/v2/jobs`
  or `https://data.usajobs.gov/api/search` is refused
  (`httpx.ErrCredentialRedirect`, `pkg/connectors/httpx/apiendpoints.go`).
- **Redistribution.** Listings of sources whose terms forbid passing them
  on through feeds or JobPosting structured data (Himalayas) are shown and
  link back, but stay out of the public sitemaps (`functions/_lib/sitemap.ts`
  chunks and the API's sitemap feed) and carry no JobPosting JSON-LD (by
  apply-URL host: `NO_REDISTRIBUTION_HOSTS` in `functions/_lib/job-page.ts`,
  `noRedistributionHosts` in `apps/api/cmd/sitemap.go`).
- **Africa first, not only** (owner, 2026-11-30: "keep the others for now
  but heavily focus on getting African opportunities"). The market filter
  bounds what boards added for Africa bring in; it never applies to a board
  crawled before it, whose listings elsewhere are live and would stop being
  sighted (and age out). Global boards already live (RemoteOK, Jobicy,
  Himalayas) carry no filter; the Greenhouse tenants crawled
  before it (`jumia`, `moniepoint`, `branch`) are on
  `list.location_filter_skip`; the Workday boards crawled before it (Absa,
  Old Mutual, FirstRand, AB InBev, WFP, PATH, World Vision, UNHCR,
  Microsoft) keep every posting. Africa focus comes from what is added
  (African boards and Africa-filtered multinational boards), their seed
  priority, and matching: `matching.LocationFit` blocks a listing the
  seeker cannot take where they live (an on-site role in another country,
  a remote role for residents elsewhere) and ranks an unknown location
  lower. Source `priority` is a label (the scheduler runs each source on
  its own `crawl_interval_sec`), and public search orders by date, not by
  the viewer's country.
- **Market filter.** The Workday boards added for their African postings
  (`workday.africaFilteredBoards`: IRC, FHI 360, Maersk, MSD; a test fails
  for a new Workday seed not listed there), and recipes with
  `list.location_filter: "africa"` (Greenhouse tenants not on
  `location_filter_skip`, Ashby, the new SuccessFactors and iCIMS
  recipes), keep
  only postings located in an African country or remote roles open to
  Africa (`locale.AfricaEligible`, with the African countries from
  `market.AfricaCountries`: East African secondary towns and camps and
  Seychelles included; "EAT"/"UTC+3" count only beside a remote
  arrangement with nothing else named, since UTC+3 is also Moscow); "Remote, US" and
  "Remote - Europe" are dropped. Workday checks a posting's additional
  locations too; a list of countries (Himalayas' restrictions, read with the
  extractor's explicit `join`) is kept when one is African. `list.location_keep_unknown` names the tenants of African
  employers (or "*") whose listings are kept when their location is not
  recognised at all (a small town, "Countries of Operations").
  Two pre-filters keep global boards cheap. A sitemap recipe with
  `list.link_filter: "africa"` reads only the job URLs whose path names an
  African country or town (`locale.NamesAfricanPlace`: Accor and Standard
  Chartered put the place in the slug), so a 7,000-URL board costs a few
  dozen page reads; its pass still reads every URL the filter keeps, so it
  stays complete for what the source holds. A sitemap read in full whose
  jobs the filter all leaves out is an empty pass, not a failure; it
  observes nothing, so it never reconciles (`ErrNothingObserved`), and a
  sitemap that cannot be read or lists no job is still an error. Workday
  (on an Africa-filtered board only) skips the detail request of a list row whose single location names a
  non-African country outright ("London, United Kingdom", "USA - Kansas -
  Lenexa", "BEL - Brussels"; a two-letter part never counts, since "MA"
  is also Massachusetts); a row with several places ("2 Locations"), a
  bare city or a remote arrangement is read in full. A location field's
  trailing two-letter code that is also a US state or Canadian province
  code is read as the state, not a country (`locale.LocationCountry`:
  "Boston, MA" is the US, "Rabat, MA" Morocco); with no known town and a
  code that is both ("Zinder, NE", "Libreville, GA") no country is read.
  Town names that other countries share (Alexandria, Monrovia, Tripoli)
  are not in the global place rules, so a worldwide board's "Alexandria,
  VA" or bare "Tripoli" is never African; they count only in African
  context (URL link filters, ILO duty stations). Launch priority is East Africa (Kenya, Uganda, Tanzania, Rwanda,
  Ethiopia), then the rest of Africa: EA-heavy seeds are `hot` and the
  Greenhouse tenants are ordered East Africa first. A multi-tenant pass
  whose tenant list changes between slices is truncated
  (`tenants_changed`).

### Opt-out requests (runbook)

**If a site asks us to stop, add it to the opt-out list.** In the admin,
open **Opt-outs**, choose how to match the site and fill in who asked and
how:

| Match | Use for | Example |
|---|---|---|
| Domain | one site and its subdomains | `example.co.ke` (covers `careers.example.co.ke`) |
| Brand | a board with a domain per country | `jobberman` (covers jobberman.com, jobberman.com.gh) |
| URL prefix | one employer's site on a host other employers share (an ATS) | `https://boards.greenhouse.io/acme` |

1. Add the entry with the date the site asked and who asked, and how (the
   email, the notice). Both are kept on the entry and in the audit log.
2. Every source on the site is stopped at once; the toast says how many.
   Every crawl process refuses the site within 30 seconds, redirects onto
   it included.
3. If the site also asks for its listings to come down, hide them from the
   Jobs page. Listings of a stopped source otherwise age out within the
   30-day MaxAge.
4. Answer the site: we have stopped, and we never sold or resold its data.

A site on a shared ATS host whose REST API names the site only in a query
parameter (Oracle Recruiting Cloud) is kept out by stopping its source:
add a URL prefix for its career page (the source's base URL).

Remove an entry only when the site allows crawling again (a reason is
required); its sources stay stopped until an operator starts them. API: `GET/POST /admin/opt-outs`,
`DELETE /admin/opt-outs/{id}?reason=` (crawl-settings.md lists the fields).

### Formerly excluded boards

Probed on 2026-12-09 from the crawler's network with the honest
User-Agent, one request per page, redirects followed, nothing evaded.
Seeds start paused for review (`seeds/policy/formerly-excluded-2026-12.json`,
and the earlier paused seeds of Jobberman, BrighterMonday, Ethiojobs,
LinkedIn, Indeed and ICRC); an operator dry-runs each, builds its recipe
and resumes it. A board that answers with a challenge stays a link-out.

| Board | Answer to the honest bot | Status |
|---|---|---|
| Jobberman (NG, GH), BrighterMonday (KE, UG) | 200 | reachable; seeds paused for review |
| BrighterMonday Tanzania | redirects to tatcafrica.com | gone; not seeded |
| Fuzu, ZoomTanzania, Great Uganda Jobs, Job in Rwanda, Ethiojobs, GeezJobs, The Ugandan Jobline | 200 | reachable; seeds paused for review |
| LinkedIn (public guest job pages and `jobs-guest` listing) | 200 | reachable; seed paused, needs a recipe |
| Indeed (ng, za, www) | 403 Cloudflare challenge (ke.indeed.com does not resolve) | technically blocked: link-out |
| One Acre Fund (Greenhouse `oneacrefund`, `oafkenya`) | 200 | reachable; retired 2026-11 (`oneacrefund-terms-2026-11`), re-add to the `greenhouse-africa` tenants on review |
| Oracle sites: IOM, Save the Children, Mr Price, Ecobank, Hilton, Marriott, DP World, Barrick, Orascom, UNDP, UN Women, UNFPA, SEHA | 200 (REST API) | reachable; `oracle_orc` seeds paused |
| UN Careers (careers.un.org), UNjobs (unjobs.org) | 200 | reachable; seeds paused |
| ICRC (careers.icrc.org) | 200 | reachable; seed paused (already) |
| Emirates Group, Qatar Airways, Royal Caribbean, DSV, FedEx (careers.fedex.com), All Cruise Jobs | 200 | reachable; seeds paused |
| Nord Anglia, Inspired Education, Mediclinic, Teach Away, Schrole | 200 | reachable; seeds paused |
| Rigzone, Energy Jobline, NHS Jobs, Tes | 200 | reachable; seeds paused |
| Citi, GE HealthCare, ExxonMobil, Halliburton, SLB, Kempinski, Netcare, AGL | 200 | reachable; seeds paused |
| CIA careers | 200 | reachable, but no job data on the public site; not seeded |
| FBI (fbijobs.gov) | 200 listing | details on a PeopleSoft gateway that loops on redirects: technically unusable, link-out |
| MI5, SIS | 403 Cloudflare challenge | technically blocked: link-out |
| Mossad | Radware challenge page | technically blocked: link-out |
| Civil Service Jobs UK | connection timed out (captcha before) | technically blocked: link-out |
| Workday boards of Equinor, Rio Tinto, bp, Room to Read, Baker Hughes | 429 challenge page on the day (Baker Hughes answered 200 first) | rate-limited: retry later; a Workday seed must also join `africaFilteredBoards` |
| SmartRecruiters API (Etihad, IHG, Hyatt, Amref, PSI, EGPAF) | 200 | reachable; the `smartrecruiters_api` engine was retired for robots.txt (`smartrecruiters-robots-2026-11`): un-retiring it is a follow-up |
| SYSTRA, flydubai (iCIMS) | a script redirect to the employer site | no engine; not seeded |

### Waiting and failing sources

| State (error code) | Cause | Effect |
|---|---|---|
| `authorization_pending` | API answers 401/403 (key or appname not approved) | no health decay or needs_tuning; rechecked every 6h |
| `opted_out` | the site is on the opt-out list (it asked us to stop) | same as above |
| `rate_limited` | the host answered 429 (robots.txt or a page) after retries | not a failure or a wait: nothing changes; the run backs off 5 to 10 minutes and resumes |
| `infra_unavailable` | the crawler's own network failed: the cluster resolver answered SERVFAIL, timed out or refused (`lookup ... on 10.43.0.10:53: server misbehaving`), or the node has no route out (`network is unreachable`); a name that does not exist (NXDOMAIN) is the source's | as `rate_limited`; a run that has seen nothing else for 24 hours fails as an ordinary `iterator_failed`, so a site whose DNS is broken for good is still counted |

Every crawl that is not a success (a wait or a failure) adds to the
source's `unproductive_runs`, once per page-completed event (keyed by the
event id in `unproductive_event`, so a redelivery after a failed write does
not count it again; the `crawler-events` consumer redelivers up to
`consumer_max_deliver=10` times and has no dead-letter queue); a success
resets it. The waiting state
(`waiting_state`, `waiting_since`) always describes the latest crawl: any
other outcome (failure, tuning, success) ends it, any operator status
change (pause, resume, stop, start) clears it, and entering a waiting state
from any other starts its clock afresh. A waiting source is rechecked no
sooner than 6h later, and Trustage schedules every source at least every
12h; after 28 unproductive runs (one to two weeks at those cadences) it is
demoted to `degraded` so it shows in health reporting. The demotion is
logged at Info and no alert rule fires on it (ReliefWeb, waiting on its
appname, sits in this state without paging anyone).

**The failure breaker.** Any other failure (`iterator_failed`: an HTTP
403, 404, 410 or 5xx, a parse failure, a refused or timed-out connection to
the site) counts against the source once per crawl run, not once per slice:
the page-completed event carries the run's `run_id`, and the source keeps
the run it last counted in `failure_run`, so the watchdog's re-drives of a
failing run (up to `CRAWL_RUN_STUCK_MAX_ATTEMPTS`) and queue redeliveries
count once (health event `failure_same_run`). A success clears it. Each
counted failure takes 0.2 off the health score; at 3 consecutive failed
runs a crawling source is `degraded`, at 5 it is `paused` (health event
`paused`, logged at Error). The mass-failure valve: when more than
`CRAWL_MASS_FAILURE_PERCENT` (30) of the sources with a crawl outcome
(`last_outcome_at`, a success or a counted failure) in the last
`CRAWL_MASS_FAILURE_WINDOW` (1h), this one included, are failing, and at
least `CRAWL_MASS_FAILURE_MIN_SOURCES` (10) had one, the fault is taken to be
ours: the failure is counted (the source can be `degraded`) but no source
is paused. Each such suppression is counted as health event
`pause_suppressed_mass_failure` on `crawl.source.health.total` and logged at
Error (`mass crawl failure; the failure breaker pauses no source`) with the
failing and crawled counts: alert on it. `CRAWL_MASS_FAILURE_PERCENT=0`
turns the valve off.

`authorization_pending` is only a 401, or a 403 whose body names the
credential (an appname, an API key or token: ReliefWeb's "You are not
using an approved appname"); any other 403 (a WAF or block page, a bare
"unauthorized") is an ordinary failure.

`last_seen_at` (the sitemap lastmod cutoff) only moves after a finished,
untruncated pass that saw listings (`pass_ended` on the page-completed
event), never mid-run, after a failure or after an empty pass.

**Closed sources are parked, never taken down automatically.** An active or
degraded source in `opted_out` for longer than
`RETENTION_EXPIRE_CLOSED_GRACE` (default 14 days), whose latest crawl run in
the last 48h ended in that same state, is parked by the worker's expiry
sweep: a row in `closed_source_parks` records the waiting state and how many
listings a takedown would hide. Nothing is hidden. An operator reviews it
and releases it (`jobqueue.Store.ReleaseClosedSource`, to be wired into the
admin Operations page next to the parked-expiry release), which takes down
the listings last seen before the wait began. A release that hides nothing
because another replica holds the source's sweep lock (`ErrReleaseBusy`), or
because more than 10,000 listings would go (`ErrReleaseTooLarge`), fails and
leaves the park open; two concurrent releases record only one. A stale wait (no recent closed
run, e.g. after a pause or an outage) neither parks nor ages out a source.
Paused and disabled sources are never considered (adding an opt-out stops
the site's sources, so a park is for a source the list closes without
naming its base URL). The `robots_disallowed` and `terms_forbidden` states
of the rules before 2026-12-09 no longer park a source; a source still
holding one clears it on its next crawl.

**What a complete pass means.** Reconcile is enforced: a pass reported
complete takes down every listing it did not see, so a connector reports
complete only when it saw the whole board. In the sitemap connector a
detail page that answers 404 or 410 is a takedown; any other unproductive
detail page (401, 403, 429, 5xx, a transport error, robots.txt, or a 200
without a usable JobPosting) truncates the pass (`detail_fetch`). Workday
never vouches for a whole board. A recipe whose listing endpoint returns
only a window of the newest postings (`list.window`, set on the RemoteOK,
Jobicy and ReliefWeb stock recipes; any recipe on remoteok.com,
remoteok.io, jobicy.com or api.reliefweb.int, or a subdomain, is treated so
whatever it says) is truncated as `feed_window` and never reconciled. The
expiry sweep ignores a window-feed source's crawl history (only MaxAge
applies), the worker supersedes any reconcile of one it is handed, and the
crawler setup Job's data fixture marks such sources' runs recorded complete
before this as `feed_window` and supersedes their open or parked
reconciles. An unpaginated api recipe is never complete either, unless it
sets `list.complete_response` (the endpoint answers every posting the
board holds, as Ajira's `getVacancies` does): then a pass is complete, an
empty response observes nothing (never a takedown), and a response that
carries a GraphQL `errors` list beside its data is truncated as
`response_errors`. In recipes, an empty page past the first
ends an HTML `next_link` or API `cursor` crawl as `ambiguous_end`, as
`page_param` does, and so does an API cursor that does not advance.

**Listings seen but not stored.** A listing the accept gate refuses, or a
recipe detail page that answers 2xx but yields no usable listing (no title,
unparseable, or the recipe cannot build from it), does not truncate the
pass. The crawler records every one (`unobserved_listings`: external id,
apply URL, page URL) as each page is read, before the page's progress is
saved, so a slice that crashes or loses its lease loses none. A listing's
page URL is its own detail page; api-mode records carry none (the API page
is shared by every record).

When the run's pass reconciles, the worker matches each one to the source's
held lineage by a per-listing value only: its external id, apply URL or
page URL equal to exactly one active lineage's `external_id`, `apply_url` or
`source_url` (recorded on every sighting). A value several lineages share
identifies nothing, so one refused record cannot shield a page or tenant. A
match counts as observed (its `last_seen_at` moves to the run's start, and
only when the reconcile applies: a dry-run or parked reconcile writes
nothing) and is kept. One that matches nothing was never held and does not
block the board only when none of its values matches any held lineage and
it has an identity of its own beyond its page. Otherwise it could be a held
listing under another identity: no usable identity, identities naming
different listings, a value several held listings share (a generic careers
page as apply link) with no unmatched page URL of its own, or only its page
URL to go on (a connector's fallback external id is the page URL, or its
other values are shared) while some listing the reconcile would take down
has no page URL recorded yet (rows from before the column). Then the reconcile is aborted and nothing is
hidden. A page that the recipe's explicit `list.detail_pattern` rules out
(a category or pagination page the link pattern picked up) cannot be a
listing and is ignored; without a pattern no URL shape is guessed.

A run with more than 2,000 such listings, or one that started more than 25
days before its reconcile runs (they are kept 30 days), is not reconciled.
These listings never stop the incremental cutoff from moving. Without a
recorder (tests, tools) a pass with such listings is recorded as
`items_rejected` and not reconciled.

The `(source_id, source_url)` index on `opportunity_sources` is built by the
product setup Job with `CREATE INDEX CONCURRENTLY` after AutoMigrate (an
invalid one from a failed build is dropped and rebuilt), and the column is
added beforehand under a 5s lock timeout. For one release the worker
checks at start whether the column exists and, if the setup Job has not
added it yet, ingests without writing it rather than failing.

**Sitemaps.** robots.txt is read for its `Sitemap:` lines and Crawl-delay;
one that cannot be read closes nothing. A host is closed only when every
root sitemap is on the opt-out list. A
closed root among others, a closed leaf or sub-sitemap, or a closed later
page of an API, HTML or Workday listing is skipped and truncates the pass.
The sitemap connector reads one leaf per page and names it by URL in its
cursor, with the chain of nested indexes that led to it, so a resumed slice
re-expands nested indexes and finds its leaf even when the index changed (a
vanished leaf, or a last URL no longer listed, truncates the pass). The
cursor also records what was listed ahead of its leaf, level by level along
that chain (a fingerprint, and a short hash per entry up to 512 entries): a
leaf inserted or moved ahead of the cursor would never be read by the pass,
so it truncates the pass (`sitemap_changed`); a leaf already read dropping
out does not. A resumed slice re-expands only the chain to its leaf, so when
a nested index ahead of the leaf was expanded by an earlier slice, a change
inside it cannot be seen: the pass is truncated. A cursor saved without that record truncates on resume.
When the opt-out list refuses every job page a slice tried, the sitemap,
Workday and Oracle connectors end the run in the `opted_out` wait. A pass
that skipped entries by lastmod is recorded on its crawl run
(`crawl_runs.filtered`), whatever its truncation.

**Frontier.** A URL whose source is paused or stopped, or that the opt-out
list closes, is deferred (back
to pending later, no attempt spent). Complete, Fail and Defer act only
under the exact claim Dequeue returned (worker and claim time), so a
worker whose lease was reaped cannot finish a newer claim, even its own.
A completed or failed fetch resets the deferral count. A URL deferred more than 28 times in a row is
dropped and counted as a silent loss (`frontier_deferred_too_often`).

**MaxAge and incremental sources.** A source with any crawl run in the
MaxAge window that skipped entries by lastmod (`crawl_runs.filtered`) is
exempt from the 30-day MaxAge rule: its unchanged listings are not re-read,
so their `last_seen_at` does not move although they are still listed.
Nor does MaxAge apply while a source has any `waiting_state` (a closed
source in its grace period, or `authorization_pending`): its crawls observe
nothing, so every listing would age out.
A source that stays paused ages out too once it has had no crawl run for
MaxAge: until then a pause keeps its listings, after that they drain
(`MaxRows` per sweep) so closed jobs do not stay listed as open. A resumed
source shows a listing again when a crawl sees it.

**robots.txt groups** (read for Crawl-delay only) match the crawler's
product token (`opportunities-bot`), not any substring of the User-Agent.

**Redirects and identity.** Every redirect hop is checked against the
opt-out list, and callers (recipes, connectors) cannot set `User-Agent` or
`Sec-*` headers: the client drops them and `Recipe.Validate` rejects them.

### Board-specific notes

Verdicts dated before 2026-12-09 that read "not added" or "not crawled"
because of a site's terms, the terms deny list or robots.txt record the
rules of that time. Those sites are crawl candidates now; their status is
in "Formerly excluded boards" below. Verdicts that rest on a technical
refusal (a challenge, captcha, login, 403 or 429) stand.

- **Government, security and international organisations** (owner
  request, 2026-12-04: "security/military/police/fbi/CIA/Mossad
  opportunities around the world"; seeds in
  `seeds/sectors/government-security.json`). Worldwide rule for sector
  work: boards open to international applicants are crawled with no
  Africa filter while modest (under ~3,000 postings); very large or
  national-only boards are Africa-filtered. USAJOBS is national-only (US
  citizens) but scoped by job series to a few thousand postings, and its
  overseas posts (embassies, bases) are anchored in their own country, so
  matching shows them only where a seeker can take them.
  - **USAJOBS** (`usajobs-search`, api, `Page`/`ResultsPerPage=500`,
    `max_pages` 20 = the API's 10,000-row cap, 2s pacing): three paused
    seeds by `JobCategoryCode` (security, law enforcement and intelligence
    0025 0080 0081 0083 0085 0086 0132 1801 1802 1811 1895; aviation 1825
    2152 2181 8852; education 1701 1710, which includes DoD schools
    overseas). Health series (0602 0610 0620 0640) are not seeded: several
    thousand mostly VA postings, national-only. Codes are written `%3B` in
    the base URL (Go drops a query pair with a bare `;`). A pass ending
    on an empty page is `ambiguous_end` (never reconciled); listings
    expire by `ApplicationCloseDate`. Needs `USAJOBS_API_KEY` and
    `USAJOBS_CONTACT_EMAIL` (see Politeness above).
  - **African Union** (`jobs.au.int`, SAP SuccessFactors,
    `african-union-careers`): sitemap + microdata; employer is the AU,
    duty station from the "Location:" line, else the URL slug. No closing
    date on the page; the sitemap lists every posting, so passes
    reconcile.
  - **Not crawled yet** (2026-12-04; see "Formerly excluded boards" for
    the 2026-12-09 status). UN Careers / Inspira and the un.org hosts and
    unjobs.org were left out under the terms and robots.txt rules that no
    longer apply; Civil Service Jobs UK (captcha); MI5, SIS, Met Police,
    gov.il (Cloudflare); Mossad (Radware), all technical refusals that stay; GCHQ's
    ApplicationTrack (unreachable); CIA (no public job data, own
    system); FBI (fbijobs.gov lists 33 postings, but each detail is on a
    PeopleSoft Candidate Gateway that loops on redirects, and the list
    carries no description). EPSO and NATO are allowed (RSS/HTML, PDF
    notices) but their pages carry metadata only, the body being a PDF
    notice: follow-ups. East African uniformed services (KDF, NPS, NYS)
    publish two- and three-column poster PDFs that the `pdf_adverts`
    row layout interleaves; Kenya Prisons and Rwanda MoD post scans (no
    OCR); see the PR for each verdict.

- **Corporate Staffing (KE)** and **Jobweb Kenya** are read from the
  newest pages of their own listing, as window feeds (`list.window`),
  never reconciled; listings expire by their closing date or MaxAge.
  Corporate Staffing's sitemap lags by two months and holds a 26,000-post
  archive; its JSON-LD title is sometimes another post's, so the title
  comes from the page's h1, and pages without JSON-LD give employer,
  location and dates from their labelled lines (a field's `label` drops
  that one "Employer:" prefix); a pass reads the newest 5 pages (about 200
  posts, five days). Jobweb asks for `Crawl-delay: 60` and its job feed
  carries only 10 items, so a pass reads its homepage and second listing
  page (the ~42 newest jobs, about two days) at one request a minute; a
  slice of 120s then reads a listing and one job, and a pass spans about
  45 slices.
- **Opportunities for Young Kenyans (KE)** posts jobs as WordPress
  articles. Its robots.txt asks for `Crawl-delay: 120`, so a pass is one
  request to the REST API for the newest 100 posts (`delay_ms` 120000), a
  window that is never reconciled; non-job categories (shortlists,
  scholarships, CV tips, tenders, scam warnings, forms) are excluded by
  `categories_exclude`. The employer comes from the post title ("7
  Vacancies Open At SBM Bank", "Safaricom Hiring ...":
  `employer_from_title`); a title naming none gives no employer and the
  accept gate refuses it. The board republishes adverts as new posts (a
  new URL each time, "-2", "-11"), and the catalogue's identity treats two
  listings of one source with the same employer and title as two openings,
  so the recipe collapses them (`list.collapse_reposts`): copies in one
  response with the same employer and title whose descriptions share at
  least 90% of their words are one advert, and only the oldest is listed,
  so a repost seen beside its original never becomes a second listing. A
  new batch under a generic title ("4 Vacancies Open At Save the
  Children" with other roles) is a listing of its own. A repost published after the
  original has left the 100-post window is a new listing; the original,
  no longer observed, ages out by MaxAge.
- **Corporate Staffing categories** (drivers, security, hotel,
  technicians): each category page is a source of its own on the
  `corporatestaffing-co-ke-category` recipe (the main recipe's fields, the
  source's base URL as listing, three pages), a window feed. A category's
  first page reaches back two months, past the main listing's window.
- **Rwanda MIFOTRA** (`recruitment.mifotra.gov.rw`): the portal's
  open-advertisements API answers a zlib stream as a JSON object of bytes
  (`list.encoding: zlib_byte_object`), which the portal's own page
  inflates; it is a transport encoding, not an access control. Each
  listing links to the portal's own deep link for the advert (`/?q=` and
  base64 of `{"id": ...}`, `id_query_link`). The one response is not
  vouched for as the whole board (unpaginated); listings expire by their
  closing date.
- **Uganda Public Service Commission** (`vacancies.psc.go.ug`): its advert
  list was empty when added and no populated copy has been seen, so the
  list is a window feed: a pass never takes listings down, and an empty
  list expires nothing. Adverts leave by MaxAge (they print no structured
  closing date).
- **Government e-recruitment portals** (2026-12-02; robots.txt and terms
  checked with the opportunities-bot UA; no challenge, no login, only the
  public queries each portal's own pages send):
  - **Tanzania Ajira portal** (`portal.ajira.go.tz`, PSRS): the public
    vacancies page reads `getVacancies` from the portal's GraphQL API
    (`POST /candidates/graphql`, unauthenticated). The recipe posts that
    query (`list.method: POST`, `list.body`) and also asks for the duties,
    qualifications and salary scale the advert page shows, so one request
    a pass reads the board (9 adverts on the day, 8 open). It lists every
    open and recently closed advert, so a pass is complete
    (`list.complete_response`); closed adverts are not listings
    (`list.exclude_records` on `vacancyStatus.isClosed`). Listings link to
    the portal's public advert page (`/view-advert/<id>`). robots.txt is
    not served (the SPA answers it with HTML: no rules); no terms found.
  - **Kenya NEAIMS** (`neaims.go.ke`, National Employment Authority): the
    public jobs page posts `{"page":n,"size":8}` to
    `api.neaims.go.ke/api/v1/jobs/public/list`; the recipe asks for 50 a
    page, 0-based, 3s apart (827 jobs, 17 pages, on the day). Most are
    jobs abroad for Kenyans through licensed agencies (house helps,
    drivers, guards, cleaners, trades in the Gulf), located where the work
    is; the portal's own test postings are excluded (a page whose records
    are all excluded does not end the crawl). Paging ends on an
    empty page, so a pass is never vouched for as complete; listings
    expire by their closing date. `api.neaims.go.ke/robots.txt` answers
    403, which RFC 9309 (and `pkg/robots`) read as no restriction; the
    portal's robots.txt is the SPA (no rules); no terms found.
  - **Kenya PSC** (`psckjobs.go.ke`, PSCIMS): the active-adverts page is
    one table, and an advert's details open by ASP.NET postback, which
    the crawler does not send, so each row is a listing
    (`list.inline_items`) linked to the table (`#advert-<number>`); a row
    with no title, no advert number or another row's number truncates the
    pass (`inline_item_unusable`), since rows have no page to report. Rows
    for serving officers only are left out. It had no adverts on the day
    (the fixture of a populated table is the Internet Archive's copy of
    2025-12-20: 52 rows, 20 open to the public); the list is a window
    feed, so an empty table takes nothing down. robots.txt is 404 (allow);
    no terms found.
  - **KEMRI e-recruitment** (`erecruitment.kemri.go.ke:7070`) did not
    answer from this network (connection timeout on 7070 and 443), so it
    is not seeded.
- **NGO Jobs in Africa**: Yoast sitemap index (`/sitemap_index.xml`, so a
  renamed or split job sitemap is still found; `sitemap_pattern: noo_job`
  reads only the job sitemaps), job pages with microdata.
  The theme fills the address with placeholders ("Abc road", "CF",
  "3201"); only `addressLocality` (the country) is read.
- **Keejob (TN)**: its job sitemap and JobPosting JSON-LD; the country is
  the JSON-LD's own `addressCountry` (through `country_code`). Its terms say the site's content and
  database are protected by intellectual property law but forbid neither
  extraction nor reuse, and the site publishes its offers for machines
  (RSS, Markdown, llms.txt).
- **Batch 4 employer boards** (2026-11-30): Diageo (EABL's Kenyan and
  Tanzanian roles), PwC (experienced and campus), Unilever, Mastercard
  and AstraZeneca (careers and emerging talent) on Workday, all
  Africa-filtered (`africaFilteredBoards`: about 7,100 postings worldwide
  that are never read in full); Capitec and
  Sappi on SuccessFactors; Talent Safari, thndr and Taptap Send on Ashby;
  Thunes and NewGlobe on Greenhouse. Their terms pages could not be read
  or say nothing on crawling. Not added: Citi (robots.txt closes its board
  and its terms forbid scraping), GE HealthCare (terms forbid systematic
  extraction), Abbott and NMI (terms allow only non-commercial use), Gold
  Fields (three South African roles whose address is truncated to "So",
  which would read as Somalia), DHL (a Phenom site: no engine, and about
  5,000 page reads of 1.2 MB for some 80 African roles) and Somali Jobs
  (its list loads only through a CSRF-token POST, with no sitemap).
- **Sources batch 5** (2026-12-02). Each re-checked live with the
  `opportunities-bot` UA: robots.txt for the exact URLs read, the terms
  page, and the African jobs on offer.

  | Source | robots.txt | Terms | Verdict |
  |---|---|---|---|
  | Mabumbe Jobs (`jobs.mabumbe.com`, TZ and pan-African; no market filter, Africa first not only) | `*` allowed (Cloudflare content signal `search=yes, ai-train=no`) | no terms page found | **Added**: `mabumbe-jobs` |
  | KEMRI e-recruitment (`erecruitment.kemri.go.ke:7070`) | 404 (allow) | none found | **Added**: `kemri-erecruitment` (its pages carry `<meta name="robots" content="noindex, nofollow">`, a search-engine hint the crawl rule does not cover; flagged to the owner) |
  | MSF Eastern Africa careers (`careers.msf.or.ke`) | 404 (allow) | msf.or.ke terms: cookies and privacy only | **Added**: `msf-eastern-africa` |
  | MSF on Recruitee (`medecinssansfrontiereswaca`, `msf`) | allow | MSF terms silent | **Added**: `recruitee-africa`, Africa-filtered |
  | Marriott (`careers.marriott.com`, Oracle pod `ejwl`, site `CX`) | allow (Oracle 404) | marriott.com terms of use (403 to the bot; read in the owner's review): no robot, spider or other automatic device, other than standard search engines | **Not added**: pod on the Oracle deny list |
  | The Ugandan Jobline | allow | "content … may not be copied or reused without permission" | **Not added**: on the brand deny list |
  | Hilton (`jobs.hilton.com`, Oracle pod `efet`) | allow | hilton.com site usage agreement: no material "may be copied, 'scraped' …", no robot or spider | **Not added**: pod on the Oracle deny list |
  | MSF OCA Workday (`msfoca.wd103`) | robots.txt answers a Cloudflare challenge (429) | - | **Blocked** |
  | MSF OCG HQ Workday (`msf.wd3`, `work-with-msf-ocg-hq-lhs`) | allow | - | not added: 9 postings, all in Geneva and Zurich |
  | MSF India (Zoho Recruit), MSF Spain (SuccessFactors pools) | allow | - | not added: India only; pools managed from Europe and Latin America |
  | Nairobi Hospital (`thenairobihosp.org`) | allow | none found | not added: a client-rendered site whose one career entry (closed) is a PDF advert |
  | M.P. Shah Hospital (`mpshahhospital.org/jobs/`) | allow | not read | not added: "no vacancies listed", so no layout to build on |
  | IEK careers (`iekenya.org`) | allow | none found | not added: no open IEK posts; the partner list's one entry is closed and its JD a PDF |
  | KenGen careers (`career.kengen.co.ke`) | 404 (allow) | none found | not added: a client-rendered Firebase/Algolia app with no server-rendered jobs, sitemap or documented feed |
  | Tanzania Ajira portal | - | - | not called (left for the owner) |

  **Mabumbe Jobs**: a Yoast index whose job sitemaps
  (`sitemap_pattern: mafvacancy-sitemap`) list some 9,500 posts, newest
  first, about 500 a day, each page with JobPosting JSON-LD; the country
  is its `addressCountry`. A pass reads the newest 1,000 (`max_pages` 40)
  at 2s a page, a window (`list.window`) that is never reconciled: posts
  leave by their `validThrough` or MaxAge. Titles drop the board's byline
  (" at <employer> <Month> <Year>": `strip_title_byline`).
  **KEMRI**: the landing page is a table of every open vacancy; one
  unpaginated page, read as a window (it empties between rounds), so it
  never takes listings down; vacancies leave by their closing date.
  Its dates are month first with two-digit years, in East Africa Time
  (`parse_date_mdy_eat`).
  **MSF Eastern Africa**: the portal's own page reads
  `/api/bc/job-vacancies` (no login); each posting's body is base64 HTML
  (`base64_decode`); the response carries staff names, which the recipe
  does not read. A title marked "(Internal Advert)" is refused
  (`refuse_internal_advert`). One unpaginated response is never a
  complete pass.
  **Recruitee**: `{tenant}.recruitee.com/api/offers/` lists a board's
  every published offer, so a pass over all tenants is complete.
  **NEAIMS** (Kenya's labour exchange, seeded in the government portals
  batch) is marked `informal`: its adverts are mostly agencies recruiting
  house helps and drivers for the Gulf, the kind of post scams use. A
  seed edit only reaches new environments; set it on the live row through
  the admin.
- **Sector sources: energy, hospitality, engineering** (2026-12-04; owner:
  "oil and gas … hospitality … engineers and all fair meaningful jobs").
  Seeds in `seeds/sectors/{energy,hospitality,engineering}.json`.
  **Worldwide or Africa-filtered.** Employers whose roles are open to
  international and rotational hires (oil and gas, offshore drilling,
  miners, Gulf hotel groups) are read worldwide when the board is modest
  (under about 3,000 postings); large boards of national-only hiring keep
  the Africa filter. Workday boards read worldwide are listed in
  `workday.worldwideSectorBoards` (Shell, Transocean's global site), and
  the seed guard test accepts them as the one exception to "every new
  Workday seed is Africa-filtered"; African Workday sites (EACOP,
  Transocean West Africa and Angola, SMEC) are Africa-filtered as before.
  **Shell, Transocean (global, West Africa, Angola) and SMEC insert
  paused**: Workday answered 429 to every onboarding dry run (West Africa
  had no open posting), so none was verified; robots.txt allows each and
  their terms are unreadable or absent. An operator starts each from the
  admin once `go run ./cmd/recipe-verify -engine workday -base-url <url>
  -pages 2` accepts listings.
  - **Saipem** (`saipem-jobs`): jobs.saipem.com is a static page that reads
    `/positions_saipem.json`, every open position grouped by hiring
    company, with an ISO country, closing and posting dates (offset written
    `+0000`, now parsed) and an nCore apply link. One response is the whole
    board (`complete_response`): 343 positions on the day, from welders to
    engineers (Angola 15, Mozambique 9, Algeria 2, Egypt 1). "Offshore"
    names no country. robots.txt 404; saipem.com answers 403 (terms
    unreadable).
  - **AngloGold Ashanti** (`anglogold-ashanti-careers`:
    `successfactors-sitemap-worldwide` with the employer named "AngloGold
    Ashanti", since the pages print the tenant id "anglogold"). The worldwide recipe is the
    SuccessFactors variant that falls back to the address's
    `addressCountry` when the locality names no country (mine towns such
    as Geita, Sunrise Dam). Only for tenants whose `addressCountry` was
    checked correct; the base recipe still never reads it (Dangote).
  - **Radisson Hotel Group** (`radisson-careers`, Attrax like Accor; Africa
    link and location filters), **Rotana** (`rotana-workable`, Workable
    widget feed, worldwide: a Gulf group hiring internationally, 360 jobs)
    and **Wilderness** safari camps (`simplify-hr`, any `*.simplify.hr`
    tenant: the list fragment and JobPosting JSON-LD). Radisson's pages put
    an Organization JSON-LD block before the JobPosting, so the description
    is read from the page's job description widget first.
  - **Julius Berger** (Nigeria) joins `recruitee-africa`; its standing
    open application ("Initiativbewerbung") is not a listing
    (`exclude_records`).

  | Not added | Why |
  |---|---|
  | bp (Workday `bpinternational`) | robots.txt disallows `/bpCareers/` |
  | ExxonMobil, Halliburton (SuccessFactors) | their career sites link the corporate terms: Exxon "No material from this Site may be copied, reproduced, republished …"; Halliburton no "page scrape, robot, spider" |
  | TechnipFMC (SuccessFactors) | technipfmc.com legal notice: do not "use automated scripts to collect information from … the Website" |
  | Equinor, Baker Hughes, Rio Tinto (Workday), Tullow (SuccessFactors) | terms forbid republishing or any commercial use of the content |
  | SLB | slb.com terms: no robots or spiders "in connection with commercial objectives"; no permission to "copy, scrape" |
  | Barrick (Oracle pod `ehkn.fa.ca2`), Orascom (pod `fa-esco-saasfaprod1`) | terms allow only non-commercial use: both pods on the Oracle deny list |
  | Chevron, Worley | Eightfold (no engine) |
  | Eni | Taleo (no engine) |
  | Wood, Weatherford, Anglo American, ADNOC, QatarEnergy, Vivo Energy, Kenya Power | 403 to the bot |
  | TotalEnergies | the board redirects to a login |
  | Glencore, KenGen, Kenmare | client-rendered, no feed or JSON-LD |
  | KPC, GDC | no open posts / host resets |
  | KETRACO | a table of PDF adverts (a `pdf_adverts` profile candidate) |
  | Rigzone, Energy Jobline | terms forbid robots and reuse (link-out) |
  | CareerMine | allowed, but about 3,400 job pages at Crawl-delay 10 with no place in the URL |
  | Four Seasons, Kempinski | terms forbid robots and scraping (link-out) |
  | IHG, Hyatt, Minor (SmartRecruiters), Jumeirah (Avature) | 403, Taleo, robots-closed or no engine |
  | Serena, Sarova, Elewana, andBeyond, Asilia, Tamarind, Heritage, Java House, Artcaffe, KFC Kenya | no structured postings (inline cards, empty lists, email only) |
  | AECOM (SmartRecruiters), Arup, WSP (Taleo), Jacobs, Siemens (Avature), Schneider (403), Stantec, Bechtel, Mott MacDonald, Black & Veatch | no engine, blocked, or no African postings |
  | ABB | its Workday board is closed by robots.txt |
  | GE Vernova, Hitachi Energy | terms allow only non-commercial use |
  | SYSTRA (iCIMS) | terms forbid "any re-use, reproduction or extraction" |
  | Engineers Board of Kenya, ICE, IET | Cloudflare or 403 |
- **Sector sources: aviation, shipping, logistics** (owner, 2026-12-04:
  "airline opportunities, ... sea or marine opportunities, trucking or
  general logistics ... all fair meaningful jobs"). Seeds in
  `seeds/sectors/{aviation,maritime,logistics}.json`. The market rule for
  sector work: an employer or board whose jobs are open to international
  applicants (airlines, Gulf employers, shipping and cruise crew) and that
  holds fewer than about 3,000 postings is crawled **worldwide** (no
  market filter); a board of national hourly hiring (Amazon, DHL, UPS,
  FedEx) or of more than about 3,000 postings is Africa-filtered. A
  Workday board added worldwide is named in
  `workday.worldwideSectorBoards`, the one exception to "every Workday
  board added since the filter is Africa-filtered" (the seed guard test
  checks both lists). Each source re-checked live with the
  `opportunities-bot` UA.

  | Source | robots.txt | Terms | Verdict |
  |---|---|---|---|
  | Aviation Job Search (`aviationjobsearch.com`, worldwide aviation board) | allow (job sitemap and job pages) | terms forbid scraping the CV database only | **Added** worldwide: `aviationjobsearch` |
  | Saudia Group (`careers.saudia.com`, SuccessFactors) | allow | saudia.com answers an Incapsula challenge (unread); the career site links none | **Added** worldwide: `successfactors-sitemap` |
  | Amazon Jobs (`amazon.jobs/en/search.json`) | allow (only AhrefsBot is closed) | legal notices page has no clause on robots or reuse | **Added**, African countries only: `amazon-jobs-africa` |
  | Wilhelmsen (`wilhelmsen.wd3`, Workday) | allow at first; after a few requests the host answered a Cloudflare challenge (429, `cf-mitigated: challenge`) | wilhelmsen.com disclaimer and terms: privacy only | **Paused** (pending review): `worldwideSectorBoards` |
  | Emirates Group incl. dnata (`emiratesgroupcareers.com/api/v1/jobs/`, 108 jobs) | allow | "not to create and/or publish your own database that features all or any part of the Web Site" | **Not added**: brand deny list |
  | Qatar Airways (`careers.qatarairways.com`, Avature) | allow | no content "may be ... republished ... or redistributed without the prior written consent" | **Not added**: brand deny list |
  | Royal Caribbean Group (`jobs.royalcaribbeangroup.com`, SuccessFactors) | allow | no "robot, spider or other automatic device ... including monitoring or copying" | **Not added**: brand deny list |
  | DSV (`jobs.dsv.com`, SuccessFactors) | allow | "Any reproduction or distribution of material on the DSV website for commercial purposes is prohibited" | **Not added**: brand deny list |
  | FedEx (`fedex.wd1`, Workday; `careers.fedex.com`) | allow | "non-authorized scripting technologies to obtain information from fedex.com ... strictly prohibited" | **Not added**: brand deny list covers `careers.fedex.com`; the brand rule cannot match a Workday host (`fedex.wd1.myworkdayjobs.com`), so its boards are simply not seeded |
  | DP World (Oracle pod `ehpv.fa.em2`, 502 jobs) | 404 (allow) | "must not use any part of the content on Our Website for commercial purposes" | **Not added**: pod on the Oracle deny list |
  | AGL Africa Global Logistics (`acareerbyagl.talent-soft.com`, 647 jobs) | allow | reproduction "only for personal and private use ... any other use expressly forbidden" | **Not added** (Talent-soft host, no brand match) |
  | All Cruise Jobs | allow | "You may not otherwise copy, display, transmit or distribute any material from the site" | **Not added**: brand deny list |
  | Seafarer Jobs (`seafarerjobs.com`) | allow | charges candidates without sailing experience | **Not added** (fee-charging) |
  | flydubai (iCIMS) | `Disallow: /` | - | **Blocked** |
  | Kenya Airports Authority, CEVA | Cloudflare challenge | - | **Blocked** |
  | Kenya Airways (`careers.kenya-airways.com`) | `/api/` disallowed | - | not added: client-rendered, its data only behind `/api/` |
  | Etihad (SmartRecruiters) | - | - | not added: SmartRecruiters is closed by its robots.txt |
  | DHL, Kuehne+Nagel, UPS, MSC Cruises, Viking (Phenom); Menzies (UKG); V.Group (Pinpoint); BA, Carnival (Radancy) | - | - | not added: no engine for these ATSs (Carnival's 500 shoreside jobs are local US/EU hiring) |
  | Ethiopian Airlines (`corporate.ethiopianairlines.com/.../vacancies`) | 404 (allow) | none found | not added yet: free-form cards whose ids are positional, so no stable per-advert URL |

  **Aviation Job Search**: its job sitemap (`/en-GB/sitemap/jobs.xml`,
  about 340 jobs) and each page's JobPosting JSON-LD; a pass reads every
  job, so it is complete. The address is split over locality, region and
  country (any of them null), read as one with a `json_ld` field's
  `join`; the salary the pages print ("1" to "2" a year) is a placeholder
  and is not read. Recruitment agencies post there (Aeropeople, Flight
  Crew International); they recruit for airlines and do not charge
  candidates.
  **Amazon Jobs**: the search page's own JSON (`/en/search.json`) asked for
  the 54 African countries (`normalized_country_code[]`), 100 jobs a
  request from an offset: `pagination.step` multiplies the page index into
  the value sent (`offset` 0, 100, 200). The Africa filter stays on as a
  second check. The empty page that ends the list makes the pass
  ambiguous (`ambiguous_end`), as for every page_param recipe: listings
  leave by MaxAge.
- **East Africa supply batch** (P1-08, 2027-01-02): Uganda, Tanzania,
  Rwanda and the eval occupations with no supply (nurses, pharmacist, farm
  manager, electrician, teacher). Each source was checked live with the
  opportunities-bot User-Agent; robots.txt is read for Crawl-delay only.

  | Source | Engine / recipe | robots.txt | Terms | Verdict |
  |---|---|---|---|---|
  | Work.co.ug, Work.tz, WorkRwanda (`work.co.ug`, `work.tz`, `workrwanda.net`) | `generic_html` + `work-ug` / `work-tz` / `work-rw` | `Allow: /` | "Search engines and other automated tools may read the site, as our robots.txt allows, as long as they do not overload it." | **Added active** |
  | Government of Uganda Job Portal (`hr.hcm.go.ug/JobPortal`) | `api` + `uganda-hcm` | 404 (allow) | none found | **Added active** |

  The Work network sites are transparent indexes of employers' own career
  pages and official portals, fee-free for seekers, with takedown and
  correction routes in their terms; they ask automated readers not to
  overload the site, so the recipes pace each page 2s (`delay_ms` 2000).
  Their server-rendered `/jobs` listing paginates through
  `a.job-page-arrow[rel=next]`; each job tile links to the detail page.
  Detail pages carry JobPosting JSON-LD where the source supplies it, and
  the same stable page markup (`.job-detail-hero h1`, `.job-employer`,
  `.role-description`) is the fallback for manual postings that carry only a
  BreadcrumbList. The featured-slot tile is not a listing
  (`a.job-tile:not(.featured-slot)`). Apply and source URL is the board page
  (`page_url`), as on Mabumbe; the board's own "View advert & apply" link
  points to the employer. Reviewer dry runs on 2027-01-02 accepted 29/29
  listings on page 1 of each site (100% employer, country and description).

  Uganda's HCM portal is the public Government of Uganda job portal; its own
  vacancies page POSTs `{"jobTypes":[],"entity":null}` to
  `/JobPortal/Home/GetVacanciesToApplyWithSearch` (no login). The recipe
  reads `$.Vacancys`, maps each advert to its public
  `/JobPortal/Advertisements/ViewAdvertisementDetails/{AdvId}` page, and
  parses ASP.NET `/Date(ms+offset)/` OpenDate/CloseDate values with
  `parse_aspnet_date`. On 2027-01-02 it returned 10 active vacancies from
  Rwampara District Service Commission, including an Enrolled Nurse and an
  Assistant Engineering Officer, all 10 accepted. One unpaginated API
  response is never treated as the whole board; advertisements expire by
  their closing date or MaxAge.

  Checked and not added:
  - **Uganda Health Service Commission**: `hsc.go.ug` presents an expired TLS
    certificate (the honest HTTPS fetch cannot validate it), and the
    `hscers.ug` e-recruitment search/job detail pages redirect to a login
    page; no login wall is bypassed. `vacancies.psc.go.ug` (existing active
    seed) returned Cloudflare error 530 during the same checks.
  - **Uganda Education Service Commission e-recruitment**
    (`erecruit.esc.go.ug`): reachable and public, but on 2027-01-02 its jobs
    page said "No post/vacancy available" and robots.txt answered 500; there
    is no populated listing to build and verify a recipe against, so it is
    not seeded yet.
  - **Tanzania TAMISEMI portal** (`ajira.tamisemi.go.tz`): an Angular SPA
    for applicants; its public API endpoints did not answer unauthenticated
    requests from the crawler network (timeouts on 2027-01-02). The PSRS
    Ajira portal (`portal.ajira.go.tz`) and Mabumbe are already active.
  - **Rwanda Ministry of Health clinical recruitment**
    (`hwms.moh.gov.rw/auth/login`): login wall. MIFOTRA is already active;
    `work.rwanda.net` does not resolve (the live site is `workrwanda.net`).
  - Existing board seeds stay as they are: BrighterMonday KE/UG, Great
    Uganda Jobs, Job in Rwanda, ZoomTanzania, The Ugandan Jobline and the
    other formerly excluded boards remain paused in `seeds/policy/`; the
    New Vision JOBMart (`jobs.co.ug`) seed remains paused for operator
    review. None was re-enabled.

  **Coverage measurement is still required before P1-08 is marked done.**
  A dry crawl (`go run ./cmd/recipe-verify -recipe definitions/stock-recipes/work-tz.json -base-url https://work.tz -country TZ -pages <n> -sample-out <samples>/work-tz.jsonl`, and likewise for `work-ug`, `work-rw`, `uganda-hcm`) writes accepted sample listings. Then append and embed them against the eval snapshot with:
  `EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue.csv.gz EVAL_CATALOGUE_OUT=~/.cache/stawi-eval/catalogue-supp.csv.gz EVAL_SUPPLEMENT_DIR=<samples> EVAL_AI_BASE_URL=... go test -tags 'integration eval' -count=1 -run TestSupplementCatalogue ./tests/eval/matching/`
  and rerun `make eval-matching EVAL_CATALOGUE=<catalogue-supp> EVAL_AI_BASE_URL=...`. This workspace has no catalogue snapshot or AI gateway (`EVAL_AI_BASE_URL`), so no coverage improvement is claimed here.

- **Health and education sources** (2026-12-04; owner: "teachers, doctor &
  nurses … all fair meaningful jobs", worldwide, Africa first). Rule for
  sector boards (coordinator's decision, same day): employers whose jobs
  are open to international applicants (Gulf hospital groups, NGOs,
  international schools) are crawled worldwide when the board is modest
  (under about 3,000 postings); national-only boards and anything larger
  keep the Africa filter. robots.txt and terms read with the
  opportunities-bot UA for every source below.

  | Source | Engine | robots.txt | Terms | Verdict |
  |---|---|---|---|---|
  | KUTRRH (`kutrrh.go.ke/careers/`, KE) | `pdf_adverts` profile `kutrrh` | allow (wp-admin only) | none found | **Added** |
  | NMC Healthcare (`eiby.fa.em2`, `CX_1`, UAE) | `oracle_orc`, worldwide | 404 (allow) | nmc.ae/en/terms: every section heading empty | **Added**; `CX_1001` (UAE nationals only) not seeded |
  | Aster DM Healthcare GCC (`hcdtgccprod-iayeqy`, `CX`) | `oracle_orc`, worldwide | 404 (allow) | none found | **Added** (about 80% of its postings have no body and are refused by the accept gate) |
  | Living Goods, Last Mile Health (JazzHR, `{tenant}.applytojob.com`) | `generic_html` + `jazzhr-board` | allow (`/cb` only) | livinggoods.org terms and JazzHR's customer terms silent; Last Mile Health has none | **Added** |
  | Educate!, Teach For All (Greenhouse) | `greenhouse-africa` tenants (Africa filter; Educate! keeps unknown places) | allow | none found | **Added** |
  | ICRC (`careers.icrc.org`, SuccessFactors) | `successfactors-sitemap`, worldwide | allow | icrc.org/en/copyright-and-terms-use: "Commercial use or publication of all or part of documents, photos … is strictly prohibited without prior express authorization" | **Paused**: owner to decide whether job adverts are "documents" |
  | SEHA (`fa-eutv-saasfaprod1`, `CX_1`) | - | 404 | seha.ae/terms-conditions: "Unauthorized reproduction of the content … in any form (partial or full) is not permitted" | **Not added**: ORC deny list by site |
  | Nord Anglia, Inspired Education (Brookhouse), Mediclinic, Teach Away, Schrole | - | allow | content "may not be copied, reproduced, republished"; no reuse or "second publications"; "personal and non-commercial use" only; no "harvest, collect"; no "bots, site scraping" | **Not added**: brand deny list |
  | Netcare, Room to Read (Workday) | - | Cloudflare 429 challenge on the day | "personal, educational and/or non-commercial purposes only"; no reproduction "for commercial purposes" | **Not added** |
  | NHS Jobs, Tes, Kenyatta University careers | - | allow | not to "copy, reproduce, distribute, republish"; no part "copied, posted … republished"; no "bots, scrapers" | **Not added**: link-out only (not on the brand list: `nhs` and `tes` would catch unrelated hosts) |
  | WHO (Taleo), Amref, PSI, EGPAF (SmartRecruiters), AKDN (Brassring) | - | - | - | **Not added**: engine not supported or robots-closed |
  | TSC Kenya, University of Nairobi, Strathmore, Makerere jobs, KUTRRH recruitment portal | - | no answer from this network | - | not added |
  | Uganda Education Service Commission e-recruitment | - | robots.txt answers 500 (closed) | - | not added |
  | KMTC jobs portal (`recruit.kmtc.ac.ke`) | - | http only | - | not added (newest advert July 2025) |

  **JazzHR**: `/apply` lists every open job (an item per `li.list-group-item`),
  each page with JobPosting JSON-LD. JazzHR prints `validThrough` as
  `datePosted` plus 90 days on every job, a placeholder, so no deadline is
  read; the country is the African country the town or page title names.
  The one unpaginated list is never a complete pass.
  **KUTRRH** posts one Word PDF per advert ("N. Position: Title; [REF No:
  V/EMP/26/2026] 1 Post"), closing "not later than Monday, 30th November
  2026"; the advert ref is the first post's reference.
- **SAP SuccessFactors career sites** (`successfactors-sitemap`, and
  `successfactors-sitemap-africa` with the Africa filter for global
  employers): the site's own sitemap and the microdata on each job page
  (no JSON-LD); dates are Java-style ("Wed Nov 04 02:00:00 UTC 2026") and
  the country is the address's trailing code (`country_code`) or a known
  town, never `addressCountry` alone. ILO's pages have no location at
  all: `successfactors-sitemap-slug-africa` takes the country from the
  duty station that leads the URL slug (`african_country` on the page
  URL) and keeps only African ones. The `/services/` RSS is closed by
  robots.txt on these sites.
- **iCIMS** (`icims-sitemap-africa`): the site sitemap and JSON-LD; the
  one-year `validThrough` iCIMS prints on every posting is a placeholder
  and is not read as a deadline; a location of "UNAVAILABLE" falls back to
  the place in the page title ("… in Kigali | Careers at Rwanda", via
  `title_place`; the job title itself is never read as a place). A source whose
  transform cannot read one source's value (a placeholder) tries the
  field's next source.
- **WordPress job boards** (Jobweb Ghana, Job Search Malawi): the Yoast
  index with `list.sitemap_pattern: "job_listing-sitemap"`, so every job
  sitemap is read once the board passes 1,000 jobs and splits it
  (`job_listing-sitemap2.xml`), and the page, post and taxonomy sitemaps
  are not.
- **Taleo** is not supported. The engine would be built only for two or
  more permitted tenants; on 2026-11-30 there were none (Britam and Aga
  Khan University forbid reuse, WHO and FAO allow only non-commercial use,
  and Equity Bank's board answers the bot with an Incapsula challenge).
- PDF adverts are crawled by the `pdf_adverts` engine (below): the DPSA
  weekly circular, Kenyatta National Hospital, Kenyatta University
  Teaching, Referral and Research Hospital (KUTRRH), and the Nandi and Meru
  county public service boards; design notes in
  [pdf-adverts-design.md](./pdf-adverts-design.md).

## Engines only (code)

| Engine type | Go role |
|-------------|---------|
| `api` | Requires recipe — executed by `pkg/recipe.Executor` |
| `schema_org` | JSON-LD JobPosting extract |
| `sitemap` | Sitemap walk + structured detail |
| `generic_html` | Requires recipe for list+detail |
| `workday` / `smartrecruiters_api` / `oracle_orc` | ATS engines |
| `pdf_adverts` | Advert PDFs listed on a publisher's page; layout in a profile (data) |

There are **no** site-specific packages. Public APIs ship as **stock recipes** under `definitions/stock-recipes/` and attach by seed `recipe` field, host match, or admin create.

### Oracle Recruiting Cloud (`oracle_orc`)

One source per career site. The base URL is the site's own Candidate
Experience page, `https://{host}/hcmUI/CandidateExperience/{lang}/sites/{site}`,
optionally with the site's own `?locationId=N` location facet (the API then
lists only that location, server side). The host must be on
`oraclecloud.com`.

- **Endpoints** (public, no login): `recruitingCEJobRequisitions` with the
  `findReqs` finder lists summaries; `limit` and `offset` sit inside the
  finder and the total is `TotalJobsCount` (the envelope's `hasMore` is about
  the one-row envelope, not the requisitions). `recruitingCEJobRequisitionDetails`
  with the `ById` finder returns one requisition's body, dates and locations.
- **Market.** `pkg/market`, the launch market shared by every connector:
  East Africa first (KE, UG, TZ, RW, ET, SS, SO, BI, CD), then NG, GH and
  ZA. Only requisitions located there (primary or secondary location; a
  pseudo-code such as UN's `U2` falls back to the country in the location
  text), or remote / home-based and naming Africa, a market country or a
  market nationality ("Kenyan nationals"), are fetched and emitted. A
  career site on `worldwideSites` (`pkg/connectors/oracleorc/board.go`,
  by host and site) is crawled worldwide instead: every requisition is
  fetched whatever its country (employers who recruit internationally,
  owner's request of 2026-12-04; NMC Healthcare and Aster DM Healthcare's
  GCC hospitals). "Remote" comes from the workplace type or a location;
  a title saying "remote" or "homebased" counts only for a role with no
  concrete location, and such a role that names no market country is
  `location_unknown` (it may be an on-site role whose location is missing).
- **A pass** reads the whole list first (pages of 100, up to 3,000
  requisitions), at most 10 pages or 45s per page of the run, so a large
  board is listed over several checkpointed pages and slices rather than
  one call that could outlive the lease. Then it fetches ten market details
  per page, resuming across slices from the cursor (the list progress, the
  pending requisition ids and the truncation so far). Each list page after
  the first overlaps the previous one by a row and must start with its last
  requisition, so a requisition closed or posted between two page requests
  (which shifts the rows) is caught even when the total does not move. A
  full last page is followed by one more request, which must add nothing:
  `TotalJobsCount` alone never ends the list. A transient failure of a later
  list page fails the slice, which retries from its last checkpoint. Several
  changes to the list between two requests that offset each other (a row
  closing above a page boundary, another moving above it, a third opening
  below it) can slip past the overlap and count checks, and the longer a
  list is spread over slices the likelier that is: a list phase that spans
  more than 10 minutes is truncated (`list_slow`). External id: the
  requisition `Id`; apply and source URL: `{site}/job/{Id}`.
- **Complete** only when the list ended naturally, `TotalJobsCount` was the
  same on every page and equals the distinct requisitions read, every page
  overlap held and no requisition appeared on two pages, the board listed
  something, every row's market could be told (a country code, a country in
  the location text, or remote), and every market detail answered with its
  requisition. Anything else truncates: `list_changed`, `list_unstable`,
  `count_mismatch`, `empty_board`, `list_page_failed`, `page_closed`,
  `max_requisitions`, `list_slow`, `location_unknown`, `locations_missing` (a list row
  without its `secondaryLocations`), `bad_requisition_id`,
  `detail_fetch_failed` (any non-200, 404 included), `detail_missing`,
  `detail_closed`, `rate_limited` (a 429 on a list page or a detail also
  ends the pass at once, with no further request), `bad_cursor`. Some boards
  report a `TotalJobsCount` one above the rows they serve (Save the
  Children's did); those passes are always truncated, never reconciled.
- **Politeness.** The shared client checks the opt-out list on every fetch
  and reads robots.txt for Crawl-delay (404 on every ORC host seen, so
  there is none to honour). Requests are spaced at least 2s per
  Oracle pod. The pod is the whole host (`estm` in
  `estm.fa.em2.oraclecloud.com`, where `fa.em2` is the region), and one pod
  can serve several employers' sites (estm serves six), which therefore
  share one rate. A first list page on the opt-out list, or the list refusing
  every detail, ends the run in the `opted_out` wait.
- **Frontier.** Leave `frontier_enabled` off: the frontier would fetch the
  career-site page, a script-only page with no structured data.
- **Terms.** Under the 2026-12-09 rule a site's terms do not gate crawling.
  The career sites once on the Oracle deny list (IOM, Save the Children,
  UNDP, UN Women, UNFPA, Mr Price, Ecobank, Hilton, Marriott, DP World,
  Barrick, Orascom, SEHA) are crawl candidates; their reachability on
  2026-12-09 is in "Formerly excluded boards" below. To stop one site on a
  pod other employers share (`estm.fa.em2` serves six), add an opt-out for
  its career page URL prefix: that stops its source; the REST API names the
  site only in its `finder` parameter, so stopping the source is what keeps
  it out.

### PDF adverts (`pdf_adverts`)

Public-sector employers publish vacancies as PDF documents, one document
listing many posts. One source per publisher; its base URL is the index
page, and its layout is a **profile**, data under
`pkg/connectors/pdfadverts/profiles/*.json` keyed by that base URL
(embedded in the binary, validated at startup and by tests; a seed without
a profile, or a profile without a seed, fails `pkg/seeds` tests).
Onboarding a publisher is a profile, a recorded sample PDF with a test, and
a seed.

- **Discovery.** `discover` is a chain of hops from the index: each hop
  keeps the first `max` links (page order, newest first on every index
  seen) matching `link_pattern` and not `exclude`, matched on the unescaped
  URL. A link is an anchor or an embedded document (`object`, `embed`,
  `iframe`: Meru shows its PDFs in the page), resolved against the page's
  `<base href>`; `scope` (a CSS selector) limits a hop to part of a page
  (Nandi's current-adverts tab). DPSA: index → the four newest circular
  pages (a missed week is still read) → each circular's
  consolidated PDF. At most 12 documents a pass; a cursor naming a document
  the last hop could not have chosen is not followed.
- **Parsing.** Each document is downloaded (20 MB cap, `%PDF-` checked),
  then its text extracted in `pkg/pdftext`'s child process (see below), in
  the profile's `layout`: `rows` for Word and Acrobat output, `positioned`
  for LibreOffice (line moves by `Td`), `plain` as a fallback. The text is
  NFKC-normalised (ligatures), `drop_lines` and `strip` remove running
  headers, footers and part headings, `start` and `tail` bound the posts
  (the tail is the document's how-to-apply), `sections` mark employer
  sections (DPSA annexures, and departments inside a provincial annexure,
  which keep the annexure's fields they do not restate; `prefix` names
  the county), `post.pattern` (group `number`) marks each post
  (`not_heading` drops a numbered department heading, `per_section` keys
  numbers that restart in every department by the department's name, so a
  re-upload with the departments reordered keeps its keys) and `labels` split it into
  fields. A
  closing date comes from the post, else its section, else the document
  (`closing_date`). The parser is rule-based and deterministic: no model
  output decides a post.
- **Validation.** A post is emitted only with a title, a closing date that
  parses, is in the future and at most a year out, and a description of at
  least 120 letters. Otherwise it is counted by reason (`expired`,
  `no_title`, `no_closing_date`, `closing_date_out_of_range`, `short_body`,
  `duplicate_number`). Scanned documents (under 200 letters of text) are
  skipped and counted `scanned`: there is no OCR in the crawler.
- **Lineage.** External id `{profile id}:{advert ref}:{post number}`; the
  advert ref comes from the document text (`advert_ref`, DPSA
  "PUBLICATION NO 43 OF 2026" → `43-2026`; KNH, which numbers nothing, its
  first post and signing date) or, failing that, the file name. Every
  profile should have one: a publisher that re-uploads an advert under a
  new file name would otherwise fork its listings. A re-crawl of the same
  document re-observes the same listings. Apply and source URL:
  the document with `#page=N` of the post (the real route is in the
  how-to-apply text, never an invented link).
- **Completeness.** An index lists only the newest documents, so every
  pass reports `feed_window` and is never reconciled: listings end at
  their closing date (deadline), with MaxAge as the backstop.
- **Politeness.** The shared client (honest User-Agent, the opt-out list,
  robots.txt Crawl-delay) on every fetch; at least 5 s between requests to a
  publisher (`delay_ms` may raise it; robots.txt Crawl-delay raises it
  further). An opt-out refusal of the index ends the run in the waiting
  state; a 429 backs off and resumes with the document still pending; a
  refused or failed document is skipped and counted (one over the HTTP
  client's 32 MB body cap counts `too_large`).
- **Limits.** `pkg/pdftext` parses in a child process (the binary re-run):
  RLIMIT_AS start + 256 MiB, RLIMIT_CPU 30 s, a 60 s wall clock, no core
  dumps, OOM score 1000, an empty environment, at most two children per
  process, page cap per profile (≤ 600), 8 MB of text per document. CV
  uploads use the same child with their own limits (10 s CPU, 20 s wall).
- **Metrics.** `crawl.pdf_adverts.documents.total{profile,outcome}` and
  `crawl.pdf_adverts.posts.total{profile,outcome}`; a profile whose
  documents end `no_posts` has drifted from its layout. A pass whose index
  yields no document counts `index_empty` and logs a warning: either nothing
  is up or a hop stopped matching (Nandi's `scope` is a page-builder
  element id), so a profile that keeps reporting it needs a look.
- **Frontier.** Leave `frontier_enabled` off.

## Recipes (generic engine + per-source data)

```text
per source  →  RECIPE JSON on the source row  (or stock recipe name)
                    │
                    ▼
              pkg/recipe Executor
              api | sitemap | html-listing
```

Field extraction vocabulary:  
`json_ld`, `next_data`, `microdata`, `selector`, `xpath`, `meta`, `record`, `const`, `page_url`, `tenant`  
plus transforms (`trim`, `absolute_url`, `parse_date`, …).

Multi-tenant ATS boards: **one** source with a tenant list in the recipe — do not mint one source per company board.

## Method selection

```text
1. Official JSON API?     → type api + recipe (or stock recipe)
2. Sitemap of jobs?       → type sitemap
3. Detail JSON-LD?        → type schema_org
4. Stable HTML only?      → type generic_html + recipe
5. None of the above?     → do not crawl until a recipe exists
```

Never invent apply URLs from the board homepage. Never emit title-empty URL stubs.

## Seeds

`seeds/**/*.json` load in the crawler setup Job (`bootstrap` step) into `sources`, insert-only: a seed whose `(source_type, base_url)` already exists (deleted rows included) changes nothing, so operator edits survive every release. `source_type` must be an engine (`api`, `schema_org`, `sitemap`, `generic_html`, `workday`, `smartrecruiters_api`). Optional `"recipe": "remoteok"` installs a stock recipe on a source that has never had a recipe; a source still running a stock recipe as a setup Job installed it (nobody replaced it since) follows that stock recipe's new versions. That includes a stock recipe an operator applied through the admin (recorded the same way, `stock:<name>`): replace it with an edited recipe to pin it. Seeds that replace or drop boards are paused once through `pkg/seeds/retired.json` (`seed_retirements`); an entry can name sources or a whole engine type (`smartrecruiters_api`, closed by its robots.txt), and a `dropped` entry gives a board up rather than replacing it. A retirement taken back is listed in `pkg/seeds/unretired.json` (and removed from `retired.json`): setup resumes each listed source only while that retirement still holds it (status `paused`, `last_stopped_by` `seed-retire:<id>`), as an operator's Start would; a source paused or stopped for any other reason (failures, an operator, a takedown, another retirement) or changed since is left alone. A retirement pauses a source only while it is crawling (active, degraded or pending); one it finds paused is recorded without pausing it, so to hold a source that has crawled again since, list it under a new retirement id. The 26 per-country ReliefWeb sources are retired twice for that reason (`reliefweb-per-country-2026-12`, then `reliefweb-per-country-2026-12-b`): the worldwide source reads the same API with no country filter. The RemoteOK and Jobicy retirement (`remote-feeds-2026-12`) is taken back so; The Muse and Arbeitnow stay retired (`themuse-arbeitnow-2026-11`: The Muse's API is gone; Arbeitnow's API terms ask a commercial fee, owner 2026-12-01). An entry records in `attribution` what the boards' terms ask of how their listings are shown: RemoteOK, a mention of RemoteOK as the source and a followed link (no `rel="nofollow"`) back to the listing on remoteok.com; Jobicy, credit and a link to the listing on jobicy.com, synced no more often than hourly (the seeds crawl every 12h). Those credits are kept in `pkg/attribution/credits.json` (per source: name, seed `source_type`/`base_url`, listing hosts, terms); a catalog test requires one for every un-retired source with attribution duties. The detail API (`GET /api/opportunities/{id}`) returns `source_credit` (`{name, url}`) for a listing whose live lineage (`opportunity_sources`, the source's own record, never the displayed apply URL) holds a board URL on a credited host, and both job pages (the server-rendered `functions/_lib/job-page.ts` and the app's `OpportunityDetail.tsx`) show "Source: <name>" under the description, with a plain followed link (no `rel`: no nofollow, ugc or noreferrer), to every visitor. The listings of a source a retirement paused, and that has stayed paused since (recorded in `seed_retirements`; any later status change, an operator's enable or pause or a health transition, ends the retirement), stay up until they age out by MaxAge (30 days), draining at most `RETENTION_EXPIRE_MAX_ROWS` per sweep, oldest first, past the fraction breaker (they all age out together; ties broken by id), as the admin expiry preview also shows; an operator's pause keeps them. A seed error fails the setup Job.

**Editing a seed never changes an existing source.** That includes a seed that sets `"status": "paused"` to stop a hostile board: it only stops sources inserted from now on. To pause, retune (kinds, priority, interval, name) or delete a source that already exists, use the admin API (the sources endpoints in `apps/api/cmd/sources_admin.go`; crawler `/admin/*` calls take `ADMIN_TOKEN`), then change the seed too so a fresh environment matches. Seeds are the starting state of a new environment, not desired state.

### Setup steps

The crawler setup Job registers two Frame steps: `migrate` (GORM schema) and `bootstrap` (Trustage workflow sync, seeds, the auto-pause recovery, then the reviewed reconcile releases below). Matching's `bootstrap` step is its catalog data fixture (`catalogfix`) and notification templates.

- Job args `["migrate"]` (legacy), `["setup"]` and an unset task list run every step.
- **Naming steps skips the others.** `setup migrate` or `FRAME_SETUP_TASKS=migrate` runs only the schema step: no seeds, no Trustage workflow sync, no catalog fixture. Use it only for a schema-only run, and run a full `setup` afterwards (or when a release changes seeds, workflows or the fixture).

### Auto-pause recovery (one-time, audited)

After the seeds, `bootstrap` resumes the sources the crawler paused on its own for a cause that is gone (`apps/crawler/service/auto_pause_recovery.go`). The 2026-12-02..07 cluster DNS failures (the resolver answering SERVFAIL, "server misbehaving") failed fetches across the fleet, and robots.txt reads in the same window; five failures in a row pause a source (one crawl run re-driven by the watchdog can count five), so most crawling sources were paused by 2026-12-08. A source is resumed only when all of these hold:

- the crawler paused it: status `paused`, `last_stopped_by` empty (no stop) and no `seed_retirements` record that paused it, not a board a `dropped` retirement gave up (`seeds.DroppedBoards`: a retirement that finds a source already paused records it without pausing it, so the record alone does not say), not a discovery waiting for review, not seeded `paused` for review (any seed with `"status": "paused"`, such as `seeds/policy/`), and the latest operator change in `admin_audit_log` did not leave it paused;
- its cause is gone: the failure breaker paused it (`consecutive_failures` >= 5) and its last counted failure (rate-limited slices do not count) is `robots_unreachable` (robots.txt no longer gates crawling since v8.3.25) or an `iterator_failed` DNS resolver failure (`lookup ... server misbehaving`); or it was paused for `connector_not_registered` (one failure, never a crawl run or job, an engine that needs no recipe) and the engine is registered now (v8.3.26 restored `pdf_adverts`);
- its site is not on the opt-out list.

Limits: a pause through the crawler's own `/admin/sources/pause` (ADMIN_TOKEN, no audit row) cannot be told from the breaker's, so a source paused there whose last failure matches a cause above is resumed; pause through the api (audited) to hold one. The DNS cause matches any resolver SERVFAIL, including a site whose own DNS is broken; such a source fails again and the breaker pauses it, for good.

Each resume is the operator resume's change (`SourceRepository.EnableSource`'s fields: `active`, failures reset, waiting state cleared) plus a staggered `next_crawl_at`, as a compare-and-set on the row as read (an operator change meanwhile wins), and writes an `admin_audit_log` row (`actor_id` `system:auto-pause-recovery`, action `source.resume`, before and after, the cause in the reason) in the same transaction. A source with such a row is never resumed again, so a re-run, or a recovered source the breaker pauses later, changes nothing. Resumed sources are due `AUTO_PAUSE_RECOVERY_SPACING` (3m) apart, sources of one host as far apart as possible; the schedule reconcile (every 10 minutes) creates their Trustage schedules and the overdue sweep takes them in turn. The step is off by default since it ran (v8.3.27/v8.3.28): `AUTO_PAUSE_RECOVERY_ENABLED=true` turns it on. It is not a standing step: it never resumes a source twice, so it cannot undo a later outage, and the failure breaker no longer pauses sources for one (see "The failure breaker": our own network failures back off as `infra_unavailable`, a run counts once, and the mass-failure valve pauses nobody while many sources fail). The step logs `auto-pause recovery complete` with what it resumed by cause and what it left paused by reason; list the rows with `GET /admin/audit?actor=system:auto-pause-recovery`.

### Reviewed releases of parked reconciles

A complete pass that would hide more than the blast-radius breaker allows parks its `reconcile_source` (dead, outcome `parked`), and every later pass parks again while the board stays that way. A park clears itself in two ways. A later pass that stays within the breaker supersedes it. And a listing missed by every complete pass on 7 separate days (UTC, not necessarily consecutive), and unseen for at least 7 days, is hidden by the next complete pass although the breaker parks the rest, oldest first and at most the breaker's row limit per pass; failed, blocked, empty, aborted and page-capped crawls are never counted as such a day. A source crawled less than about once every 4 days never collects 7 days (processed commands are kept for 30 days) and needs a release. To clean up sooner: when an operator has checked the listings at the origin and they are gone, the release is the admin Release action (`POST /admin/ops/catalog-commands/{id}/release`, audited) or, without an operator session, an entry in `pkg/jobqueue/released_reconciles.json` (command id, source id, review date, the evidence). The crawler setup Job's `bootstrap` step releases each listed command once (`ForceReconcile`: breaker bypassed, grace and missed-passes rules kept) with a `catalog_command.release` audit row by `system:reviewed-reconcile-release`; a command that is not a parked reconcile of the listed source, or was released before, is left alone. Reconciles are only ever requested by a run that completed a full pass without error, so a failed or partial fetch never produces one. 2026-12-10: `dcb12udljkmg00b88lh0` (jobs.sasol.com, 10 of 22 listings, all "Sorry, this position has been filled." at the origin and out of its sitemap).

### Re-crawl freshness (embed and fan-out)

A re-observed listing is re-embedded, and so re-fanned-out to matching, only when its embedding may be stale. The embed job carries a freshness key (`jobqueue.FreshnessKey`: the content hash plus kind, country, amount_max and posted_at to the day) and `SetEmbedding` stores it in `opportunities.embedded_content_hash` only after the vector is written. The next observation skips the embed only if that stored key equals its own and the embedding exists and the listing is live. A lost publish, a crash or an embed that exhausted its retries therefore never leaves a changed listing stale: the key still differs and the next crawl embeds it again. The lineage `content_hash` (`opportunity_sources`) is unrelated to this decision.

Because an unchanged listing is never re-fanned, a change to the matching rules does not reach existing listings by itself. Re-fan the catalogue on demand with `POST /_admin/matches/refanout` (runbook: [Re-fan the catalogue after a matching rule change](matching-pipeline.md#re-fan-the-catalogue-after-a-matching-rule-change)).

- Rows embedded before the column existed have no key and re-embed once on their next crawl.
- `embed-backfill -stale` re-embeds active rows whose embedding is missing, whose key is NULL, or whose key's content-hash part differs from the newest active lineage hash. Right after the column is introduced that is the whole corpus; use it for repair. Default `embed-backfill` still fills only NULL embeddings, `-force` re-embeds everything.
- The content hash alone covers externalID, title, company, location and description; the extra fields in the key are what make a change of kind, country, amount_max or posted_at (by day) re-embed and re-fan-out.
- The embedding model is not stored per row: switching `EMBEDDING_MODEL` needs `embed-backfill -force`.

## Automatic source discovery

`pkg/sourcediscovery` proposes new sources; it never activates them. Every proposal is inserted **paused** with `discovered_by` set and `discovery_review=pending`, together with its evidence: the jobs it sampled, how many of them are in Africa and in which countries, and the robots.txt and terms checks. It is reviewed in the admin **Sources → Discovered · pending review** tab. Approve makes the source active (`POST /admin/sources/{id}/approve`), and reject or stop keeps it out for good, because discovery never re-proposes a base URL that is already in `sources`.

**ATS boards** (`discovered_by=ats:<platform>`). Board tokens come from the Common Crawl URL index (`CCIndex`). The index is read one request at a time, at least 3s apart, with backoff (10s, doubling, 5 attempts) on the 5xx and 429 it serves under load. Each new board's public job feed is then sampled through the crawler's HTTP client, so the opt-out list applies and a board on it is never read (robots.txt is read for Crawl-delay only). The client also applies a per-host limiter. A board qualifies when its sampled jobs are located in an African country; remote-only roles do not count. When the source it would become crawls every listing (sitemap, workday, generic_html), a majority of the sampled jobs must be in Africa. Boards that already exist as sources, or that an aggregate recipe already lists (`greenhouse-africa`, `ashby-africa`), are skipped. Each run samples at most `max-tenants` boards per platform, chosen at random. Candidates are ordered East Africa first, and boards with East African jobs get priority high.

| Platform | Index pattern | Sampled feed | Proposed source |
|---|---|---|---|
| greenhouse | `boards.greenhouse.io/*` | boards-api `/v1/boards/{t}/jobs` | `api` + board recipe (Africa filter) |
| lever | `jobs.lever.co/*` | `api.lever.co/v0/postings/{t}` | `api` + board recipe |
| ashby | `jobs.ashbyhq.com/*` | posting-api job-board | `api` + board recipe |
| workable | `apply.workable.com/*` | widget `/api/v1/widget/accounts/{t}` | `api` + board recipe |
| recruitee | `*.recruitee.com` | `/api/offers/` | `api` + board recipe |
| manatal | `www.careers-page.com/*` | `/api/v1.0/c/{t}/jobs/` | `api` + board recipe (paged) |
| breezy | `*.breezy.hr` | `/json` | `sitemap` (JobPosting JSON-LD pages) |
| teamtailor | `*.teamtailor.com` | `/jobs.rss` | `sitemap` |
| bamboohr | `*.bamboohr.com` | `/careers/list` | `generic_html`, listing `/careers`; recipe generated after approval |
| zoho_recruit | `*.zohorecruit.com` | `/jobs/Careers` (embedded jobs JSON) | `generic_html`, listing `/jobs/Careers`; recipe generated after approval |
| workday | `*.myworkdayjobs.com` | CXS `POST …/jobs`, 3 pages | `workday` |

Board recipes are templates in `pkg/sourcediscovery/recipes/`. The source gets its own copy, recorded as model `discovery:<platform>`, so a seed reload never replaces it. SmartRecruiters is absent: it was left out while robots.txt gated crawling (`api.smartrecruiters.com` disallows every agent except LinkedInBot); adding it is a follow-up now that robots.txt does not gate.

**Employer career sites** (`discovered_by=sitemap_jsonld`). Candidate hosts come from two places. The first is Common Crawl queries on African country domains (`*.ke`, `*.ug`, `*.tz`, ... East Africa first) filtered to career-page URLs (`/careers`, `/jobs`, `/vacancies`, ...), reading a few random index pages per domain per run. The second is a curated list in `definitions/discovery/employers.json`, which since 2026-12-04 also names East African sector employers (airlines, ports and railways, pipelines, geothermal and power transmission, hotels, the Teachers Service Commission, a referral hospital, the police and defence ministries) whose career pages discovery re-checks on every run (there is no backoff) until one qualifies and is proposed; a test keeps every host distinct, bare and off the job-board hosts. The list's `country` is documentation only: a posting with no country takes its domain's, so a `.com` employer qualifies only on postings that name an African country. Hosts of job boards and ATSs are left out. For each host, discovery reads the `Sitemap:` lines of its robots.txt (or `/sitemap.xml`, `/sitemap_index.xml` or `/wp-sitemap.xml`), job sitemaps first, collects job-page URLs and reads a few of them spread across the list. A host qualifies when at least two pages carry schema.org JobPosting JSON-LD and most of the postings are in Africa; a posting with no country takes the country of its domain. A site on the opt-out list is not checked or proposed; a site's terms are not read (they do not gate crawling since 2026-12-09). Qualifying hosts are proposed as `sitemap` sources.

**Scheduled job.** Trustage `definitions/trustage/sources-discovery.json` POSTs `/admin/sources/discovery/run` on the crawler daily at 01:37 UTC. The endpoint answers 202 at once and wakes the crawler's `source-discovery` background loop, which does one run at a time; a request that arrives while a run is waiting is coalesced. Each run does a bounded, randomly picked slice of the work so that successive runs cover everything: `SOURCE_DISCOVERY_PLATFORMS_PER_RUN` (3) ATS platforms with up to `SOURCE_DISCOVERY_MAX_TENANTS` (100) boards each, `SOURCE_DISCOVERY_EA_TLDS_PER_RUN` (2) East African and `SOURCE_DISCOVERY_OTHER_TLDS_PER_RUN` (1) other country domains, and up to `SOURCE_DISCOVERY_MAX_SITES` (150) employer sites. Politeness: Common Crawl requests are spaced `SOURCE_DISCOVERY_CC_INTERVAL` (3s) apart, and every other host `SOURCE_DISCOVERY_HOST_INTERVAL` (2s) apart; the run also honours each host's Crawl-delay. `SOURCE_DISCOVERY_ENABLED=false` turns the endpoint into a no-op. The run summary (candidates and proposals by country and `discovered_by`) is logged, and the endpoint's answer shows the previous run's report. Metrics are `source_discovery.runs.total{outcome}`, `cc_requests.total{status}`, `sampled.total{platform,outcome}` and `proposed.total{discovered_by}`.

Run it by hand with `go run ./cmd/ats-tenants -platform workable,recruitee -out candidates.json`. That prints the candidates and their evidence; `-insert` with `DATABASE_URL` inserts them for review, and `-format tokens` prints the tenant tokens only.

## Admin

Create source → choose engine → optional stock recipe → verify/approve → test extract → crawl.  
Recipe tab: edit JSON, live dry-run, activate, history/rollback, queue AI generate.

## Trustage maintenance

| Workflow | Purpose |
|----------|---------|
| per-source crawl schedule | Dispatch crawl |
| source-crawl-overdue | Catch-up |
| crawl-runs-sweep | Resume/fail stuck runs |
| crawl-watchdog | Stall detection |
| sources-recipe-backfill | Queue recipe generation for HTML boards |
| sources-discovery | Daily: propose ATS boards and employer career sites (paused, pending review) |

## Related

- [crawl-pipeline.md](./crawl-pipeline.md)
- [first-deploy-runbook.md](./first-deploy-runbook.md)
- [capacity-planning.md](./capacity-planning.md)

## ReliefWeb (humanitarian and development jobs, worldwide)

Approved appname 2026-12-09 (owner). Sources: `ReliefWeb API jobs:
worldwide` (`https://api.reliefweb.int/v2/jobs`, stock recipe
`reliefweb-api-jobs-worldwide`, active, every 12h) and the per-country
seeds it replaces (`reliefweb-api-jobs`, retired as
`reliefweb-per-country-2026-12`: a posting read by both would be stored
twice, since the worldwide rows name no town and the cross-board dedupe key
needs one; they never ingested).

- **What a pass reads.** `preset=latest` (published postings, newest
  first), `profile=full` without the markdown body and how-to-apply copies
  (`fields[exclude]`), 50 a page, offset-paged up to 25 requests (offsets 0 to 1,200): about 1,000
  postings (998 published on 2026-12-09; a dry run accepted 978 of 978).
  ReliefWeb's server resets HTTP/2 streams on large pages (200 full
  records were cut short, 100 sometimes), so pages stay small. It is a
  window feed (the host is in `windowFeedHosts`): never reconciled;
  postings leave by their closing date (every posting has one) or MaxAge.
  ReliefWeb's limits are 1,000 entries a call and 10,000 calls a day; a
  pass is about 21 calls plus the per-country seeds' one each.
- **Mapping.** Title, `body-html` as text, the posting organisation
  (`source[0].name`) as employer, the ReliefWeb job page (`url_alias`) as
  apply URL, country from `country[0].iso3`, every country named as the
  location, closing and posting dates, `type` (Job, Consultancy,
  Internship, Volunteer Opportunity) as employment type, and the career
  category as `industry`, which categorises a posting whose title names no
  role. Tenders and calls for proposals (`type` "Tender/RFPs/EOIs") are
  procurement notices, not jobs, and are left out (`exclude_records`).
- **Terms and attribution.** ReliefWeb's API documentation: "Use of the API
  is governed by the ReliefWeb Terms & Conditions, including their limits
  on reusing content. Materials may be owned by their original sources, so
  respect their rights. Always send a valid appname." The Terms &
  Conditions grant use "for the User's personal, non-commercial use"; the
  owner's approved appname is the basis for this use. Every listing shows
  "Source: ReliefWeb" with a followed link to its reliefweb.int page
  (`pkg/attribution/credits.json`) and names the posting organisation. The
  public page describing this use, for ReliefWeb, is `/sources/`.
