# Design note: PDF advert sources

Status: built 2026-12-02 (engine `pdf_adverts`, see
[crawl-framework.md](./crawl-framework.md#pdf-adverts-pdf_adverts)). This
note is the original proposal; where the build differs:

- Profiles live in `pkg/connectors/pdfadverts/profiles/*.json` (embedded),
  keyed by base URL, not in a recipe on the source row: seeds are
  insert-only, so a profile fixed for layout drift must reach existing
  sources with the deploy.
- Fields are split by labels (each label's value runs to the next), and
  posts by a heading pattern with sections for employers; closing dates
  are read with their time of day.
- The text is read by line position (`rows`/`positioned` layouts), not
  content-stream order: Word and LibreOffice PDFs split words across text
  objects.
- Documents are parsed in the CV parser's resource-limited child process
  (`pkg/pdftext`), now shared, with a 600-page ceiling (a DPSA circular has
  314-367 pages) and an 8 MB text cap.
- A document is re-downloaded and re-parsed every pass (a 2-3 MB circular
  parses in about a second); there is no stored per-document state.
- The external id is `profile:advert-ref:post-number`.

## Why

A large share of African public-sector hiring is published only as PDF
adverts:

- **Kenyan County Public Service Boards** (47 boards, each with its own
  portal or WordPress site). Batches are large and bursty: Kericho 456,
  Nakuru 194, Kisumu 186, Kakamega 150 posts in 2026, by press reports.
- **South Africa DPSA Public Service Vacancy Circulars**
  (`dpsa.gov.za/newsroom/psvc/`): one weekly circular, hundreds of posts
  across national and provincial departments. The biggest SA public pool.
- KPLC, and Ugandan and Tanzanian ministry adverts, follow the same pattern.

None of these publish structured data (JobPosting, an API or a feed), so
the existing engines cannot read them, and `pkg/crawlaccept` rightly
refuses a listing without a title, description, employer and apply route.

## Shape of the engine

A new engine type `pdf_adverts`, one source per publisher, configured by a
recipe-like block:

```json
{
  "index": { "url": "https://www.dpsa.gov.za/newsroom/psvc/", "link_pattern": ".pdf", "max_documents": 4 },
  "split": { "mode": "post_heading", "heading": "(?m)^POST \\d+/\\d+\\s*:" },
  "fields": {
    "title":    { "after": "POST \\d+/\\d+\\s*:", "until": "\\n" },
    "employer": { "after": "DEPARTMENT OF|PROVINCIAL ADMINISTRATION", "until": "\\n" },
    "deadline": { "after": "CLOSING DATE\\s*:", "until": "\\n", "transform": "parse_date" },
    "apply":    { "after": "APPLICATIONS\\s*:", "until": "\\n\\n" }
  },
  "country": "ZA"
}
```

1. **Discover documents.** Fetch the index page (robots.txt and the terms
   deny list apply as for every fetch) and collect the newest
   `max_documents` PDF links matching `link_pattern`. A document is
   identified by URL plus SHA-256 of its bytes.
2. **Extract text.** Text-layer PDFs only, in-process (a pure-Go reader
   such as `github.com/ledongthuc/pdf`, behind an interface so it can be
   swapped). Scanned PDFs (no text layer) are counted and skipped: no OCR in
   the crawler. Size cap (20 MB) and page cap (300) per document; a PDF over
   either is skipped and truncates the pass.
3. **Split into adverts.** A circular holds many posts. Split on a
   per-publisher heading regex (DPSA: `POST 47/12 :`; county boards: a
   numbered "Position:" or "JOB TITLE" line). Each fragment becomes one
   listing.
4. **Map fields** with anchored regexes over the fragment (title, grade or
   salary, centre or location, closing date, enquiries, how to apply). The
   description is the fragment's text. The apply URL is the document URL
   with a `#page=N` fragment (the page the post starts on), never an
   invented link. External id: `sha256(document URL + post number)`.
5. **Accept gate.** Fragments without a title, a closing date and at least
   300 characters of text are refused by `pkg/crawlaccept` like any other
   record, and counted as unobserved listings.

## Completeness and expiry

- A circular is a **window**: the index lists the newest documents, and a
  pass never sees the whole history. The engine always reports a truncated
  pass (`feed_window`) and is never reconciled.
- Expiry comes from each post's closing date (`deadline`), with MaxAge as
  the backstop. Most adverts close within 2-3 weeks.
- A document whose bytes are unchanged since the last pass (same URL and
  hash) is not re-parsed; its listings are re-observed from the stored
  lineage.

## Politeness and terms

- Same honest client: `opportunities-bot` UA, robots.txt, Crawl-delay,
  host pacing. PDFs are large, so a source's pass reads at most
  `max_documents` per run and paces at least 5 s per document.
- Terms are read per publisher before a seed is added, under the crawl
  rule in [crawl-framework.md](./crawl-framework.md#politeness-and-honesty):
  a publisher is seeded unless its terms clearly forbid crawling or reuse
  (missing or unreadable terms do not block it), and only where robots.txt
  allows the bot.

## Risks

- **Layout drift.** Split and field regexes are per publisher and break
  silently when a template changes. Mitigation: per-source metrics for
  documents read, fragments found and fragments accepted, and an alert when
  fragments found per document drops to zero.
- **Text order.** Multi-column PDFs can interleave columns. DPSA circulars
  are single column; county adverts vary. Sources whose sample PDFs extract
  out of order are not onboarded.
- **Volume bursts.** A county batch of 400 posts lands at once; the
  normal ingest pipeline absorbs it, but matching fan-out should be watched.

## Rollout

1. Build the engine with DPSA as the first publisher (single layout, high
   volume) and golden-file tests on three recorded circulars.
2. Add Nakuru and Kericho county boards (different layouts) to prove the
   per-publisher config.
3. Then the remaining Kenyan counties in batches, each with a recorded
   sample and a terms check.
